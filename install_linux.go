package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func enterInstallNamespace(configPath string) error {
	if os.Geteuid() != 0 {
		return fmt.Errorf("the install command needs root on the Arch live ISO")
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	configPath, err = filepath.Abs(configPath)
	if err != nil {
		return err
	}
	original, err := os.Readlink("/proc/self/ns/mnt")
	if err != nil {
		return err
	}
	unshare, err := installTool("unshare")
	if err != nil {
		return err
	}
	return syscall.Exec(unshare, []string{unshare, "--mount", "--propagation", "private", "--", self, "_install-private", "--config", configPath, "--original-mntns", original}, os.Environ())
}

func requirePrivateInstall(original string) error {
	if os.Geteuid() != 0 {
		return fmt.Errorf("install requires root")
	}
	actual, err := os.Readlink("/proc/self/ns/mnt")
	if err != nil {
		return err
	}
	if !strings.HasPrefix(original, "mnt:[") || actual == original {
		return fmt.Errorf("installer must enter a new mount namespace")
	}
	data, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return err
	}
	for _, line := range strings.Split(string(data), "\n") {
		mount, _, ok := strings.Cut(line, " - ")
		if !ok {
			continue
		}
		fields := strings.Fields(mount)
		for i := 6; i < len(fields); i++ {
			if strings.HasPrefix(fields[i], "shared:") || strings.HasPrefix(fields[i], "master:") {
				return fmt.Errorf("install mount namespace is not recursively private")
			}
		}
	}
	return nil
}

func readNumber(ctx context.Context, name string, args ...string) (int64, error) {
	out, err := diskOutput(ctx, name, args...)
	if err != nil {
		return 0, err
	}
	n, err := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid numeric result from %s: %w", name, err)
	}
	return n, nil
}

func workspaceFits(plan Plan) bool {
	for _, p := range plan.Layout {
		if p.Mount == workspaceMount {
			return p.MiB >= 16*1024
		}
	}
	for _, p := range plan.Layout {
		if p.Mount == "/" {
			return p.MiB >= 16*1024
		}
	}
	return false
}

func install(ctx context.Context, c Config, original string, screen io.Writer) error {
	if err := requirePrivateInstall(original); err != nil {
		return err
	}
	if err := os.Setenv("PATH", installPATH); err != nil {
		return err
	}
	if err := os.Setenv("LC_ALL", "C"); err != nil {
		return err
	}
	for _, name := range requiredInstallTools {
		if _, err := installTool(name); err != nil {
			return err
		}
	}
	// This workflow downloads to the target, not to the optional host cache.
	c.CacheDir = ""
	h := inspectHost()
	p := makePlan(c, h)
	if len(p.Problems) != 0 {
		return fmt.Errorf("install plan has blockers:\n%s", strings.Join(p.Problems, "\n"))
	}
	if !workspaceFits(p) {
		return fmt.Errorf("the filesystem containing /sources must be at least 16 GiB for this build")
	}
	if err := checkBuildHost(ctx, screen); err != nil {
		return err
	}
	id, err := blankInstallDisk(ctx, *p.Disk)
	if err != nil {
		return err
	}
	lock, err := os.OpenFile("/run/lock/lfs-install.lock", os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return fmt.Errorf("target already locked or lock unavailable: %w", err)
	}
	bytes, err := readNumber(ctx, "blockdev", "--getsize64", id.Node)
	if err != nil {
		return err
	}
	if bytes != p.Disk.Bytes {
		return fmt.Errorf("disk size changed since preview")
	}
	sector, err := readNumber(ctx, "blockdev", "--getss", id.Node)
	if err != nil {
		return err
	}
	script, err := gptScript(p.Layout, bytes, sector)
	if err != nil {
		return err
	}

	// Only the operator at the controlling terminal may authorize disk writes.
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		return fmt.Errorf("an interactive terminal is required: %w", err)
	}
	fmt.Fprintln(tty, strings.Split(planReport(p), "Preview only.")[0])
	token := "ERASE " + filepath.Base(p.Disk.ID)
	fmt.Fprintf(tty, "This writes a new GPT and formats the selected partitions.\nSources download to the target after mounting; Internet access is required.\nType %q to continue: ", token)
	answer := make(chan bool, 1)
	go func() {
		defer tty.Close()
		s := bufio.NewScanner(tty)
		s.Buffer(make([]byte, 256), 4096)
		answer <- s.Scan() && s.Text() == token
	}()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case accepted := <-answer:
		if !accepted {
			return fmt.Errorf("confirmation did not match; no disk changes made")
		}
	}

	// Re-read selected device and geometry after waiting for confirmation.
	fresh := makePlan(c, inspectHost())
	if len(fresh.Problems) != 0 || fresh.Disk == nil || fresh.Disk.ID != p.Disk.ID || fresh.Disk.Model != p.Disk.Model || fresh.Disk.Serial != p.Disk.Serial || fresh.Disk.Bytes != bytes {
		return fmt.Errorf("target changed during confirmation; no disk changes made")
	}
	rechecked, err := blankInstallDisk(ctx, *fresh.Disk)
	if err != nil {
		return err
	}
	nowSector, err := readNumber(ctx, "blockdev", "--getss", rechecked.Node)
	if err != nil {
		return err
	}
	if rechecked != id || nowSector != sector {
		return fmt.Errorf("disk identity or geometry changed; no disk changes made")
	}

	fmt.Fprintln(screen, "[1/4] Writing the reviewed GPT layout")
	if err := applyInstall(ctx, p, id, script, screen); err != nil {
		return fmt.Errorf("install did not finish; the target may contain a partial installation. Do not retry on this disk without inspecting it: %w", err)
	}
	fmt.Fprintln(screen, "Chapter 5 and the first three Chapter 6 recipes completed. This milestone is not a bootable LFS install.")
	return nil
}

// Keep the book's stable LFS prefix: the first toolchain records a sysroot,
// so a future continuation must remount at the same path.
const installRoot = "/mnt/lfs"

func prepareInstallRoot() (bool, error) {
	mnt, err := os.Lstat("/mnt")
	if err != nil || !mnt.IsDir() {
		return false, fmt.Errorf("/mnt must exist as a real directory")
	}
	mountInfo, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return false, err
	}
	for _, line := range strings.Split(string(mountInfo), "\n") {
		if f := strings.Fields(line); len(f) > 5 && below(f[4], installRoot) {
			return false, fmt.Errorf("%s already has mounts", installRoot)
		}
	}
	if err := os.Mkdir(installRoot, 0755); err == nil {
		return true, nil
	} else if !os.IsExist(err) {
		return false, err
	}
	info, err := os.Lstat(installRoot)
	if err != nil || !info.IsDir() {
		return false, fmt.Errorf("%s must be a real directory", installRoot)
	}
	entries, err := os.ReadDir(installRoot)
	if err != nil {
		return false, err
	}
	if len(entries) != 0 {
		return false, fmt.Errorf("%s is not empty", installRoot)
	}
	return false, nil
}

func applyInstall(ctx context.Context, p Plan, id diskIdentity, script string, log io.Writer) (retErr error) {
	root := installRoot
	created, err := prepareInstallRoot()
	if err != nil {
		return err
	}
	var mounts []string
	defer func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		for i := len(mounts) - 1; i >= 0; i-- {
			if err := runDiskCommand(cleanupCtx, log, nil, "umount", "--", mounts[i]); err != nil {
				retErr = errors.Join(retErr, err)
			}
		}
		if created {
			if err := os.Remove(root); err != nil {
				retErr = errors.Join(retErr, err)
			}
		}
	}()
	if err := runDiskCommand(ctx, log, strings.NewReader(script), "sfdisk", "--lock=yes", "--wipe=never", "--wipe-partitions=never", "--", id.Node); err != nil {
		return err
	}
	if err := runDiskCommand(ctx, log, nil, "udevadm", "settle", "--timeout=20"); err != nil {
		return err
	}
	parts, err := partitionFiles(id.Sys)
	if err != nil {
		return err
	}
	if len(parts) != len(p.Layout) {
		return fmt.Errorf("kernel did not report the expected partition table")
	}
	if err := verifyPartitionGeometry(p.Layout, parts); err != nil {
		return err
	}
	for _, part := range p.Layout {
		if err := checkUnused(parts[part.Number]); err != nil {
			return err
		}
		if part.Type != "unformatted" {
			if err := requireNoSignatures(ctx, parts[part.Number].Node); err != nil {
				return err
			}
		}
	}
	fmt.Fprintln(log, "[2/4] Formatting and mounting the target filesystems")
	for _, part := range p.Layout {
		node := parts[part.Number].Node
		if err := checkUnused(parts[part.Number]); err != nil {
			return err
		}
		switch part.Type {
		case "efi":
			err = runDiskCommand(ctx, log, nil, "mkfs.fat", "-F", "32", node)
		case "ext4":
			err = runDiskCommand(ctx, log, nil, "mkfs.ext4", node)
		case "swap":
			err = runDiskCommand(ctx, log, nil, "mkswap", node)
		}
		if err != nil {
			return err
		}
	}
	for _, number := range p.MountOrder {
		part := p.Layout[number-1]
		target, err := makeTargetDir(root, part.Mount)
		if err != nil {
			return err
		}
		fstype := "ext4"
		if part.Type == "efi" {
			fstype = "vfat"
		}
		if err := checkUnused(parts[number]); err != nil {
			return err
		}
		if err := runDiskCommand(ctx, log, nil, "mount", "--internal-only", "-o", "nosuid,nodev", "-t", fstype, "--", parts[number].Node, target); err != nil {
			return err
		}
		mounts = append(mounts, target)
	}
	if _, err := makeTargetDir(root, workspaceMount); err != nil {
		return err
	}
	workspace, err := sourcesWorkspace(root, hasMountAt(p.Config.Partitions, workspaceMount))
	if err != nil {
		return err
	}
	state, err := makeTargetDir(root, "/.lfs-install")
	if err != nil {
		return err
	}
	if err := saveConfig(filepath.Join(state, "config.json"), p.Config); err != nil {
		return err
	}
	file, err := os.OpenFile(filepath.Join(state, "install.log"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer file.Close()
	record := io.MultiWriter(log, file)
	fmt.Fprintln(record, "[3/4] Downloading and verifying sources directly on the target")
	if err := downloadSources(ctx, workspace, p.Config.Sources, record); err != nil {
		return err
	}
	fmt.Fprintln(record, "[4/4] Building the implemented temporary-system recipes")
	if err := runTemporaryBuild(ctx, root, workspace, state, p.Jobs, buildCheckpoint{Release: release}, log); err != nil {
		return err
	}
	fmt.Fprintln(record, "Completed the implemented temporary-system recipes through Bash in Chapter 6.")
	return file.Sync()
}

func verifyPartitionGeometry(layout []Partition, parts map[int]diskIdentity) error {
	// Linux sysfs reports these values in 512-byte units on all sector sizes.
	start := mib / 512
	for _, p := range layout {
		id, ok := parts[p.Number]
		if !ok {
			return fmt.Errorf("partition #%d is missing", p.Number)
		}
		for name, want := range map[string]int64{"start": start, "size": p.MiB * mib / 512} {
			data, err := os.ReadFile(filepath.Join(id.Sys, name))
			if err != nil {
				return err
			}
			value, err := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64)
			if err != nil || value != want {
				return fmt.Errorf("partition #%d has unexpected %s", p.Number, name)
			}
		}
		start += p.MiB * mib / 512
	}
	return nil
}

func makeTargetDir(root, mount string) (string, error) {
	if !validMount(mount) {
		return "", fmt.Errorf("invalid LFS mount point %q", mount)
	}
	current := root
	if mount == "/" {
		return current, nil
	}
	for _, component := range strings.Split(mount[1:], "/") {
		current = filepath.Join(current, component)
		if err := os.Mkdir(current, 0755); err != nil && !os.IsExist(err) {
			return "", err
		}
		info, err := os.Lstat(current)
		if err != nil {
			return "", err
		}
		if !info.IsDir() {
			return "", fmt.Errorf("refusing non-directory in target mount path: %q", current)
		}
	}
	return current, nil
}
