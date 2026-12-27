package main

import (
	"context"
	_ "embed"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

//go:embed recipes/13.1-systemd/host-check.sh
var hostCheckScript string

//go:embed recipes/13.1-systemd/binutils-pass1.sh
var binutilsPass1 string

const binutilsArchive = "binutils-2.47.tar.xz"
const builderID = 65534 // the unprivileged nobody UID/GID, no host account changes

func checkBuildHost(ctx context.Context, log io.Writer) error {
	fmt.Fprintln(log, "Checking LFS host requirements before disk writes")
	bash, err := installTool("bash")
	if err != nil {
		return err
	}
	scratch, err := os.MkdirTemp("/tmp", "lfs-host-check-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(scratch)
	cmd := exec.CommandContext(ctx, bash, "--noprofile", "--norc", "-s")
	cmd.Env = []string{"PATH=" + installPATH, "LC_ALL=C", "TMPDIR=" + scratch}
	cmd.Dir = scratch
	cmd.Stdin, cmd.Stdout, cmd.Stderr = strings.NewReader(hostCheckScript), log, log
	if err := runBuildProcess(cmd); err != nil {
		return fmt.Errorf("LFS host check failed (disk unchanged): %w", err)
	}
	return nil
}

func buildBinutils(ctx context.Context, root, workspace string, jobs int, log io.Writer) error {
	if jobs < 1 {
		return fmt.Errorf("invalid job count")
	}
	archive := filepath.Join(workspace, binutilsArchive)
	entries, err := parseSources(lfsURLs, lfsChecksums)
	if err != nil {
		return err
	}
	checksum := ""
	for _, entry := range entries {
		if entry.Name == binutilsArchive {
			checksum = entry.MD5
			break
		}
	}
	if checksum == "" {
		return fmt.Errorf("missing Binutils archive in release manifest")
	}
	f, err := openArchive(archive)
	if err != nil {
		return err
	}
	err = verifyArchive(io.Discard, f, checksum)
	f.Close()
	if err != nil {
		return err
	}

	for _, path := range []string{"/etc", "/var", "/usr/bin", "/usr/lib", "/usr/sbin", "/lib64", "/tools"} {
		if _, err := makeTargetDir(root, path); err != nil {
			return err
		}
	}
	for link, dst := range map[string]string{"bin": "usr/bin", "sbin": "usr/sbin", "lib": "usr/lib"} {
		if err := os.Symlink(dst, filepath.Join(root, link)); err != nil {
			return err
		}
	}
	tools := filepath.Join(root, "tools")
	work, err := os.MkdirTemp(workspace, ".lfs-build-binutils-")
	if err != nil {
		return err
	}
	home := filepath.Join(work, "home")
	if err := os.Mkdir(home, 0700); err != nil {
		return err
	}
	for _, dir := range []string{tools, work, home} {
		if err := os.Chown(dir, builderID, builderID); err != nil {
			return err
		}
	}
	setpriv, err := installTool("setpriv")
	if err != nil {
		return err
	}
	bash, err := installTool("bash")
	if err != nil {
		return err
	}
	uid := strconv.Itoa(builderID)
	cmd := exec.CommandContext(ctx, setpriv, "--reuid="+uid, "--regid="+uid, "--clear-groups", "--no-new-privs", "--bounding-set=-all", "--inh-caps=-all", "--ambient-caps=-all",
		bash, "--noprofile", "--norc", "-s", "--", archive, work, strconv.Itoa(jobs))
	cmd.Env = []string{"PATH=" + filepath.Join(tools, "bin") + ":/usr/bin:/bin", "HOME=" + home, "LC_ALL=POSIX", "LFS=" + root, "LFS_TGT=x86_64-lfs-linux-gnu", "CONFIG_SITE=" + filepath.Join(root, "usr/share/config.site")}
	cmd.Dir = work
	cmd.Stdin, cmd.Stdout, cmd.Stderr = strings.NewReader(binutilsPass1), log, log
	if err := runBuildProcess(cmd); err != nil {
		return fmt.Errorf("Binutils pass 1: %w", err)
	}
	return nil
}

func runBuildProcess(cmd *exec.Cmd) error {
	// Cancel descendants such as make and compiler processes too. This also
	// releases any target mounts held open by children after an interruption.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if err == syscall.ESRCH {
			return os.ErrProcessDone
		}
		return err
	}
	cmd.WaitDelay = 3 * time.Second
	return cmd.Run()
}
