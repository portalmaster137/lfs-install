package main

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestPlanLayout(t *testing.T) {
	c := defaults()
	c.Disk = "/dev/disk/by-id/test"
	c.Partitions = append(c.Partitions, PartitionSpec{Type: "swap", SizeMiB: 1024})
	h := Host{Firmware: "64-bit UEFI", SecureBoot: "off", CPUs: 16, RAM: 8 * gib, Disks: []Disk{{ID: c.Disk, Bytes: 64 * gib}}}
	p := makePlan(c, h)
	if p.Jobs != 4 {
		t.Errorf("jobs = %d; want 4", p.Jobs)
	}
	if len(p.Layout) != 3 {
		t.Fatalf("layout = %+v; problems = %v", p.Layout, p.Problems)
	}
	if p.Layout[1].MiB != 64*1024-512-1024-2 {
		t.Errorf("unexpected root size: %v", p.Layout[1])
	}
	if p.Layout[2].FS != "swap" {
		t.Errorf("expected swap: %v", p.Layout[2])
	}
	h.Disks[0].Blocked = "mounted"
	p = makePlan(c, h)
	if len(p.Layout) != 0 || len(p.Problems) == 0 {
		t.Fatal("blocked disk produced a layout")
	}
}

func TestCustomPartitionLayout(t *testing.T) {
	c := defaults()
	c.Disk = "/dev/disk/by-id/test"
	c.Partitions = []PartitionSpec{
		{Type: "efi", SizeMiB: 512, Mount: "/boot/efi"},
		{Type: "ext4", Mount: "/home"},
		{Type: "ext4", SizeMiB: 1024, Mount: "/boot"},
		{Type: "ext4", SizeMiB: 32 * 1024, Mount: "/"},
		{Type: "ext4", SizeMiB: 32 * 1024, Mount: "/sources"},
		{Type: "swap", SizeMiB: 1024},
		{Type: "unformatted", SizeMiB: 512},
	}
	h := Host{Firmware: "64-bit UEFI", SecureBoot: "off", Disks: []Disk{{ID: c.Disk, Bytes: 80 * gib}}}
	p := makePlan(c, h)
	if len(p.Layout) != 7 {
		t.Fatalf("layout = %+v; problems = %v", p.Layout, p.Problems)
	}
	if !slices.Equal(p.MountOrder, []int{4, 3, 1, 2, 5}) {
		t.Errorf("wrong mount order: %v", p.MountOrder)
	}
	if p.Layout[1].Mount != "/home" || p.Layout[1].MiB != 80*1024-64*1024-2*1024-1024-2 {
		t.Errorf("wrong remainder: %+v", p.Layout[1])
	}
	if p.EFIMount != "/boot/efi" || p.UnallocatedMiB != 0 {
		t.Errorf("unexpected plan: %+v", p)
	}
	h.Disks[0].Bytes = 64 * gib
	p = makePlan(c, h)
	if len(p.Layout) != 0 || len(p.Problems) == 0 {
		t.Fatal("accepted a layout whose fixed partitions do not fit")
	}
}

func TestValidatePartitionSpecs(t *testing.T) {
	for _, tc := range []struct {
		added PartitionSpec
		want  string
	}{
		{PartitionSpec{Type: "ext4", Mount: "/home"}, "Only one partition"},
		{PartitionSpec{Type: "ext4", Mount: "/", SizeMiB: 32}, "exactly one ext4 root"},
		{PartitionSpec{Type: "ext4", Mount: "/dev/shm", SizeMiB: 32}, "reserved"},
		{PartitionSpec{Type: "ext4", Mount: "/mnt/../home", SizeMiB: 32}, "canonical"},
		{PartitionSpec{Type: "ext4", Mount: "/boot/efi/EFI", SizeMiB: 32}, "inside the EFI filesystem"},
		{PartitionSpec{Type: "swap", Mount: "/swap", SizeMiB: 512}, "cannot have a mount point"},
	} {
		problems := strings.Join(validatePartitions(append(defaultPartitions(), tc.added)), "\n")
		if !strings.Contains(problems, tc.want) {
			t.Errorf("%+v: expected %q in %q", tc.added, tc.want, problems)
		}
	}
}

func TestFixedSizesLeaveUnallocatedSpace(t *testing.T) {
	partitions := defaultPartitions()
	partitions[1].SizeMiB = 32 * 1024
	_, remaining, err := allocatePartitions(partitions, 40*gib)
	if err != nil || remaining != 8*1024-512-2 {
		t.Fatalf("unallocated = %d, err = %v", remaining, err)
	}
}

func TestInventoryBlocksMountedDescendantAndUSB(t *testing.T) {
	devices := []blockDevice{
		{Path: "/dev/sda", Type: "disk", Children: []blockDevice{{Path: "/dev/sda1", Type: "part", Mounts: []string{"/run/archiso/bootmnt"}}}},
		{Path: "/dev/sdb", Type: "disk", Transport: "usb"},
		{Path: "/dev/sdc", Type: "disk"},
		{Path: "/dev/sdd", Type: "disk"},
	}
	ids := map[string]string{"/dev/sda": "first", "/dev/sdb": "second", "/dev/sdc": "third"}
	disks := convertDisks(devices, ids)
	for i, want := range []bool{true, true, false, true} {
		if got := disks[i].Blocked != ""; got != want {
			t.Errorf("%s blocked = %t; want %t", disks[i].Path, got, want)
		}
	}
}

func TestConfigRoundTripAndNoOverwrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lfs-config.json")
	want := defaults()
	want.WiredDHCP = true
	if err := saveConfig(path, want); err != nil {
		t.Fatal(err)
	}
	if err := saveConfig(path, defaults()); err == nil {
		t.Fatal("overwrote existing config")
	}
	got, err := loadConfig(path)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("config = %+v, err = %v", got, err)
	}
}

func TestLoadLegacyStorage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.json")
	if err := os.WriteFile(path, []byte(`{"release":"13.1-systemd","esp_mib":768,"swap_mib":1024,"sources_mib":32768}`), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := loadConfig(path)
	want := []PartitionSpec{{Type: "efi", SizeMiB: 768, Mount: "/boot/efi"}, {Type: "ext4", Mount: "/"}, {Type: "ext4", SizeMiB: 32768, Mount: "/sources"}, {Type: "swap", SizeMiB: 1024}}
	if err != nil || !slices.Equal(got.Partitions, want) {
		t.Fatalf("partitions = %+v, err = %v", got.Partitions, err)
	}
}

func TestConfigRejectsUnknownFields(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(path, []byte(`{"release":"13.1-systemd","password":"no"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadConfig(path); err == nil {
		t.Fatal("accepted an unknown field")
	}
}
