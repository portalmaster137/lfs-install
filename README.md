# LFS Installer

A Go terminal installer in development for **Linux From Scratch 13.1-systemd**. The target is base LFS only (no BLFS), built from an x86-64 Linux live environment, with Arch ISO as the primary host.

## Current milestone: configuration and planning

- Interactive menu for storage, parallel builds, test policy, system settings, boot and source cache.
- Read-only disk discovery, existing partition inventory, and a proposed GPT layout with FAT32 EFI, ext4 root and optional swap.
- Preliminary host checks, JSON config save/load and text or JSON plan output. Configs contain no credentials. Saving a config creates a new file and never overwrites an existing one.
- No partitioning, formatting, mounting, downloads, host package changes, builds or bootloader installation. The disk filters are conservative preview checks, **not** proof that a disk is safe to erase. The LFS book's full host checks are not yet implemented.

## First check (on the test machine)

Use a Linux test VM with UEFI (Secure Boot disabled) and a blank virtual disk of at least 40 GiB. The VM should expose a persistent `/dev/disk/by-id` link for that disk; give the virtual disk a serial if needed. Use Go 1.22 or later and network access for Go dependencies.

```sh
go mod tidy
go test ./...
go build -o lfs-install .
./lfs-install doctor
./lfs-install
./lfs-install plan --config lfs-config.json --json
```

In the menu, select a target under **Storage**, change build jobs or swap size, open **Review plan**, and use **Save config** before the last command. On a stock live ISO, `doctor` may report missing host tools; it won't install them. `plan` emits a preview and exits 1 when it detects blockers. `go mod tidy` will create the dependency checksum file on the first verified build.

## Next milestones

1. Pin LFS sources and checksums, port the book's host checks, and implement source verification and cache checks.
2. Implement and test the build recipe runner on a manually prepared disposable target: unprivileged toolchain, chroot, final packages, logs and progress.
3. Add fail-closed disk and live-media ancestry checks, an explicit erase confirmation, and a partitioning executor tested only against disposable VM disks. Add supported resume checkpoints and a boot test with the ISO detached.
