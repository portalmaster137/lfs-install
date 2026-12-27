package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestTemporaryRecipeInputsArePinned(t *testing.T) {
	checksums, err := sourceChecksums()
	if err != nil {
		t.Fatal(err)
	}
	for _, recipe := range temporaryRecipes {
		for _, name := range append([]string{recipe.archive}, recipe.inputs...) {
			if checksums[name] == "" {
				t.Errorf("%s uses an unpinned source: %s", recipe.id, name)
			}
		}
		script, err := recipeFiles.ReadFile("recipes/" + release + "/" + recipe.id + ".sh")
		if err != nil {
			t.Fatal(err)
		}
		for _, phase := range []string{"configure", "build", "install", "check"} {
			if !strings.Contains(string(script), "lfs_phase "+phase+"\n") {
				t.Errorf("%s does not report phase %s", recipe.id, phase)
			}
		}
	}
}

func TestBuildCheckpointOrder(t *testing.T) {
	valid := buildCheckpoint{Release: release, Completed: []string{"binutils-pass1"}, InProgress: "gcc-pass1"}
	if err := valid.validate(temporaryRecipes); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []buildCheckpoint{
		{Release: "other"},
		{Release: release, Completed: []string{"gcc-pass1"}},
		{Release: release, Completed: valid.Completed, InProgress: "glibc"},
	} {
		if invalid.validate(temporaryRecipes) == nil {
			t.Errorf("accepted invalid checkpoint %+v", invalid)
		}
	}
}

func TestProgressSeparatesLogsFromPhaseEvents(t *testing.T) {
	var screen, log bytes.Buffer
	p := newBuildProgress(&screen, temporaryRecipes)
	p.begin(5) // first package of chapter 6
	out := &buildOutput{log: &log, progress: p}
	chunks := []string{"compiler chatter\n[lfs-ph", "ase] unpack\n[lfs-phase] unknown\n[lfs-phase] build\n[lfs-phase] done\n"}
	for _, chunk := range chunks {
		if _, err := out.Write([]byte(chunk)); err != nil {
			t.Fatal(err)
		}
	}
	if log.String() != strings.Join(chunks, "") {
		t.Fatal("build output did not reach the log")
	}
	if !strings.Contains(screen.String(), "[overall 5/8] [chapter 6 0/3] M4: build") || strings.Contains(screen.String(), "compiler chatter") || strings.Contains(screen.String(), "done") {
		t.Fatalf("unexpected progress output: %q", screen.String())
	}
	p.update("done")
	if !strings.Contains(screen.String(), "[overall 6/8] [chapter 6 1/3] M4: done") {
		t.Fatalf("missing completion: %q", screen.String())
	}
}

func TestContinuationMountsRejectWrongOrExtraDevice(t *testing.T) {
	const info = "1 0 8:1 / /mnt/lfs rw - ext4 /dev/a rw\n2 1 8:2 / /mnt/lfs/sources rw - ext4 /dev/b rw\n"
	wanted := map[string]expectedMount{"/mnt/lfs": {dev: "8:1", fs: "ext4"}, "/mnt/lfs/sources": {dev: "8:2", fs: "ext4"}}
	if err := matchContinuationMounts(strings.NewReader(info), "/mnt/lfs", wanted); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		strings.Replace(info, "8:2", "8:3", 1),
		info + "3 1 0:3 / /mnt/lfs/proc rw - proc proc rw\n",
		strings.Split(info, "\n")[0],
	} {
		if matchContinuationMounts(strings.NewReader(bad), "/mnt/lfs", wanted) == nil {
			t.Errorf("accepted mismatching mounts: %q", bad)
		}
	}
}
