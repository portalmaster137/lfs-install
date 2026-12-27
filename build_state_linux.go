package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
)

const checkpointFile = "build-checkpoint.json"

type buildCheckpoint struct {
	Release    string   `json:"release"`
	Completed  []string `json:"completed"`
	InProgress string   `json:"in_progress,omitempty"`
}

func (c buildCheckpoint) validate(steps []buildRecipe) error {
	if c.Release != release || len(c.Completed) > len(steps) {
		return fmt.Errorf("build checkpoint does not match the pinned release or recipe list")
	}
	for i, id := range c.Completed {
		if id != steps[i].id {
			return fmt.Errorf("completed recipes are not a prefix of the pinned build order")
		}
	}
	if c.InProgress != "" && (len(c.Completed) == len(steps) || c.InProgress != steps[len(c.Completed)].id) {
		return fmt.Errorf("invalid in-progress recipe in checkpoint")
	}
	return nil
}

func readBuildCheckpoint(dir string) (buildCheckpoint, error) {
	var c buildCheckpoint
	file, err := ownedStateFile(filepath.Join(dir, checkpointFile))
	if err != nil {
		return c, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, 65537))
	if err != nil {
		return c, err
	}
	if len(data) > 65536 {
		return c, fmt.Errorf("build checkpoint is too large")
	}
	if err := json.Unmarshal(data, &c); err != nil {
		return c, err
	}
	return c, c.validate(temporaryRecipes)
}

func saveBuildCheckpoint(dir string, c buildCheckpoint) error {
	if err := c.validate(temporaryRecipes); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".checkpoint-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if err := json.NewEncoder(f).Encode(c); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(f.Name(), filepath.Join(dir, checkpointFile)); err != nil {
		return err
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

func ownedStateFile(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Sys().(*syscall.Stat_t).Uid != 0 || info.Mode().Perm()&022 != 0 {
		f.Close()
		return nil, fmt.Errorf("not a trusted root-owned state file: %q", path)
	}
	return f, nil
}

func adoptLegacyBinutils(ctx context.Context, root, workspace, dir string) (buildCheckpoint, error) {
	state := buildCheckpoint{Release: release}
	f, err := ownedStateFile(filepath.Join(dir, "install.log"))
	if err != nil {
		return state, err
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	s.Buffer(make([]byte, 4096), 4<<20)
	const marker = "Binutils pass 1 finished. Remaining recipes are not yet implemented."
	finished := false
	for s.Scan() {
		if s.Text() == marker {
			finished = true
			break
		}
	}
	if err := s.Err(); err != nil {
		return state, err
	}
	if !finished {
		return state, fmt.Errorf("legacy install log does not record a successful Binutils pass 1")
	}
	for _, tool := range []string{"ld", "as", "readelf"} {
		info, err := os.Stat(filepath.Join(root, "tools/bin", buildTriplet+"-"+tool))
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
			return state, fmt.Errorf("legacy Binutils is missing executable %s", tool)
		}
	}
	work, home, err := builderScratch(workspace, "check-binutils")
	if err != nil {
		return state, err
	}
	defer os.RemoveAll(work)
	var version bytes.Buffer
	if err := runBuilder(ctx, root, work, home, nil, &version, filepath.Join(root, "tools/bin", buildTriplet+"-ld"), "--version"); err != nil {
		return state, err
	}
	line, _, _ := strings.Cut(version.String(), "\n")
	if !strings.Contains(line, "GNU ld") || !slices.Contains(strings.Fields(line), "2.47") {
		return state, fmt.Errorf("legacy target does not contain the expected GNU Binutils 2.47")
	}
	state.Completed = []string{"binutils-pass1"}
	return state, saveBuildCheckpoint(dir, state)
}

func continueBuild(ctx context.Context, screen io.Writer) error {
	if os.Geteuid() != 0 || runtime.GOARCH != "amd64" {
		return fmt.Errorf("continue-build requires root on x86-64 Linux")
	}
	root := installRoot
	if p, err := filepath.EvalSymlinks(root); err != nil || p != root {
		return fmt.Errorf("mount the existing LFS target at %s", root)
	}
	lock, err := os.OpenFile("/run/lock/lfs-install.lock", os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return fmt.Errorf("another install or build is active: %w", err)
	}
	dir := filepath.Join(root, ".lfs-install")
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Sys().(*syscall.Stat_t).Uid != 0 || info.Mode().Perm()&022 != 0 {
		return fmt.Errorf("no trusted installer state directory on %s", root)
	}
	config := filepath.Join(dir, "config.json")
	f, err := ownedStateFile(config)
	if err != nil {
		return err
	}
	f.Close()
	c, err := loadConfig(config)
	if err != nil {
		return err
	}
	if problems := validatePartitions(c.Partitions); len(problems) != 0 {
		return fmt.Errorf("invalid saved layout: %s", strings.Join(problems, " "))
	}
	if err := verifyContinuationMounts(ctx, root, c); err != nil {
		return err
	}
	workspace, err := sourcesWorkspace(root, hasMountAt(c.Partitions, workspaceMount))
	if err != nil {
		return err
	}
	if err := checkBuildHost(ctx, screen); err != nil {
		return err
	}
	state, err := readBuildCheckpoint(dir)
	if os.IsNotExist(err) {
		state, err = adoptLegacyBinutils(ctx, root, workspace, dir)
		if err == nil {
			fmt.Fprintln(screen, "Found the previous Binutils pass 1; continuing with GCC.")
		}
	}
	if err != nil {
		return err
	}
	jobs := c.Jobs
	if jobs == 0 {
		jobs = (Host{CPUs: runtime.NumCPU(), RAM: memAvailable()}).autoJobs()
	}
	return runTemporaryBuild(ctx, root, workspace, dir, jobs, state, screen)
}

func verifyContinuationMounts(ctx context.Context, root string, c Config) error {
	if filepath.Dir(c.Disk) != "/dev/disk/by-id" {
		return fmt.Errorf("saved target is missing its disk identity")
	}
	node, err := filepath.EvalSymlinks(c.Disk)
	if err != nil || filepath.Dir(node) != "/dev" {
		return fmt.Errorf("cannot resolve saved target disk %q", c.Disk)
	}
	sys, err := filepath.EvalSymlinks(filepath.Join("/sys/class/block", filepath.Base(node)))
	if err != nil {
		return err
	}
	dev, err := readDevID(sys)
	if err != nil {
		return err
	}
	if err := verifyNode(diskIdentity{Node: node, Sys: sys, Dev: dev}); err != nil {
		return err
	}
	bytes, err := readNumber(ctx, "blockdev", "--getsize64", node)
	if err != nil {
		return err
	}
	layout, _, err := allocatePartitions(c.Partitions, bytes)
	if err != nil {
		return err
	}
	parts, err := partitionFiles(sys)
	if err != nil {
		return err
	}
	if len(parts) != len(layout) {
		return fmt.Errorf("saved layout and disk partition counts differ")
	}
	if err := verifyPartitionGeometry(layout, parts); err != nil {
		return err
	}
	expected := make(map[string]expectedMount)
	for _, p := range layout {
		if p.Mount == "" {
			continue
		}
		where := root
		if p.Mount != "/" {
			where += p.Mount
		}
		resolved, err := filepath.EvalSymlinks(where)
		if err != nil || resolved != where {
			return fmt.Errorf("not a real mount path: %q", where)
		}
		fs := "ext4"
		if p.Type == "efi" {
			fs = "vfat"
		}
		expected[where] = expectedMount{dev: parts[p.Number].Dev, fs: fs}
	}
	f, err := os.Open("/proc/self/mountinfo")
	if err != nil {
		return err
	}
	defer f.Close()
	return matchContinuationMounts(f, root, expected)
}

type expectedMount struct{ dev, fs string }

func matchContinuationMounts(r io.Reader, root string, expected map[string]expectedMount) error {
	seen := make(map[string]bool)
	s := bufio.NewScanner(r)
	for s.Scan() {
		left, right, found := strings.Cut(s.Text(), " - ")
		before, after := strings.Fields(left), strings.Fields(right)
		if !found || len(before) < 6 || len(after) < 1 {
			return fmt.Errorf("invalid mountinfo")
		}
		where := before[4]
		if !below(where, root) {
			continue
		}
		p, ok := expected[where]
		if !ok || seen[where] || before[2] != p.dev || before[3] != "/" || after[0] != p.fs {
			return fmt.Errorf("mount at %q does not match the saved layout; remove unexpected mounts and mount the correct partitions", where)
		}
		seen[where] = true
	}
	if err := s.Err(); err != nil {
		return err
	}
	for where := range expected {
		if !seen[where] {
			return fmt.Errorf("mount the saved partition at %q before continuing", where)
		}
	}
	return nil
}
