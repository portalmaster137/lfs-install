package main

import (
	"fmt"
	"net/url"
	"strings"
)

const packageVersion = "13.1" // The mirror tarball is shared by both book editions.
const sourceBundleName = "lfs-packages-" + packageVersion + ".tar"
const sourceBundleBytes int64 = 658933760

// Published on the LFS files mirrors (lfs-packages/MD5SUMS). The pinned
// systemd manifest independently checks every required member after unpacking.
const sourceBundleMD5 = "3ee188a96b0cb38095c7a2c819a71c0d"

type SourceOptions struct {
	Mode      string `json:"mode,omitempty"`       // individual (default) or bundle
	Mirror    string `json:"mirror,omitempty"`     // preset, upstream, or HTTPS lfs-packages directory
	GNUMirror string `json:"gnu_mirror,omitempty"` // optional GNU root for upstream mode
}

type packageMirror struct{ ID, Label, Base string }

var packageMirrors = []packageMirror{
	{"osuosl", "OSUOSL", "https://ftp.osuosl.org/pub/lfs/lfs-packages/"},
	{"dogado", "dogado", "https://mirror.dogado.de/LFS/lfs-packages/"},
	{"gnlug", "GNULUG", "https://lfs.gnlug.org/pub/lfs/lfs-packages/"},
}

func (o SourceOptions) mode() string {
	if o.Mode == "" {
		return "individual"
	}
	return o.Mode
}

func (o SourceOptions) mirror() string {
	if o.Mirror != "" {
		return o.Mirror
	}
	if o.mode() == "bundle" {
		return "osuosl"
	}
	return "upstream"
}

func (o SourceOptions) mirrorLabel() string {
	if o.mirror() == "upstream" {
		return "Book upstream URLs"
	}
	for _, m := range packageMirrors {
		if m.ID == o.mirror() {
			return m.Label
		}
	}
	return o.mirror()
}

func httpsBase(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.ContainsAny(raw, "?#") {
		return nil, fmt.Errorf("enter an HTTPS directory URL without credentials, query, or fragment")
	}
	return u, nil
}

type sourceRoute struct {
	bundle    bool
	base, gnu *url.URL
}

func (o SourceOptions) route() (sourceRoute, error) {
	var r sourceRoute
	switch o.mode() {
	case "individual":
	case "bundle":
		r.bundle = true
	default:
		return r, fmt.Errorf("download mode must be individual or bundle")
	}
	mirror := o.mirror()
	if mirror == "upstream" {
		if r.bundle {
			return r, fmt.Errorf("select an LFS files mirror for the bundle")
		}
	} else {
		for _, m := range packageMirrors {
			if m.ID == mirror {
				mirror = m.Base
				break
			}
		}
		var err error
		r.base, err = httpsBase(mirror)
		if err != nil {
			return r, fmt.Errorf("package mirror: %w", err)
		}
	}
	if o.GNUMirror != "" {
		gnu, err := httpsBase(o.GNUMirror)
		if err != nil {
			return r, fmt.Errorf("GNU mirror: %w", err)
		}
		if r.base == nil {
			r.gnu = gnu
		}
	}
	return r, nil
}

func (r sourceRoute) individual(entry source) source {
	if r.base != nil {
		entry.URL = r.base.JoinPath(packageVersion, entry.Name).String()
	} else if r.gnu != nil {
		// These URLs have already been validated by parseSources. GNU mirror
		// paths can have extra release components (for example GCC).
		u, _ := url.Parse(entry.URL)
		if u != nil && (strings.EqualFold(u.Hostname(), "ftpmirror.gnu.org") || strings.EqualFold(u.Hostname(), "ftp.gnu.org")) {
			p := strings.TrimPrefix(u.Path, "/")
			if strings.EqualFold(u.Hostname(), "ftp.gnu.org") {
				p = strings.TrimPrefix(p, "gnu/")
			}
			entry.URL = r.gnu.JoinPath(p).String()
		}
	}
	return entry
}
