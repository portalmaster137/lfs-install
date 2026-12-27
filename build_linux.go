package main

import (
	"context"
	"embed"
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

//go:embed recipes/13.1-systemd/*.sh
var recipeFiles embed.FS

const builderID = 65534 // nobody UID/GID, no host account changes
const buildTriplet = "x86_64-lfs-linux-gnu"

type buildRecipe struct {
	chapter           int
	id, name, archive string
	inputs            []string
}

var temporaryRecipes = []buildRecipe{
	{5, "binutils-pass1", "Binutils pass 1", "binutils-2.47.tar.xz", nil},
	{5, "gcc-pass1", "GCC pass 1", "gcc-16.2.0.tar.xz", []string{"mpfr-4.2.2.tar.xz", "gmp-6.3.0.tar.xz", "mpc-1.4.1.tar.xz"}},
	{5, "linux-headers", "Linux API headers", "linux-7.1.8.tar.xz", nil},
	{5, "glibc", "Glibc", "glibc-2.44.tar.xz", []string{"glibc-fhs-1.patch", "glibc-2.44-upstream_fixes-1.patch"}},
	{5, "libstdcxx", "Libstdc++", "gcc-16.2.0.tar.xz", nil},
	{6, "m4", "M4", "m4-1.4.21.tar.xz", nil},
	{6, "ncurses", "Ncurses", "ncurses-6.6.tar.gz", nil},
	{6, "bash", "Bash", "bash-5.3.tar.gz", nil},
}

const recipePrelude = `set -euo pipefail
set +h
umask 022
archive=$1
sources=$2
work=$3
jobs=$4
lfs_phase() { printf '\n[lfs-phase] %s\n' "$1"; }
lfs_phase unpack
mkdir "$work/src"
tar --extract --file "$archive" --directory "$work/src" --strip-components=1 --no-same-owner --no-same-permissions
cd "$work/src"
`

func checkBuildHost(ctx context.Context, log io.Writer) error {
	fmt.Fprintln(log, "Checking LFS host requirements")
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
		return fmt.Errorf("LFS host check failed: %w", err)
	}
	return nil
}

func prepareBuildTree(root string) error {
	for _, path := range []string{"/etc", "/var", "/usr", "/usr/bin", "/usr/lib", "/usr/sbin", "/usr/share", "/lib64", "/tools"} {
		dir, err := makeTargetDir(root, path)
		if err != nil {
			return err
		}
		if err := os.Chown(dir, builderID, builderID); err != nil {
			return err
		}
	}
	for link, dst := range map[string]string{"bin": "usr/bin", "sbin": "usr/sbin", "lib": "usr/lib"} {
		p := filepath.Join(root, link)
		if err := os.Symlink(dst, p); err != nil {
			if !os.IsExist(err) {
				return err
			}
			actual, err := os.Readlink(p)
			if err != nil || actual != dst {
				return fmt.Errorf("invalid merged-/usr symlink: %q", p)
			}
		}
	}
	return nil
}

func sourceChecksums() (map[string]string, error) {
	entries, err := parseSources(lfsURLs, lfsChecksums)
	if err != nil {
		return nil, err
	}
	checksums := make(map[string]string, len(entries))
	for _, e := range entries {
		checksums[e.Name] = e.MD5
	}
	return checksums, nil
}

func verifyRecipeFile(workspace, name, checksum string) error {
	if checksum == "" {
		return fmt.Errorf("%s is missing from the pinned manifest", name)
	}
	f, err := openArchive(filepath.Join(workspace, name))
	if err != nil {
		return err
	}
	defer f.Close()
	if err := verifyArchive(io.Discard, f, checksum); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

func builderScratch(workspace, id string) (string, string, error) {
	work, err := os.MkdirTemp(workspace, ".lfs-build-"+id+"-")
	if err != nil {
		return "", "", err
	}
	home := filepath.Join(work, "home")
	if err := os.Mkdir(home, 0700); err != nil {
		os.RemoveAll(work)
		return "", "", err
	}
	for _, dir := range []string{home, work} {
		if err := os.Chown(dir, builderID, builderID); err != nil {
			os.RemoveAll(work)
			return "", "", err
		}
	}
	return work, home, nil
}

func runBuilder(ctx context.Context, root, work, home string, in io.Reader, out io.Writer, args ...string) error {
	setpriv, err := installTool("setpriv")
	if err != nil {
		return err
	}
	uid := strconv.Itoa(builderID)
	flags := []string{"--reuid=" + uid, "--regid=" + uid, "--clear-groups", "--no-new-privs", "--bounding-set=-all", "--inh-caps=-all", "--ambient-caps=-all"}
	cmd := exec.CommandContext(ctx, setpriv, append(flags, args...)...)
	cmd.Env = []string{"PATH=" + filepath.Join(root, "tools/bin") + ":/usr/bin:/bin", "HOME=" + home, "LC_ALL=POSIX", "LFS=" + root, "LFS_TGT=" + buildTriplet, "CONFIG_SITE=" + filepath.Join(root, "usr/share/config.site")}
	cmd.Dir = work
	cmd.Stdin, cmd.Stdout, cmd.Stderr = in, out, out
	return runBuildProcess(cmd)
}

func runTemporaryBuild(ctx context.Context, root, workspace, stateDir string, jobs int, state buildCheckpoint, screen io.Writer) error {
	if jobs < 1 || jobs > 1024 {
		return fmt.Errorf("invalid make job count")
	}
	if err := state.validate(temporaryRecipes); err != nil {
		return err
	}
	if state.InProgress != "" {
		return fmt.Errorf("recipe %q was interrupted and may be partially installed; automatic retry is not supported", state.InProgress)
	}
	if len(state.Completed) == len(temporaryRecipes) {
		fmt.Fprintln(screen, "All currently implemented recipes are already complete.")
		return nil
	}
	checksums, err := sourceChecksums()
	if err != nil {
		return err
	}
	bash, err := installTool("bash")
	if err != nil {
		return err
	}
	if err := prepareBuildTree(root); err != nil {
		return err
	}
	logPath := filepath.Join(stateDir, "build.log")
	log, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return err
	}
	defer log.Close()
	if info, err := log.Stat(); err != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("build log is not a regular file")
	}
	fmt.Fprintln(screen, "Build log on target: /.lfs-install/build.log")
	progress := newBuildProgress(screen, temporaryRecipes)
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() { defer close(stopped); progress.refresh(stop) }()
	defer func() { close(stop); <-stopped }()
	for i := len(state.Completed); i < len(temporaryRecipes); i++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		r := temporaryRecipes[i]
		progress.begin(i)
		fmt.Fprintf(log, "\n--- Chapter %d: %s ---\n", r.chapter, r.name)
		script, err := recipeFiles.ReadFile("recipes/" + release + "/" + r.id + ".sh")
		if err != nil {
			return err
		}
		if err := verifyRecipeFile(workspace, r.archive, checksums[r.archive]); err != nil {
			return err
		}
		for _, name := range r.inputs {
			if err := verifyRecipeFile(workspace, name, checksums[name]); err != nil {
				return err
			}
		}
		work, home, err := builderScratch(workspace, r.id)
		if err != nil {
			return err
		}
		state.InProgress = r.id
		if err := saveBuildCheckpoint(stateDir, state); err != nil {
			os.RemoveAll(work)
			return err
		}
		output := &buildOutput{log: log, progress: progress}
		if err := runBuilder(ctx, root, work, home, strings.NewReader(recipePrelude+string(script)), output,
			bash, "--noprofile", "--norc", "-s", "--", filepath.Join(workspace, r.archive), workspace, work, strconv.Itoa(jobs)); err != nil {
			return fmt.Errorf("%s failed: %w (see /.lfs-install/build.log and /sources/%s on the target)", r.name, err, filepath.Base(work))
		}
		if err := log.Sync(); err != nil {
			return err
		}
		state.Completed = append(state.Completed, r.id)
		state.InProgress = ""
		if err := saveBuildCheckpoint(stateDir, state); err != nil {
			return err
		}
		progress.update("done")
		if err := os.RemoveAll(work); err != nil {
			return fmt.Errorf("clean build directory: %w", err)
		}
	}
	return nil
}

func runBuildProcess(cmd *exec.Cmd) error {
	// Cancel descendants such as make and compiler processes too.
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
