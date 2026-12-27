package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

type Disk struct {
	ID         string          `json:"by_id"`
	Path       string          `json:"path"`
	Model      string          `json:"model"`
	Serial     string          `json:"serial"`
	Bytes      int64           `json:"bytes"`
	Partitions []PartitionInfo `json:"existing_partitions"`
	Blocked    string          `json:"blocked,omitempty"`
}

type PartitionInfo struct {
	Path  string `json:"path"`
	FS    string `json:"filesystem"`
	Bytes int64  `json:"bytes"`
}

type Host struct {
	Firmware   string
	SecureBoot string
	CPUs       int
	RAM        int64 // available bytes at discovery time
	Disks      []Disk
	Missing    []string
	DiskErr    string
}

func (h Host) blockers() []string {
	var problems []string
	if h.Firmware != "64-bit UEFI" {
		problems = append(problems, "This installer targets x86-64 hosts booted in 64-bit UEFI mode.")
	} else if h.SecureBoot != "off" {
		problems = append(problems, "Secure Boot must be off; detected state: "+h.SecureBoot+".")
	}
	if len(h.Missing) != 0 {
		problems = append(problems, "Missing commands: "+strings.Join(h.Missing, ", ")+".")
	}
	if h.DiskErr != "" {
		problems = append(problems, "Disk inventory: "+h.DiskErr)
	}
	return problems
}

func (h Host) autoJobs() int {
	// Conservative starting point, not a hard guarantee for large packages.
	return min(1024, max(1, h.CPUs), max(1, int(h.RAM/(2*gib))))
}

func inspectHost() Host {
	h := Host{CPUs: runtime.NumCPU(), RAM: memAvailable(), Firmware: "unknown or BIOS", SecureBoot: "unknown"}
	if size, err := os.ReadFile("/sys/firmware/efi/fw_platform_size"); err == nil {
		switch strings.TrimSpace(string(size)) {
		case "64":
			if runtime.GOARCH == "amd64" {
				h.Firmware = "64-bit UEFI"
			}
		case "32":
			h.Firmware = "32-bit UEFI"
		}
	}
	if value, err := os.ReadFile("/sys/firmware/efi/efivars/SecureBoot-8be4df61-93ca-11d2-aa0d-00e098032b8c"); err == nil && len(value) == 5 {
		switch value[4] {
		case 0:
			h.SecureBoot = "off"
		case 1:
			h.SecureBoot = "on"
		}
	}
	for _, cmd := range strings.Fields("bash awk bison diff find g++ gcc grep gzip ld lsblk m4 make makeinfo patch perl python3 sfdisk sed tar xz mkfs.ext4 mkfs.fat mount umount") {
		if _, err := exec.LookPath(cmd); err != nil {
			h.Missing = append(h.Missing, cmd)
		}
	}
	var err error
	h.Disks, err = inspectDisks()
	if err != nil {
		h.DiskErr = err.Error()
	}
	return h
}

func memAvailable() int64 {
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return 0
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	for s.Scan() {
		fields := strings.Fields(s.Text())
		if len(fields) == 3 && fields[0] == "MemAvailable:" && fields[2] == "kB" {
			v, _ := strconv.ParseInt(fields[1], 10, 54)
			return v * 1024
		}
	}
	return 0
}

type blockDevice struct {
	Path      string        `json:"path"`
	Type      string        `json:"type"`
	Model     string        `json:"model"`
	Serial    string        `json:"serial"`
	Size      int64         `json:"size"`
	Transport string        `json:"tran"`
	FS        string        `json:"fstype"`
	Removable bool          `json:"rm"`
	ReadOnly  bool          `json:"ro"`
	Mounts    []string      `json:"mountpoints"`
	Children  []blockDevice `json:"children"`
}

func inspectDisks() ([]Disk, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "lsblk", "--json", "--bytes", "--tree", "--output", "PATH,TYPE,MODEL,SERIAL,SIZE,TRAN,FSTYPE,RM,RO,MOUNTPOINTS").Output()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, fmt.Errorf("lsblk: %w", err)
	}
	var tree struct {
		Devices []blockDevice `json:"blockdevices"`
	}
	if err := json.Unmarshal(out, &tree); err != nil {
		return nil, fmt.Errorf("decode lsblk: %w", err)
	}
	if tree.Devices == nil {
		return nil, fmt.Errorf("lsblk returned no device inventory")
	}
	ids, err := diskIDs("/dev/disk/by-id")
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	return convertDisks(tree.Devices, ids), nil
}

func diskIDs(dir string) (map[string]string, error) {
	entries, err := os.ReadDir(dir) // sorted by name: select a deterministic alias
	if err != nil {
		return nil, err
	}
	ids := make(map[string]string)
	for _, entry := range entries {
		if entry.Type()&os.ModeSymlink == 0 {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		resolved, err := filepath.EvalSymlinks(path)
		if err == nil && ids[resolved] == "" {
			ids[resolved] = path
		}
	}
	return ids, nil
}

func convertDisks(devices []blockDevice, ids map[string]string) []Disk {
	var disks []Disk
	for _, b := range devices {
		if b.Type != "disk" {
			continue
		}
		d := Disk{ID: ids[b.Path], Path: b.Path, Model: strings.TrimSpace(b.Model), Serial: strings.TrimSpace(b.Serial), Bytes: b.Size, Partitions: []PartitionInfo{}}
		for _, part := range b.Children {
			if part.Type == "part" {
				d.Partitions = append(d.Partitions, PartitionInfo{part.Path, part.FS, part.Size})
			}
		}
		switch {
		case b.Removable || strings.EqualFold(b.Transport, "usb"):
			d.Blocked = "USB and removable disks are excluded from this preview"
		case b.ReadOnly:
			d.Blocked = "read-only disk"
		case busyDevice(b):
			d.Blocked = "a device is mounted, in use as swap, or has a non-partition child"
		case d.ID == "":
			d.Blocked = "no stable by-id link"
		}
		disks = append(disks, d)
	}
	slices.SortFunc(disks, func(a, b Disk) int { return strings.Compare(a.Path, b.Path) })
	return disks
}

func busyDevice(b blockDevice) bool {
	for _, mount := range b.Mounts {
		if mount != "" {
			return true
		}
	}
	// Even inactive swap is excluded until active-swap checks are implemented.
	if b.FS == "swap" {
		return true
	}
	for _, child := range b.Children {
		if child.Type != "part" || busyDevice(child) {
			return true
		}
	}
	return false
}

func validZone(zone string) bool {
	if zone == "" || len(zone) > 128 || filepath.IsAbs(zone) {
		return false
	}
	for _, part := range strings.Split(zone, "/") {
		if !validToken(part, "_+-") {
			return false
		}
	}
	f, err := os.Open(filepath.Join("/usr/share/zoneinfo", zone))
	if err != nil {
		return false
	}
	defer f.Close()
	var magic [4]byte
	n, err := f.Read(magic[:])
	return err == nil && n == len(magic) && string(magic[:]) == "TZif"
}

func checkCache(path string) error {
	if !filepath.IsAbs(path) {
		return fmt.Errorf("enter an absolute path")
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("path must be an existing directory")
	}
	return nil
}
