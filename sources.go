package main

import (
	"bufio"
	"context"
	"crypto/md5" // LFS publishes MD5 checksums for archive integrity, not authentication.
	_ "embed"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

//go:embed recipes/13.1-systemd/wget-list-systemd
var lfsURLs string

//go:embed recipes/13.1-systemd/md5sums
var lfsChecksums string

const maxArchiveBytes = 512 * mib

type source struct {
	Name, URL, MD5 string
}

func parseSources(urlList, sumList string) ([]source, error) {
	sums := make(map[string]string)
	scanner := bufio.NewScanner(strings.NewReader(sumList))
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) == 0 {
			continue
		}
		if len(fields) != 2 {
			return nil, fmt.Errorf("malformed source checksum row")
		}
		hash, err := hex.DecodeString(fields[0])
		name := fields[1]
		if err != nil || len(hash) != md5.Size || !validToken(name, ".+-_") || name == "." || name == ".." || sums[name] != "" {
			return nil, fmt.Errorf("invalid or duplicate checksum for %q", name)
		}
		sums[name] = strings.ToLower(fields[0])
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	var sources []source
	scanner = bufio.NewScanner(strings.NewReader(urlList))
	for scanner.Scan() {
		raw := strings.TrimSpace(scanner.Text())
		if raw == "" {
			continue
		}
		u, err := url.Parse(raw)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return nil, fmt.Errorf("invalid source URL %q", raw)
		}
		name := path.Base(u.Path)
		sum := sums[name]
		if sum == "" {
			return nil, fmt.Errorf("missing checksum or duplicate URL for %q", name)
		}
		sources = append(sources, source{Name: name, URL: raw, MD5: sum})
		delete(sums, name)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if len(sources) == 0 || len(sums) != 0 {
		return nil, fmt.Errorf("source URL and checksum lists don't match")
	}
	return sources, nil
}

func prefetchSources(ctx context.Context, cache string, options SourceOptions, log io.Writer) error {
	if _, err := options.route(); err != nil {
		return err
	}
	if err := checkCache(cache); err != nil {
		return fmt.Errorf("source cache: %w", err)
	}
	dir := filepath.Join(cache, "lfs-"+release)
	if err := os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("release cache is not a directory: %q", dir)
	}
	return downloadSources(ctx, dir, options, log)
}

func downloadSources(ctx context.Context, dir string, options SourceOptions, log io.Writer) error {
	route, err := options.route()
	if err != nil {
		return err
	}
	entries, err := parseSources(lfsURLs, lfsChecksums)
	if err != nil {
		return err
	}
	client := &http.Client{
		Timeout: 20 * time.Minute,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 || req.URL.Scheme != "https" || req.URL.User != nil {
				return fmt.Errorf("refusing unsafe or excessive source redirect")
			}
			return nil
		},
	}
	fmt.Fprintf(log, "Source mirror: %s (%s)\n", options.mirrorLabel(), options.mode())
	if route.bundle {
		return fetchSourceBundle(ctx, client, dir, route, entries, log)
	}
	for i, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		fmt.Fprintf(log, "[%d/%d] %s … ", i+1, len(entries), entry.Name)
		state, err := cacheSource(ctx, client, dir, route.individual(entry), maxArchiveBytes, nil)
		if err != nil {
			fmt.Fprintln(log, "failed")
			return fmt.Errorf("%s: %w", entry.Name, err)
		}
		fmt.Fprintln(log, state)
	}
	fmt.Fprintf(log, "Verified %d LFS source files in %q\n", len(entries), dir)
	return nil
}

func cacheSource(ctx context.Context, client *http.Client, dir string, entry source, limit int64, progress io.Writer) (string, error) {
	dst := filepath.Join(dir, entry.Name)
	if info, err := os.Lstat(dst); err == nil {
		if !info.Mode().IsRegular() || info.Size() > limit {
			return "", fmt.Errorf("invalid existing cache file; inspect %q", dst)
		}
		f, err := os.Open(dst)
		if err != nil {
			return "", err
		}
		defer f.Close()
		if err := verifyArchiveLimit(io.Discard, f, entry.MD5, limit); err != nil {
			return "", fmt.Errorf("existing cache entry %q: %w; remove it before retrying", dst, err)
		}
		return "verified (cached)", nil
	} else if !os.IsNotExist(err) {
		return "", err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, entry.URL, nil)
	if err != nil {
		return "", err
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download returned %s", resp.Status)
	}
	if resp.ContentLength > limit {
		return "", fmt.Errorf("archive exceeds size limit")
	}

	var body io.Reader = resp.Body
	if progress != nil {
		body = io.TeeReader(body, progress)
	}
	if err := publishArchiveLimit(dst, body, entry.MD5, limit); err != nil {
		return "", err
	}
	return "downloaded and verified", nil
}

func publishArchive(dst string, reader io.Reader, checksum string) error {
	return publishArchiveLimit(dst, reader, checksum, maxArchiveBytes)
}

func publishArchiveLimit(dst string, reader io.Reader, checksum string, limit int64) error {
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".partial-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	if err := verifyArchiveLimit(tmp, reader, checksum, limit); err != nil {
		return err
	}
	if err := tmp.Chmod(0644); err != nil {
		return err
	} // readable by the LFS build user
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	// Publish only verified files, without overwriting existing entries.
	if err := os.Link(tmp.Name(), dst); err != nil {
		return fmt.Errorf("publish verified archive (filesystem must support hard links): %w", err)
	}
	return nil
}

func verifyArchive(dst io.Writer, src io.Reader, want string) error {
	return verifyArchiveLimit(dst, src, want, maxArchiveBytes)
}

func verifyArchiveLimit(dst io.Writer, src io.Reader, want string, limit int64) error {
	h := md5.New()
	n, err := io.Copy(io.MultiWriter(dst, h), io.LimitReader(src, limit+1))
	if err != nil {
		return err
	}
	if n > limit {
		return fmt.Errorf("archive exceeds size limit")
	}
	if hex.EncodeToString(h.Sum(nil)) != want {
		return fmt.Errorf("checksum mismatch")
	}
	return nil
}
