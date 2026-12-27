# LFS Installer

A Go terminal installer in development for **Linux From Scratch 13.1-systemd**. The target is base LFS only (no BLFS), built from an x86-64 Linux live environment, with Arch ISO as the primary host.

## Current milestone: apply a custom layout and start the toolchain

- Interactive menu for storage, parallel builds, test policy, system settings, boot and source cache.
- Read-only disk discovery and a custom GPT layout editor. Add, remove, and reorder entries and configure each one's type, size, and LFS-relative mount point. The review shows the GPT order separately from the mount order.
- Preliminary host checks, JSON config save/load and text or JSON plan output. Configs contain no credentials. Saving a config creates a new file and never overwrites an existing one.
- **Sources** lets you choose individual downloads or the release bundle and select an LFS package mirror. `prefetch` and `install` use the same source settings; menu, `doctor`, and `plan` never download anything.
- The explicit `install` command checks the host, applies a reviewed GPT layout to a blank disk, mounts the target, downloads directly into target `/sources`, and builds Binutils pass 1 as an unprivileged user. It does **not** produce a bootable LFS system yet.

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

In the menu, select a target under **Storage**, open **Edit partitions**, then open **Review plan**. Use **Save config** before running the last command. On a stock live ISO, `doctor` may report missing host tools; it won't install them. `plan` emits a preview and exits 1 when it detects blockers. `go mod tidy` will create the dependency checksum file on the first verified build.

## Custom partition layouts

Start with the default EFI partition and ext4 root, or edit every entry under **Storage → Edit partitions**. Enter sizes in MiB or use `remaining` on a single entry. If all entries have fixed sizes, leftover capacity stays unallocated. GPT order is the order shown in the editor; mounts are ordered separately so `/boot` mounts before `/boot/efi`, for example.

Mount points are relative to the installed system: `/home` means `/mnt/lfs/home` if `/mnt/lfs` is the target mount. The single-disk planner requires exactly one ext4 `/` and one FAT32 EFI system partition. Data partitions use ext4; swap and unformatted entries have no mount point. The editor rejects duplicate mount points, layouts that don't fit, and reserved paths such as `/dev`, `/proc`, and boot-critical directories needed on root before other disks mount. It warns about small root and `/sources` partitions without prescribing a fixed layout.

Example `partitions` array in a saved config (`size_mib: 0` means `remaining`):

```json
[
  {"type": "efi", "size_mib": 512, "mount": "/boot/efi"},
  {"type": "ext4", "size_mib": 32768, "mount": "/"},
  {"type": "ext4", "size_mib": 1024, "mount": "/boot"},
  {"type": "ext4", "size_mib": 32768, "mount": "/sources"},
  {"type": "ext4", "size_mib": 0, "mount": "/home"}
]
```

Omit a `/sources` entry to keep the workspace on root. Existing configs using `esp_mib`, `swap_mib`, and `sources_mib` load into the editor and are saved in the new format.

## Apply a layout and start building (VM only for the first check)

Use an Arch live ISO booted in 64-bit UEFI with Secure Boot off, Internet access, and a **disposable blank disk**. Give the target a by-id link and allocate at least 16 GiB to the filesystem containing `/sources`. `install` currently requires a directly attached Arch ISO boot device detectable at `/run/archiso/bootmnt`; unsupported live-media arrangements fail closed. The live environment needs the LFS build prerequisites and the partition/filesystem tools; the installer does not install host packages. Keep `/mnt/lfs` unused before starting.

Save the layout from the menu, exit, and run this from the live VM:

```sh
sudo ./lfs-install install --config lfs-config.json
```

The command shows the disk identity and exact layout again. For a negative check, cancel or enter an incorrect confirmation and verify that the disk is still blank. To apply the plan, type the displayed `ERASE <by-id-name>` phrase. The installer refuses existing partitions or disk signatures, verifies the new partition geometry, and mounts parent filesystems before their children at `/mnt/lfs` in a private mount namespace. Swap is formatted if requested but not activated. The optional host source cache is not used here.

The installer downloads the pinned sources into `/mnt/lfs/sources`, builds Binutils pass 1 from that workspace, and attempts to unmount in reverse order. Inspect `/.lfs-install/install.log` and `/.lfs-install/config.json` on the target root after remounting it. Binutils should be present under `/tools/bin`; no kernel, GRUB, `fstab`, or bootable base system is produced yet. A failed run may leave a partial target. Automatic resume is not implemented, and `install` will refuse to reformat a nonblank target.

## Source method and mirrors

As described in [LFS §3.1](https://www.linuxfromscratch.org/lfs/view/stable-systemd/chapter03/introduction.html), you can download the release bundle or fetch the files separately. In **Sources → Download method**, select:

- **Individual:** Use the book's upstream URLs (default), or choose an LFS mirror to get the pinned files from its `13.1/` directory. With upstream selected, an optional **GNU mirror override** replaces only the GNU URLs in the book's list. For example, use `https://ftp.gnu.org/gnu/` as the GNU base.
- **Bundle:** Download `lfs-packages-13.1.tar` from an LFS files mirror. OSUOSL is the default for bundle mode; dogado, GNULUG, and a custom HTTPS mirror are also available. For a custom mirror, enter the **directory containing the tar file** (normally the mirror's `lfs-packages/` directory), not the tar URL itself.

The installer verifies the bundle using its pinned published MD5 and verifies each required archive and patch against the book's pinned systemd manifest. It extracts only listed systemd source files; the shared release tar may also contain SysV-only files. Bundle mode retains the verified ~628 MiB tar alongside the individual archives, so allow space for both. A selected mirror is not silently replaced if it fails. Existing configs without a `sources` section still use the upstream individual downloads.

Example saved-config section:

```json
"sources": {"mode": "bundle", "mirror": "osuosl"}
```

## Alternative: prepare sources without partitioning

In the test VM, set **Sources → Prefetch cache directory** to an existing directory on trusted storage outside the target disk. Use a filesystem with hard-link support, such as ext4. Save the config, then run:

```sh
./lfs-install prefetch --config lfs-config.json
```

This fetches the pinned LFS 13.1-systemd sources over HTTPS into `lfs-13.1-systemd/` inside the cache using the saved method and mirror. The embedded lists come from the book's versioned [`wget-list-systemd`](https://www.linuxfromscratch.org/lfs/view/13.1-systemd/wget-list-systemd) and [`md5sums`](https://www.linuxfromscratch.org/lfs/view/13.1-systemd/md5sums). MD5 is used for the book's file-integrity check, not as authentication. A repeat fetch verifies cached files and skips good ones; invalid files are reported and never silently replaced.

Once you've **manually mounted** a disposable ext4 target root at `/mnt/lfs`, create `/mnt/lfs/sources`. If configured as separate, mount the dedicated ext4 partition there first. Then copy the verified archives into the target workspace:

```sh
./lfs-install stage-sources --config lfs-config.json --target /mnt/lfs
```

Staging rechecks archive contents and refuses a missing or mismatched separate mount. Unlike `install`, it doesn't unpack or build packages.

## Next milestones

1. Verify partitioning, nested mounts, direct downloads, and Binutils pass 1 end-to-end in a disposable VM.
2. Add the remaining toolchain and base-system recipes, plus a resume workflow that revalidates device and filesystem identities without repartitioning.
3. Write UUID-based `fstab`, install the kernel and GRUB, and test boot with the ISO detached.
