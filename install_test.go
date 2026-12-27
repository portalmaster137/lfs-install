package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGPTScript(t *testing.T) {
	layout, _, err := allocatePartitions(defaultPartitions(), 40*gib)
	if err != nil {
		t.Fatal(err)
	}
	for _, sector := range []int64{512, 4096} {
		script, err := gptScript(layout, 40*gib, sector)
		if err != nil {
			t.Fatal(err)
		}
		start := "start=2048, size=1048576"
		if sector == 4096 {
			start = "start=256, size=131072"
		}
		if !strings.Contains(script, start+", type="+gptTypes["efi"]) || !strings.HasPrefix(script, "label: gpt\nunit: sectors\n") {
			t.Errorf("unexpected GPT for %d-byte sectors:\n%s", sector, script)
		}
	}
	if _, err := gptScript(layout, 39*gib, 512); err == nil {
		t.Fatal("accepted partitions that exceed disk size")
	}
	if _, err := gptScript(layout, 40*gib, 2048); err == nil {
		t.Fatal("accepted unsupported sector size")
	}
}

func TestMakeTargetDirRefusesSymlinks(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "boot")); err != nil {
		t.Fatal(err)
	}
	if _, err := makeTargetDir(root, "/boot/efi"); err == nil {
		t.Fatal("followed a mount-path symlink outside the target")
	}
	if _, err := os.Stat(filepath.Join(outside, "efi")); !os.IsNotExist(err) {
		t.Fatalf("destination outside the target was touched: %v", err)
	}
}

func TestWorkspaceFitsUsesSeparateSources(t *testing.T) {
	p := Plan{Layout: []Partition{{Mount: "/", MiB: 32 * 1024}, {Mount: workspaceMount, MiB: 1024}}}
	if workspaceFits(p) {
		t.Fatal("counted root free space for a separate /sources partition")
	}
	p.Layout = p.Layout[:1]
	if !workspaceFits(p) {
		t.Fatal("did not use root partition when /sources is on root")
	}
}
