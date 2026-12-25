# Ubuntu on LVM on RAID 1

As [10-ubuntu-efi](../10-ubuntu-efi/), with the root filesystem on a logical volume, in a volume group on a mirrored md array. All of it is written offline: no loop devices, `mdadm` or LVM on the build machine.

```yaml
size: 10G
table: gpt
partitions:
  - {size: 512M, type: efi, fs: vfat, label: ESP}
  - {size: 4608M, type: raid}
  - {size: 4608M, type: raid}
md:
  - {name: system, level: 1, devices: [2, 3]}
lvm:
  - name: vg0
    md_pvs: [system]
    lvs:
      - {name: root, size: 4G, fs: ext4, label: cloudimg-rootfs}
      - {name: data, fs: ext4, label: data}
```

Both mirrors are on one virtual disk, so this shows the layout rather than protecting against a disk failure.

## Run it

```sh
./build.sh ubuntu-raid.img
../boot.sh ubuntu-raid.img
```

The first boot takes about two minutes without KVM. Log in as `ubuntu` with the password `ubuntu`, or choose another with `PASSWORD=... ./build.sh`. Leave QEMU with `Ctrl-a x`.

**This is a demonstration, not a secure install:** the password is well known, Secure Boot is off, and the image is not updated.

Inside, `cat /proc/mdstat`, `sudo lvs` and `findmnt / /srv` show the stack.

## What differs from 10

- `sparsely write` fills `vg0/root` and `vg0/data`, keeping both mirrors in step.
- The data filesystem is added to `/etc/fstab` with `debugfs`.
- The kernel command line has `rd.auto=1`, so the initrd assembles the array and activates the volume group.

The same [limits](../10-ubuntu-efi/README.md#limits) apply.

## Needs

Linux on arm64 or amd64 with Go, `curl`, `dpkg-deb`, `mke2fs` and `debugfs` (e2fsprogs 1.47.1 or later, built with libarchive), `mkfs.vfat` and `mtools`. Booting also needs QEMU and UEFI firmware:

```sh
sudo apt install curl e2fsprogs dosfstools mtools qemu-system qemu-efi-aarch64 ovmf
```

Only installing those packages needs root. Downloads (about 350 MB) are kept in `~/.cache/sparsely-examples`; set `SPARSELY_EXAMPLE_CACHE` to put them elsewhere.
