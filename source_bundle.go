package main

import (
	"archive/tar"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

func fetchSourceBundle(ctx context.Context, client *http.Client, dir string, route sourceRoute, entries []source, log io.Writer) error {
	bundle := source{Name: sourceBundleName, URL: route.base.JoinPath(sourceBundleName).String(), MD5: sourceBundleMD5}
	fmt.Fprintf(log, "%s (%.0f MiB)\n", bundle.Name, float64(sourceBundleBytes)/float64(mib))
	progress := &bundleProgress{log: log, next: 32 * mib}
	state, err := cacheSource(ctx, client, dir, bundle, sourceBundleBytes, progress)
	if err != nil {
		return fmt.Errorf("package bundle: %w", err)
	}
	fmt.Fprintln(log, state)
	f, err := os.Open(filepath.Join(dir, bundle.Name))
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() != sourceBundleBytes {
		return fmt.Errorf("package bundle size does not match the pinned release")
	}
	if err := unpackSourceBundle(ctx, f, dir, entries, log); err != nil {
		return err
	}
	fmt.Fprintf(log, "Verified %d LFS systemd source files in %q\n", len(entries), dir)
	return nil
}

type bundleProgress struct {
	log              io.Writer
	downloaded, next int64
}

func (p *bundleProgress) Write(buf []byte) (int, error) {
	p.downloaded += int64(len(buf))
	if p.downloaded >= p.next && p.downloaded <= sourceBundleBytes {
		fmt.Fprintf(p.log, "  Bundle download: %3d%% · %d MiB / %.0f MiB\n", 100*p.downloaded/sourceBundleBytes, p.downloaded/mib, float64(sourceBundleBytes)/float64(mib))
		p.next = p.downloaded + 32*mib
	}
	return len(buf), nil
}

// Never extract arbitrary archive paths or filesystem metadata. Archive
// headers identify only exact release-manifest basenames to publish.
func unpackSourceBundle(ctx context.Context, archive io.Reader, dir string, entries []source, log io.Writer) error {
	wanted := make(map[string]string, len(entries))
	seen := make(map[string]bool, len(entries))
	for _, entry := range entries {
		wanted[entry.Name] = entry.MD5
	}
	r := tar.NewReader(archive)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		header, err := r.Next()
		if err == io.EOF {
			break
		}
		if err == tar.ErrInsecurePath {
			return fmt.Errorf("unexpected package bundle path: %w", err)
		}
		if err != nil {
			return fmt.Errorf("read package bundle: %w", err)
		}
		name := strings.TrimPrefix(header.Name, "./")
		if header.Typeflag == tar.TypeDir && strings.TrimSuffix(name, "/") == packageVersion {
			continue
		}
		folder, file, ok := strings.Cut(name, "/")
		if !ok || folder != packageVersion || !validToken(file, "_.+-") || file == "." || file == ".." || header.Typeflag != tar.TypeReg {
			return fmt.Errorf("unexpected package bundle member %q", header.Name)
		}
		checksum, required := wanted[file]
		if !required {
			continue
		} // The shared release bundle can also contain SysV-only packages.
		if seen[file] {
			return fmt.Errorf("duplicate package bundle member %q", file)
		}
		if header.Size > maxArchiveBytes {
			return fmt.Errorf("package bundle member %q exceeds size limit", file)
		}
		if err := stageBundleMember(r, filepath.Join(dir, file), checksum); err != nil {
			return fmt.Errorf("bundle member %q: %w", file, err)
		}
		seen[file] = true
		fmt.Fprintf(log, "[%d/%d] %s · verified\n", len(seen), len(entries), file)
	}
	for _, entry := range entries {
		if !seen[entry.Name] {
			return fmt.Errorf("package bundle is missing required member %q", entry.Name)
		}
	}
	return nil
}

func stageBundleMember(reader io.Reader, dst, checksum string) error {
	_, err := os.Lstat(dst)
	if os.IsNotExist(err) {
		return publishArchive(dst, reader, checksum)
	}
	if err != nil {
		return err
	}
	f, err := openArchive(dst)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := verifyArchive(io.Discard, f, checksum); err != nil {
		return fmt.Errorf("existing file %q: %w; remove it before retrying", dst, err)
	}
	return verifyArchive(io.Discard, reader, checksum)
}
