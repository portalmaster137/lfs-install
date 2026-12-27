package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
)

const release = packageVersion + "-systemd"
const mib int64 = 1024 * 1024
const gib int64 = 1024 * mib

// Config contains no credentials. A future execution step must prompt for them.
type Config struct {
	Release    string          `json:"release"`
	Disk       string          `json:"disk"` // /dev/disk/by-id link, not an enumeration-dependent node
	Partitions []PartitionSpec `json:"partitions"`
	Jobs       int             `json:"jobs"` // zero means auto
	Tests      string          `json:"tests"`
	Hostname   string          `json:"hostname"`
	Timezone   string          `json:"timezone"`
	Locale     string          `json:"locale"`
	Keymap     string          `json:"keymap"`
	WiredDHCP  bool            `json:"wired_dhcp"`
	CacheDir   string          `json:"cache_dir"`
	Sources    SourceOptions   `json:"sources"`
}

func defaults() Config {
	return Config{Release: release, Partitions: defaultPartitions(), Tests: "book", Hostname: "lfs", Timezone: "UTC", Locale: "en_US.UTF-8", Keymap: "us"}
}

func loadConfig(path string) (Config, error) {
	f, err := os.Open(path)
	if err != nil {
		return Config{}, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 65537))
	if err != nil {
		return Config{}, err
	}
	if len(data) > 65536 {
		return Config{}, fmt.Errorf("config exceeds 64 KiB")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	type configFields Config
	var fields struct {
		configFields
		LegacyEFI     *int64 `json:"esp_mib"`
		LegacySwap    *int64 `json:"swap_mib"`
		LegacySources *int64 `json:"sources_mib"`
	}
	if err := dec.Decode(&fields); err != nil {
		return Config{}, err
	}
	c := Config(fields.configFields)
	if err := dec.Decode(new(any)); !errors.Is(err, io.EOF) {
		return c, fmt.Errorf("expected exactly one JSON object")
	}
	if c.Release != release {
		return c, fmt.Errorf("config must target release %s", release)
	}
	legacy := fields.LegacyEFI != nil || fields.LegacySwap != nil || fields.LegacySources != nil
	if legacy && c.Partitions != nil {
		return c, fmt.Errorf("use partitions or legacy storage fields, not both")
	}
	if c.Partitions == nil {
		c.Partitions = defaultPartitions()
		if fields.LegacyEFI != nil {
			c.Partitions[0].SizeMiB = *fields.LegacyEFI
		}
		if fields.LegacySources != nil && *fields.LegacySources != 0 {
			c.Partitions = append(c.Partitions, PartitionSpec{Type: "ext4", SizeMiB: *fields.LegacySources, Mount: workspaceMount})
		}
		if fields.LegacySwap != nil && *fields.LegacySwap != 0 {
			c.Partitions = append(c.Partitions, PartitionSpec{Type: "swap", SizeMiB: *fields.LegacySwap})
		}
	}
	return c, nil
}

func saveConfig(path string, c Config) error {
	// Do not overwrite a user's existing file.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(f)
	enc.SetIndent("", "  ")
	writeErr := enc.Encode(c)
	return errors.Join(writeErr, f.Close())
}

type Plan struct {
	Config         Config      `json:"config"`
	Disk           *Disk       `json:"target,omitempty"`
	Layout         []Partition `json:"layout,omitempty"`
	MountOrder     []int       `json:"mount_order,omitempty"`
	UnallocatedMiB int64       `json:"approx_unallocated_mib,omitempty"`
	EFIMount       string      `json:"efi_mount,omitempty"`
	Jobs           int         `json:"effective_jobs"`
	Firmware       string      `json:"firmware"`
	Bootloader     string      `json:"bootloader"`
	BuildDir       string      `json:"build_dir"`
	Problems       []string    `json:"problems"`
	Warnings       []string    `json:"warnings"`
}

func makePlan(c Config, h Host) Plan {
	p := Plan{Config: c, Jobs: c.Jobs, Firmware: h.Firmware, Bootloader: "GRUB x86_64-efi → EFI/BOOT/BOOTX64.EFI", BuildDir: workspaceMount, Problems: []string{}, Warnings: []string{}}
	problem := func(s string) { p.Problems = append(p.Problems, s) }
	p.Problems = append(p.Problems, h.blockers()...)
	if c.Release != release {
		problem("Unsupported LFS release.")
	}
	if c.Jobs == 0 {
		p.Jobs = h.autoJobs()
	} else if c.Jobs < 0 || c.Jobs > 1024 {
		problem("Build jobs must be auto or 1–1024.")
	}
	if c.Tests != "book" && c.Tests != "extended" {
		problem("Test policy must be book or extended.")
	}
	if !validHostname(c.Hostname) {
		problem("Hostname must be a single DNS label (letters, numbers and interior hyphens).")
	}
	if !validZone(c.Timezone) {
		problem("Choose a timezone present in /usr/share/zoneinfo, e.g. UTC or Europe/London.")
	}
	if !validToken(c.Locale, "_.@-") || !validToken(c.Keymap, "_+-") {
		problem("Locale and keymap must be nonempty names without spaces or slashes.")
	}
	if _, err := c.Sources.route(); err != nil {
		problem("Sources: " + err.Error())
	}
	if c.CacheDir == "" {
		p.Warnings = append(p.Warnings, "No source cache selected. A persistent cache is recommended.")
	} else if err := checkCache(c.CacheDir); err != nil {
		problem("Source cache: " + err.Error())
	} else {
		p.Warnings = append(p.Warnings, "Cache backing device and free space have not been verified.")
	}
	storageProblems := validatePartitions(c.Partitions)
	p.Problems = append(p.Problems, storageProblems...)
	if len(storageProblems) == 0 {
		p.EFIMount = mountForType(c.Partitions, "efi")
	}
	for _, d := range h.Disks {
		if c.Disk != "" && d.ID == c.Disk {
			candidate := d
			p.Disk = &candidate
			break
		}
	}
	if p.Disk == nil {
		problem("Select a detected disk with a stable /dev/disk/by-id identity.")
	} else if p.Disk.Blocked != "" {
		problem("Selected disk is unavailable: " + p.Disk.Blocked)
	} else if len(storageProblems) == 0 {
		layout, free, err := allocatePartitions(c.Partitions, p.Disk.Bytes)
		if err != nil {
			problem("Storage: " + err.Error() + ".")
		} else {
			p.Layout, p.UnallocatedMiB = layout, free
			p.MountOrder = mountSequence(layout)
			for _, part := range layout {
				if part.Mount == "/" && part.MiB < 32*1024 {
					p.Warnings = append(p.Warnings, "Root is under 32 GiB; verify there is enough space for the installation.")
				}
				if part.Mount == workspaceMount && part.MiB < 16*1024 {
					p.Warnings = append(p.Warnings, "/sources is under 16 GiB; large package builds may run out of space.")
				}
			}
		}
	}
	return p
}

func validToken(s, extra string) bool {
	if s == "" || len(s) > 128 {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune(extra, r)) {
			return false
		}
	}
	return true
}

func validHostname(s string) bool {
	return len(s) <= 63 && validToken(s, "-") && !strings.HasPrefix(s, "-") && !strings.HasSuffix(s, "-")
}

func parseJobs(s string) (int, error) {
	if s == "auto" {
		return 0, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 || n > 1024 {
		return 0, fmt.Errorf("enter auto or a number from 1 to 1024")
	}
	return n, nil
}
