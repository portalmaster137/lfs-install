package main

import (
	"archive/tar"
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSourceMirrorRoutes(t *testing.T) {
	entry := source{Name: "gcc.tar.xz", URL: "https://ftpmirror.gnu.org/gcc/gcc-16.2.0/gcc.tar.xz"}
	cases := []struct {
		name    string
		options SourceOptions
		want    string
	}{
		{"upstream default", SourceOptions{}, entry.URL},
		{"release mirror", SourceOptions{Mirror: "dogado"}, "https://mirror.dogado.de/LFS/lfs-packages/13.1/gcc.tar.xz"},
		{"custom mirror", SourceOptions{Mirror: "https://example.org/packages"}, "https://example.org/packages/13.1/gcc.tar.xz"},
		{"gnu override", SourceOptions{GNUMirror: "https://example.org/gnu/"}, "https://example.org/gnu/gcc/gcc-16.2.0/gcc.tar.xz"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			route, err := tc.options.route()
			if err != nil {
				t.Fatal(err)
			}
			if got := route.individual(entry).URL; got != tc.want {
				t.Errorf("URL = %q; want %q", got, tc.want)
			}
		})
	}
	route, err := (SourceOptions{Mode: "bundle"}).route()
	if err != nil || route.base == nil || !route.bundle || route.base.JoinPath(sourceBundleName).String() != "https://ftp.osuosl.org/pub/lfs/lfs-packages/lfs-packages-13.1.tar" {
		t.Fatalf("bundle route = %+v; err = %v", route, err)
	}
	for _, o := range []SourceOptions{{Mode: "bundle", Mirror: "upstream"}, {Mirror: "http://mirror.invalid"}, {GNUMirror: "https://user:password@mirror.invalid/"}, {Mirror: "https://mirror.invalid/#files"}} {
		if _, err := o.route(); err == nil {
			t.Errorf("invalid route accepted: %+v", o)
		}
	}
}

type bundleMember struct {
	name, body string
	kind       byte
}

func testBundle(t *testing.T, members ...bundleMember) io.Reader {
	t.Helper()
	var out bytes.Buffer
	w := tar.NewWriter(&out)
	for _, member := range members {
		h := &tar.Header{Name: member.name, Mode: 0644, Typeflag: member.kind, Size: int64(len(member.body))}
		if member.kind == tar.TypeSymlink {
			h.Linkname = "/tmp/non-package"
		}
		if err := w.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, member.body); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return &out
}

func TestUnpackSourceBundle(t *testing.T) {
	good := bundleMember{"13.1/test.tar.xz", "abc", tar.TypeReg}
	wanted := []source{{Name: "test.tar.xz", MD5: "900150983cd24fb0d6963f7d28e17f72"}}
	dir := t.TempDir()
	for i := 0; i < 2; i++ { // A second pass verifies without replacing the file.
		bundle := testBundle(t, bundleMember{"13.1/", "", tar.TypeDir}, good, bundleMember{"13.1/sysv-only.patch", "skip", tar.TypeReg})
		if err := unpackSourceBundle(context.Background(), bundle, dir, wanted, io.Discard); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := os.ReadFile(filepath.Join(dir, good.name[len("13.1/"):])); err != nil || string(got) != "abc" {
		t.Fatalf("unpacked source = %q, err = %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "sysv-only.patch")); !os.IsNotExist(err) {
		t.Fatal("unlisted package was extracted")
	}
	for _, tc := range []struct {
		members []bundleMember
		want    string
	}{
		{nil, "missing required member"},
		{[]bundleMember{good, good}, "duplicate"},
		{[]bundleMember{{"13.1/../outside", "abc", tar.TypeReg}}, "unexpected"},
		{[]bundleMember{{good.name, "", tar.TypeSymlink}}, "unexpected"},
		{[]bundleMember{{good.name, "bad", tar.TypeReg}}, "checksum mismatch"},
	} {
		err := unpackSourceBundle(context.Background(), testBundle(t, tc.members...), t.TempDir(), wanted, io.Discard)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("got %v, want %q", err, tc.want)
		}
	}
}
