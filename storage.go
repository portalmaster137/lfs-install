package main

import (
	"fmt"
	"path"
	"sort"
	"strconv"
	"strings"
)

const (
	workspaceMount = "/sources"
	maxPartitions  = 128
)

var partitionTypes = []string{"ext4", "efi", "swap", "unformatted"}

// PartitionSpec entries are in GPT order. SizeMiB == 0 allocates the space
// remaining after fixed-size entries and the GPT/alignment reserve.
type PartitionSpec struct {
	Type    string `json:"type"`
	SizeMiB int64  `json:"size_mib"`
	Mount   string `json:"mount,omitempty"`
}

func defaultPartitions() []PartitionSpec {
	return []PartitionSpec{{Type: "efi", SizeMiB: 512, Mount: "/boot/efi"}, {Type: "ext4", Mount: "/"}}
}

type Partition struct {
	Number int    `json:"number"`
	Type   string `json:"type"`
	FS     string `json:"filesystem,omitempty"`
	MiB    int64  `json:"approx_mib"`
	Mount  string `json:"mount,omitempty"`
}

func (p PartitionSpec) filesystem() string {
	switch p.Type {
	case "efi":
		return "FAT32"
	case "unformatted":
		return ""
	default:
		return p.Type
	}
}

func (p PartitionSpec) sizeText() string {
	if p.SizeMiB == 0 {
		return "remaining"
	}
	return fmt.Sprintf("%d MiB", p.SizeMiB)
}

func (p PartitionSpec) hasMount() bool { return p.Type == "ext4" || p.Type == "efi" }

func validMount(mount string) bool {
	if mount == "/" {
		return true
	}
	if !strings.HasPrefix(mount, "/") || path.Clean(mount) != mount || len(mount) > 1024 {
		return false
	}
	for _, part := range strings.Split(mount[1:], "/") {
		if !validToken(part, "_.+-") {
			return false
		}
	}
	return true
}

func below(path, parent string) bool {
	return path == parent || strings.HasPrefix(path, strings.TrimSuffix(parent, "/")+"/")
}

func reservedMount(mount string) bool {
	// The boot path has no initramfs: init, its libraries, and fstab must
	// be on root. /usr/local and other nonessential subtrees may be split.
	if mount == "/usr" || below(mount, "/etc") || below(mount, "/.lfs-install") {
		return true
	}
	// Also protect virtual filesystems and merged-/usr/runtime symlinks.
	for _, reserved := range []string{"/dev", "/proc", "/sys", "/run", "/bin", "/sbin", "/lib", "/lib64", "/usr/bin", "/usr/sbin", "/usr/lib", "/usr/lib64", "/var/run", "/var/lock"} {
		if below(mount, reserved) {
			return true
		}
	}
	return false
}

func parsePartitionSize(s string) (int64, error) {
	if s == "remaining" || s == "0" {
		return 0, nil
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("enter a positive size in MiB or 'remaining'")
	}
	return n, nil
}

func validatePartitions(specs []PartitionSpec) (problems []string) {
	mounts := make(map[string]int)
	var grow, espCount, rootCount int
	if len(specs) > maxPartitions {
		return []string{"GPT supports at most 128 entries in this planner."}
	}
	for i, p := range specs {
		prefix := fmt.Sprintf("Partition #%d: ", i+1)
		switch p.Type {
		case "ext4", "efi", "swap", "unformatted":
		default:
			problems = append(problems, prefix+"unsupported type (choose ext4, efi, swap, or unformatted).")
		}
		if p.SizeMiB < 0 {
			problems = append(problems, prefix+"size cannot be negative.")
		}
		if p.SizeMiB == 0 {
			grow++
		} else if p.SizeMiB > 0 && p.SizeMiB < minPartitionMiB(p.Type) {
			problems = append(problems, fmt.Sprintf("%srequires at least %d MiB.", prefix, minPartitionMiB(p.Type)))
		}
		if p.Type == "efi" {
			espCount++
		}
		if p.Type == "ext4" && p.Mount == "/" {
			rootCount++
		}
		if !p.hasMount() {
			if p.Mount != "" {
				problems = append(problems, prefix+"this type cannot have a mount point.")
			}
			continue
		}
		if !validMount(p.Mount) {
			problems = append(problems, prefix+"mount point must be an absolute, canonical path inside LFS.")
			continue
		}
		if reservedMount(p.Mount) {
			problems = append(problems, prefix+"this mount point is reserved by LFS.")
		}
		if prev := mounts[p.Mount]; prev != 0 {
			problems = append(problems, fmt.Sprintf("%s%s also belongs to partition #%d.", prefix, p.Mount, prev))
		}
		mounts[p.Mount] = i + 1
		if p.Type == "efi" && !validEFILocation(p.Mount) {
			problems = append(problems, prefix+"the EFI filesystem cannot replace a system directory or live inside /sources.")
		}
	}
	if rootCount != 1 {
		problems = append(problems, "Define exactly one ext4 root partition mounted at /.")
	}
	if espCount != 1 {
		problems = append(problems, "Define exactly one FAT32 EFI system partition (type efi).")
	} else if esp := mountForType(specs, "efi"); validMount(esp) && esp != "/" {
		for i, p := range specs {
			if p.hasMount() && p.Mount != esp && below(p.Mount, esp) {
				problems = append(problems, fmt.Sprintf("Partition #%d: mount points cannot be inside the EFI filesystem.", i+1))
			}
		}
	}
	if grow > 1 {
		problems = append(problems, "Only one partition can use the remaining disk space.")
	}
	return problems
}

func validEFILocation(mount string) bool {
	for _, dir := range []string{"/", "/home", "/root", "/var", "/tmp", "/tools", "/opt", "/srv", "/mnt", "/media"} {
		if mount == dir {
			return false
		}
	}
	return !below(mount, workspaceMount) && !below(mount, "/etc") && !below(mount, "/usr")
}

func minPartitionMiB(kind string) int64 {
	switch kind {
	case "efi":
		return 260
	case "ext4":
		return 16
	default:
		return 1
	}
}

// Partition sizing is deliberately a MiB preview, not a sector layout.
func allocatePartitions(specs []PartitionSpec, deviceBytes int64) ([]Partition, int64, error) {
	remaining := deviceBytes/mib - 2
	if remaining <= 0 {
		return nil, 0, fmt.Errorf("disk is too small for the GPT layout")
	}
	for _, p := range specs {
		if p.SizeMiB < 0 || p.SizeMiB > remaining {
			return nil, 0, fmt.Errorf("fixed partition sizes do not fit on the target disk")
		}
		remaining -= p.SizeMiB
	}
	layout := make([]Partition, 0, len(specs))
	for i, p := range specs {
		size := p.SizeMiB
		if size == 0 {
			size, remaining = remaining, 0
		}
		if size < minPartitionMiB(p.Type) {
			return nil, 0, fmt.Errorf("partition #%d needs at least %d MiB", i+1, minPartitionMiB(p.Type))
		}
		layout = append(layout, Partition{Number: i + 1, Type: p.Type, FS: p.filesystem(), MiB: size, Mount: p.Mount})
	}
	return layout, remaining, nil
}

// The mount sequence is independent of on-disk order. Canonical mount paths
// sort parent-before-child, with / first.
func mountSequence(layout []Partition) []int {
	mounts := make([]Partition, 0, len(layout))
	for _, p := range layout {
		if p.Mount != "" {
			mounts = append(mounts, p)
		}
	}
	sort.Slice(mounts, func(i, j int) bool { return mounts[i].Mount < mounts[j].Mount })
	order := make([]int, 0, len(mounts))
	for _, p := range mounts {
		order = append(order, p.Number)
	}
	return order
}

func mountForType(specs []PartitionSpec, kind string) string {
	for _, p := range specs {
		if p.Type == kind {
			return p.Mount
		}
	}
	return ""
}

func hasMountAt(specs []PartitionSpec, mount string) bool {
	for _, p := range specs {
		if p.hasMount() && p.Mount == mount {
			return true
		}
	}
	return false
}
