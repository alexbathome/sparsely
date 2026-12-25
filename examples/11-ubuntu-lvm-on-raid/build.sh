#!/usr/bin/env bash
# build.sh [IMAGE] writes a bootable Ubuntu disk with its root on LVM on a
# RAID 1 mirror. No root needed.
here=$(cd "$(dirname "$0")" && pwd)
source "$here/../ubuntu.sh"

fetch_ubuntu
build_layout "$here/spec.yaml" "${1:-ubuntu-raid.img}"

step "making the root filesystem from $(basename "$rootfs")"
make_ext4 vg0/root cloudimg-rootfs "$rootfs"
root=$work/cloudimg-rootfs.ext4
seed_cloud_init "$root"

step "adding the data volume to fstab"
debugfs -R "cat /etc/fstab" "$root" 2>/dev/null >"$work/fstab"
printf 'LABEL=data\t/srv\text4\tdefaults\t0 2\n' >>"$work/fstab"
debugfs -w "$root" >/dev/null 2>&1 <<-DEBUGFS
	rm /etc/fstab
	write $work/fstab /etc/fstab
	set_inode_field /etc/fstab uid 0
	set_inode_field /etc/fstab gid 0
DEBUGFS
debugfs -R "cat /etc/fstab" "$root" 2>/dev/null | cmp -s - "$work/fstab" ||
	{ echo "could not update fstab" >&2; exit 1; }
make_ext4 vg0/data data

step "making the EFI system partition"
# rd.auto has the initrd assemble the mirror and activate the volume group.
make_esp p1 "root=/dev/mapper/vg0-root rd.auto=1"

step "writing the filesystems into $image"
sparsely write "$image" p1 "$work/esp.vfat"
sparsely write "$image" vg0/root "$root"
sparsely write "$image" vg0/data "$work/data.ext4"
step "done: $here/../boot.sh $image"
