package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

const installPATH = "/usr/sbin:/usr/bin:/sbin:/bin"

var requiredInstallTools = []string{"sfdisk", "wipefs", "blockdev", "udevadm", "mount", "umount", "mkfs.ext4", "mkfs.fat", "mkswap", "setpriv", "bash"}
var gptTypes = map[string]string{
	"efi":         "C12A7328-F81F-11D2-BA4B-00A0C93EC93B",
	"ext4":        "0FC63DAF-8483-4772-8E79-3D69D8477DE4",
	"unformatted": "0FC63DAF-8483-4772-8E79-3D69D8477DE4",
	"swap":        "0657FD6D-A4AB-43C4-84E5-0933C84B4F4F",
}

func installTool(name string) (string, error) {
	for _, dir := range filepath.SplitList(installPATH) {
		p := filepath.Join(dir, name)
		if info, err := os.Stat(p); err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0 {
			return p, nil
		}
	}
	return "", fmt.Errorf("required host tool %s not found", name)
}

func diskCmd(ctx context.Context, name string, args ...string) (*exec.Cmd, error) {
	path, err := installTool(name)
	if err != nil {
		return nil, err
	}
	return exec.CommandContext(ctx, path, args...), nil
}

func diskOutput(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd, err := diskCmd(ctx, name, args...)
	if err != nil {
		return nil, err
	}
	out, err := cmd.Output()
	if err != nil {
		if e, ok := err.(*exec.ExitError); ok {
			return nil, fmt.Errorf("%s: %w: %s", name, err, strings.TrimSpace(string(e.Stderr)))
		}
		return nil, err
	}
	return out, nil
}

func runDiskCommand(ctx context.Context, log io.Writer, input io.Reader, name string, args ...string) error {
	cmd, err := diskCmd(ctx, name, args...)
	if err != nil {
		return err
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = input, log, log
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

// Derive exact GPT inputs from the approved preview, using a MiB-aligned
// first sector and preserving room for the backup GPT at the end.
func gptScript(layout []Partition, bytes, sector int64) (string, error) {
	if bytes <= 0 || (sector != 512 && sector != 4096) || bytes%sector != 0 || bytes/mib < 3 {
		return "", fmt.Errorf("unsupported target disk geometry")
	}
	perMiB := mib / sector
	start, end := perMiB, (bytes/mib-1)*perMiB
	var b strings.Builder
	b.WriteString("label: gpt\nunit: sectors\n\n")
	for i, p := range layout {
		guid, ok := gptTypes[p.Type]
		if !ok || p.Number != i+1 || p.MiB <= 0 || p.MiB > (end-start)/perMiB {
			return "", fmt.Errorf("partition #%d does not fit the disk geometry", i+1)
		}
		size := p.MiB * perMiB
		fmt.Fprintf(&b, "start=%d, size=%d, type=%s\n", start, size, guid)
		start += size
	}
	if len(layout) == 0 {
		return "", fmt.Errorf("partition layout is empty")
	}
	return b.String(), nil
}

type diskIdentity struct{ Node, Sys, Dev string }

func readDevID(sys string) (string, error) {
	b, err := os.ReadFile(filepath.Join(sys, "dev"))
	if err != nil {
		return "", err
	}
	v := strings.TrimSpace(string(b))
	major, minor, ok := strings.Cut(v, ":")
	_, e1 := strconv.ParseUint(major, 10, 32)
	_, e2 := strconv.ParseUint(minor, 10, 32)
	if !ok || e1 != nil || e2 != nil {
		return "", fmt.Errorf("invalid block-device identity")
	}
	return v, nil
}

func sysForDev(dev string) (string, error) {
	major, minor, ok := strings.Cut(dev, ":")
	_, e1 := strconv.ParseUint(major, 10, 32)
	_, e2 := strconv.ParseUint(minor, 10, 32)
	if !ok || e1 != nil || e2 != nil {
		return "", fmt.Errorf("unrecognized block device %q", dev)
	}
	return filepath.EvalSymlinks(filepath.Join("/sys/dev/block", dev))
}

func partitionFiles(sys string) (map[int]diskIdentity, error) {
	entries, err := os.ReadDir(sys)
	if err != nil {
		return nil, err
	}
	parts := make(map[int]diskIdentity)
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		child := filepath.Join(sys, entry.Name())
		b, err := os.ReadFile(filepath.Join(child, "partition"))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		n, err := strconv.Atoi(strings.TrimSpace(string(b)))
		if err != nil || n < 1 || parts[n].Dev != "" {
			return nil, fmt.Errorf("ambiguous partition numbering in sysfs")
		}
		dev, err := readDevID(child)
		if err != nil {
			return nil, err
		}
		parts[n] = diskIdentity{Node: "/dev/" + entry.Name(), Sys: child, Dev: dev}
	}
	return parts, nil
}

func verifyNode(id diskIdentity) error {
	actual, err := os.Stat(id.Node)
	if err != nil {
		return err
	}
	alias, err := os.Stat(filepath.Join("/dev/block", id.Dev))
	if err != nil {
		return err
	}
	resolved, err := sysForDev(id.Dev)
	if err != nil {
		return err
	}
	if resolved != id.Sys || actual.Mode()&os.ModeDevice == 0 || actual.Mode()&os.ModeCharDevice != 0 || !os.SameFile(actual, alias) {
		return fmt.Errorf("device node no longer matches sysfs: %q", id.Node)
	}
	return nil
}

func archISODisk() (string, error) {
	f, err := os.Open("/proc/self/mountinfo")
	if err != nil {
		return "", err
	}
	defer f.Close()
	var dev string
	s := bufio.NewScanner(f)
	for s.Scan() {
		record := strings.Fields(s.Text())
		if len(record) > 5 && record[4] == "/run/archiso/bootmnt" {
			if dev != "" {
				return "", fmt.Errorf("Arch ISO boot mount is ambiguous")
			}
			dev = record[2]
		}
	}
	if err := s.Err(); err != nil {
		return "", err
	}
	sys, err := sysForDev(dev)
	if err != nil {
		return "", fmt.Errorf("cannot identify Arch ISO backing disk: %w", err)
	}
	if _, err := os.Stat(filepath.Join(sys, "partition")); err == nil {
		sys = filepath.Dir(sys)
	} else if !os.IsNotExist(err) {
		return "", err
	}
	// Refuse loop, device-mapper, network or otherwise virtual boot media;
	// only a direct disk (or a partition on it) is handled here.
	if !strings.HasPrefix(sys, "/sys/devices/") || strings.HasPrefix(sys, "/sys/devices/virtual/") {
		return "", fmt.Errorf("unsupported live-media topology")
	}
	return sys, nil
}

func checkUnused(id diskIdentity) error {
	if err := verifyNode(id); err != nil {
		return err
	}
	holders, err := os.ReadDir(filepath.Join(id.Sys, "holders"))
	if err != nil {
		return err
	}
	if len(holders) != 0 {
		return fmt.Errorf("%q has active block-device holders", id.Node)
	}
	for _, file := range []string{"/proc/self/mountinfo", "/proc/1/mountinfo"} {
		mounts, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		for _, line := range strings.Split(string(mounts), "\n") {
			if fields := strings.Fields(line); len(fields) > 5 && fields[2] == id.Dev {
				return fmt.Errorf("%q is mounted", id.Node)
			}
		}
	}
	swap, err := os.ReadFile("/proc/swaps")
	if err != nil {
		return err
	}
	info, err := os.Stat(id.Node)
	if err != nil {
		return err
	}
	for _, line := range strings.Split(strings.TrimSpace(string(swap)), "\n")[1:] {
		if fields := strings.Fields(line); len(fields) > 0 {
			active, err := os.Stat(fields[0])
			if err != nil {
				return fmt.Errorf("could not verify active swap device %q: %w", fields[0], err)
			}
			if a, ok := active.Sys().(*syscall.Stat_t); ok && active.Mode()&os.ModeDevice != 0 && a.Rdev == info.Sys().(*syscall.Stat_t).Rdev {
				return fmt.Errorf("%q is active swap", id.Node)
			}
		}
	}
	return nil
}

func blankInstallDisk(ctx context.Context, d Disk) (diskIdentity, error) {
	fail := func(err error) (diskIdentity, error) { return diskIdentity{}, err }
	if d.Blocked != "" || len(d.Partitions) > 0 || filepath.Dir(d.ID) != "/dev/disk/by-id" {
		return fail(fmt.Errorf("a blank, eligible disk with a stable by-id link is required"))
	}
	node, err := filepath.EvalSymlinks(d.ID)
	if err != nil {
		return fail(err)
	}
	if node != d.Path || filepath.Dir(node) != "/dev" {
		return fail(fmt.Errorf("disk changed since discovery"))
	}
	sys, err := filepath.EvalSymlinks(filepath.Join("/sys/class/block", filepath.Base(node)))
	if err != nil {
		return fail(err)
	}
	if strings.HasPrefix(sys, "/sys/devices/virtual/") {
		return fail(fmt.Errorf("virtual block devices are not accepted as targets"))
	}
	live, err := archISODisk()
	if err != nil {
		return fail(err)
	}
	if live == sys {
		return fail(fmt.Errorf("refusing the disk backing the live environment"))
	}
	dev, err := readDevID(sys)
	if err != nil {
		return fail(err)
	}
	id := diskIdentity{Node: node, Sys: sys, Dev: dev}
	if err := checkUnused(id); err != nil {
		return fail(err)
	}
	parts, err := partitionFiles(sys)
	if err != nil {
		return fail(err)
	}
	if len(parts) != 0 {
		return fail(fmt.Errorf("target already has partitions"))
	}
	if err := requireNoSignatures(ctx, node); err != nil {
		return fail(err)
	}
	return id, nil
}

func requireNoSignatures(ctx context.Context, node string) error {
	out, err := diskOutput(ctx, "wipefs", "--no-act", "--json", "--output", "TYPE", node)
	if err != nil {
		return err
	}
	var signatures struct {
		Entries []json.RawMessage `json:"signatures"`
	}
	if err := json.Unmarshal(out, &signatures); err != nil {
		return err
	}
	if signatures.Entries == nil || len(signatures.Entries) > 0 {
		return fmt.Errorf("%q is not blank or could not be confirmed blank", node)
	}
	return nil
}
