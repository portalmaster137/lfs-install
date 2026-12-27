package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPinnedManifest(t *testing.T) {
	entries, err := parseSources(lfsURLs, lfsChecksums)
	if err != nil || len(entries) != 94 {
		t.Fatalf("manifest entries = %d, err = %v", len(entries), err)
	}
	if _, err := parseSources(strings.Replace(lfsURLs, "https://", "http://", 1), lfsChecksums); err == nil {
		t.Fatal("accepted a non-HTTPS URL")
	}
}

func TestPublishArchive(t *testing.T) {
	const checksum = "900150983cd24fb0d6963f7d28e17f72" // MD5 of abc
	dst := filepath.Join(t.TempDir(), "archive.tar.xz")
	if err := publishArchive(dst, strings.NewReader("bad"), checksum); err == nil {
		t.Fatal("published a corrupt archive")
	}
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Fatalf("corrupt archive left a cache entry: %v", err)
	}
	if err := publishArchive(dst, strings.NewReader("abc"), checksum); err != nil {
		t.Fatal(err)
	}
	if err := publishArchive(dst, strings.NewReader("abc"), checksum); err == nil {
		t.Fatal("overwrote an existing archive")
	}
}

func TestWorkspaceMountValidation(t *testing.T) {
	const base = "1 0 8:1 / / rw - ext4 /dev/a rw\n2 1 8:2 / /mnt/lfs rw - ext4 /dev/b rw\n"
	const sources = "3 2 8:3 / /mnt/lfs/sources rw - ext4 /dev/c rw\n"
	for _, tc := range []struct {
		records        string
		separate, pass bool
	}{
		{base + sources, true, true}, {base, true, false}, {base, false, true}, {base + sources, false, false},
		{base + strings.Replace(sources, "8:3", "8:2", 1), true, false},
	} {
		err := validateWorkspaceMounts(strings.NewReader(tc.records), "/mnt/lfs", "/mnt/lfs/sources", tc.separate)
		if (err == nil) != tc.pass {
			t.Errorf("separate=%t records=%q: err=%v, want success=%t", tc.separate, tc.records, err, tc.pass)
		}
	}
}

func TestVerifyArchive(t *testing.T) {
	if err := verifyArchive(io.Discard, strings.NewReader("abc"), "900150983cd24fb0d6963f7d28e17f72"); err != nil {
		t.Fatal(err)
	}
}
