# Bootable Ubuntu

Writes a disk that boots Ubuntu 26.04 by UEFI, starting from Ubuntu's root filesystem tarball.

```yaml
size: 5G
table: gpt
partitions:
  - {size: 512M, type: efi, fs: vfat, label: ESP}
  # The label is what the Ubuntu cloud rootfs mounts in its fstab.
  - {type: linux, fs: ext4, label: cloudimg-rootfs}
```

## Run it

```sh
./build.sh ubuntu.img      # under a minute once downloaded, no root
../boot.sh ubuntu.img
```

The first boot takes about two minutes without KVM. Log in as `ubuntu` with the password `ubuntu`, or choose another with `PASSWORD=... ./build.sh`. Leave QEMU with `Ctrl-a x`.

**This is a demonstration, not a secure install:** the password is well known, Secure Boot is off, and the image is not updated.

## What build.sh does

1. Downloads the root tarball, kernel and initrd from [cloud-images.ubuntu.com](https://cloud-images.ubuntu.com/releases/26.04/release/), and `systemd-boot` from the Ubuntu archive.
2. `sparsely build --skip-filesystems` writes the partition table into a sparse file.
3. `mke2fs -d root.tar.xz` makes the root filesystem straight from the tarball, keeping owners, modes and capabilities without root.
4. `debugfs` adds a cloud-init seed that sets the password.
5. `mkfs.vfat` and `mtools` make the EFI system partition with the boot loader, kernel and initrd.
6. `sparsely write` copies both filesystems into `p1` and `p2`.

The result is a raw disk image. Writing it to a real disk with `dd` should work on a UEFI machine of the same architecture, but only QEMU has been tried.

## Limits

Ubuntu's cloud rootfs has no kernel modules; the drivers this needs are built into the kernel or in the initrd. To load others, install `linux-modules` for the running kernel inside the machine. Upgrading the kernel there does not update the copy on the EFI partition.

## Needs

Linux on arm64 or amd64 with Go, `curl`, `dpkg-deb`, `mke2fs` and `debugfs` (e2fsprogs 1.47.1 or later, built with libarchive), `mkfs.vfat` and `mtools`. Booting also needs QEMU and UEFI firmware:

```sh
sudo apt install curl e2fsprogs dosfstools mtools qemu-system qemu-efi-aarch64 ovmf
```

Only installing those packages needs root. Downloads (about 350 MB) are kept in `~/.cache/sparsely-examples`; set `SPARSELY_EXAMPLE_CACHE` to put them elsewhere.
