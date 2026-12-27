package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPlanLayout(t *testing.T) {
	c := defaults()
	c.Disk = "/dev/disk/by-id/test"
	c.SwapMiB = 1024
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

func TestSeparateSourcesPartition(t *testing.T) {
	c := defaults()
	c.Disk = "/dev/disk/by-id/test"
	c.SourcesMiB = 32 * 1024
	c.SwapMiB = 1024
	h := Host{Firmware: "64-bit UEFI", SecureBoot: "off", Disks: []Disk{{ID: c.Disk, Bytes: 80 * gib}}}
	p := makePlan(c, h)
	if len(p.Layout) != 4 {
		t.Fatalf("layout = %+v; problems = %v", p.Layout, p.Problems)
	}
	if p.Layout[2].Mount != "/sources" || p.Layout[2].FS != "ext4" || p.Layout[3].Number != 4 {
		t.Fatalf("unexpected layout: %+v", p.Layout)
	}
	if p.Layout[1].MiB != 80*1024-512-32*1024-1024-2 {
		t.Errorf("root did not reserve sources space: %+v", p.Layout[1])
	}
	h.Disks[0].Bytes = 64 * gib
	p = makePlan(c, h)
	if len(p.Layout) != 0 || len(p.Problems) == 0 {
		t.Fatal("accepted a layout without enough space for root")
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
	if err != nil || got != want {
		t.Fatalf("config = %+v, err = %v", got, err)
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
