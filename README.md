# LFS Installer

A Go terminal installer in development for **Linux From Scratch 13.1-systemd**. The target is base LFS only (no BLFS), built from an x86-64 Linux live environment, with Arch ISO as the primary host.

## Current milestone: configuration, planning and source preparation

- Interactive menu for storage, parallel builds, test policy, system settings, boot and source cache.
- Read-only disk discovery and GPT planning: FAT32 EFI, ext4 root, optional dedicated ext4 `/sources`, and optional swap. In **Storage → Sources partition (MiB)**, enter `32768` for a 32 GiB starting point or `0` to keep `/sources` on root. The planner reserves that space before checking the root partition's 32 GiB minimum.
- Preliminary host checks, JSON config save/load and text or JSON plan output. Configs contain no credentials. Saving a config creates a new file and never overwrites an existing one.
- Explicit `prefetch` and `stage-sources` commands verify and prepare the pinned base LFS archives and patches. Menu, `doctor`, and `plan` never download anything.
- No partitioning, formatting, mounting, host package changes, builds or bootloader installation. The disk filters are conservative preview checks, **not** proof that a disk is safe to erase. The LFS book's full host checks are not yet implemented.

## First check (on the test machine)

Use a Linux test VM with UEFI (Secure Boot disabled) and a blank virtual disk of at least 40 GiB. Use at least an 80 GiB target to preview a 32 GiB `/sources` partition. The VM should expose a persistent `/dev/disk/by-id` link for that disk; give the virtual disk a serial if needed. Use Go 1.22 or later and network access for Go dependencies.

```sh
go mod tidy
go test ./...
go build -o lfs-install .
./lfs-install doctor
./lfs-install
./lfs-install plan --config lfs-config.json --json
```

In the menu, select a target under **Storage**, change build jobs or swap size, open **Review plan**, and use **Save config** before the last command. On a stock live ISO, `doctor` may report missing host tools; it won't install them. `plan` emits a preview and exits 1 when it detects blockers. `go mod tidy` will create the dependency checksum file on the first verified build.

## Source preparation (explicit, write-capable commands)

In the test VM, set **Source cache** to an existing directory on trusted storage outside the target disk. Use a filesystem with hard-link support, such as ext4. Save the config, then run:

```sh
./lfs-install prefetch --config lfs-config.json
```

This fetches the pinned LFS 13.1-systemd source list over HTTPS into `lfs-13.1-systemd/` inside the cache. The embedded lists come from the book's versioned [`wget-list-systemd`](https://www.linuxfromscratch.org/lfs/view/13.1-systemd/wget-list-systemd) and [`md5sums`](https://www.linuxfromscratch.org/lfs/view/13.1-systemd/md5sums). MD5 is used for the book's file-integrity check, not as authentication. A repeat fetch verifies cached files and skips good ones; invalid files are reported and never silently replaced.

Once you've **manually mounted** a disposable ext4 target root at `/mnt/lfs`, create `/mnt/lfs/sources`. If configured as separate, mount the dedicated ext4 partition there first. Then copy the verified archives into the target workspace:

```sh
./lfs-install stage-sources --config lfs-config.json --target /mnt/lfs
```

Staging rechecks archive contents and refuses a missing or mismatched separate mount. It doesn't unpack or build packages. The future build runner will unpack and build from `$LFS/sources`, visible as `/sources` in chroot. Automated installation will persist a dedicated mount by UUID in `fstab`, set the book's workspace permissions after mounting, and revalidate the mount before resuming a build.

## Next milestones

1. Port the book's full host checks and validate cache free space and backing-device ancestry.
2. Implement and test the build recipe runner on a manually prepared disposable target: unprivileged toolchain, chroot, final packages, logs and progress.
3. Add fail-closed disk and live-media ancestry checks, an explicit erase confirmation, and a partitioning executor tested only against disposable VM disks. Add supported resume checkpoints and a boot test with the ISO detached.
