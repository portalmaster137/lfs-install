package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// stageSources is for manually mounted targets. It never creates mountpoints,
// mounts filesystems, changes permissions on directories, or formats a disk.
func stageSources(ctx context.Context, c Config, target string, log io.Writer) error {
	if err := checkCache(c.CacheDir); err != nil {
		return fmt.Errorf("source cache: %w", err)
	}
	if problems := validatePartitions(c.Partitions); len(problems) != 0 {
		return fmt.Errorf("invalid storage layout: %s", strings.Join(problems, " "))
	}
	workspace, err := sourcesWorkspace(target, hasMountAt(c.Partitions, workspaceMount))
	if err != nil {
		return err
	}
	entries, err := parseSources(lfsURLs, lfsChecksums)
	if err != nil {
		return err
	}
	cache := filepath.Join(c.CacheDir, "lfs-"+release)
	info, err := os.Lstat(cache)
	if err != nil {
		return fmt.Errorf("release cache: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("release cache must be a real directory")
	}
	for i, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := stageArchive(cache, workspace, entry); err != nil {
			return fmt.Errorf("stage %s: %w", entry.Name, err)
		}
		fmt.Fprintf(log, "[%d/%d] %s · verified in /sources\n", i+1, len(entries), entry.Name)
	}
	return nil
}

func stageArchive(cache, workspace string, entry source) error {
	dst := filepath.Join(workspace, entry.Name)
	if _, err := os.Lstat(dst); err == nil {
		f, err := openArchive(dst)
		if err != nil {
			return err
		}
		defer f.Close()
		return verifyArchive(io.Discard, f, entry.MD5)
	} else if !os.IsNotExist(err) {
		return err
	}
	f, err := openArchive(filepath.Join(cache, entry.Name))
	if err != nil {
		return err
	}
	defer f.Close()
	return publishArchive(dst, f, entry.MD5)
}

func openArchive(name string) (*os.File, error) {
	info, err := os.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxArchiveBytes {
		return nil, fmt.Errorf("not a regular source archive: %q", name)
	}
	return os.Open(name)
}

func sourcesWorkspace(target string, separate bool) (string, error) {
	if !filepath.IsAbs(target) {
		return "", fmt.Errorf("provide an absolute target mount path")
	}
	root, err := filepath.EvalSymlinks(target)
	if err != nil {
		return "", err
	}
	if root == "/" {
		return "", fmt.Errorf("target cannot be the running system root")
	}
	workspace := filepath.Join(root, strings.TrimPrefix(workspaceMount, "/"))
	info, err := os.Lstat(workspace)
	if err != nil {
		return "", fmt.Errorf("prepare the target /sources directory first: %w", err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("target /sources must be a real directory, not a symlink")
	}
	f, err := os.Open("/proc/self/mountinfo")
	if err != nil {
		return "", err
	}
	defer f.Close()
	if err := validateWorkspaceMounts(f, root, workspace, separate); err != nil {
		return "", err
	}
	return workspace, nil
}

func validateWorkspaceMounts(r io.Reader, root, workspace string, separate bool) error {
	escape := strings.NewReplacer(`\`, `\134`, " ", `\040`, "\t", `\011`, "\n", `\012`)
	var rootDev, sourceDev, hostDev, rootFS, sourceFS string
	s := bufio.NewScanner(r)
	for s.Scan() {
		left, right, ok := strings.Cut(s.Text(), " - ")
		mount, remote := strings.Fields(left), strings.Fields(right)
		if !ok || len(mount) < 6 || len(remote) < 1 {
			return fmt.Errorf("invalid mountinfo record")
		}
		switch mount[4] {
		case "/":
			hostDev = mount[2]
		case escape.Replace(root):
			rootDev, rootFS = mount[2], remote[0]
		case escape.Replace(workspace):
			sourceDev, sourceFS = mount[2], remote[0]
		}
	}
	if err := s.Err(); err != nil {
		return err
	}
	if rootDev == "" || hostDev == "" || rootDev == hostDev || rootFS != "ext4" {
		return fmt.Errorf("target must be a separately mounted ext4 filesystem, not the host root filesystem")
	}
	if separate && (sourceDev == "" || sourceDev == rootDev || sourceDev == hostDev || sourceFS != "ext4") {
		return fmt.Errorf("config requires a separate ext4 filesystem mounted at target /sources")
	}
	if !separate && sourceDev != "" {
		return fmt.Errorf("target /sources is mounted separately but the config uses root storage")
	}
	return nil
}
