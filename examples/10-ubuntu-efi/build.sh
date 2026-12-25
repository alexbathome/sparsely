#!/usr/bin/env bash
# build.sh [IMAGE] writes a bootable Ubuntu disk. No root needed.
here=$(cd "$(dirname "$0")" && pwd)
source "$here/../ubuntu.sh"

fetch_ubuntu
build_layout "$here/spec.yaml" "${1:-ubuntu.img}"

step "making the root filesystem from $(basename "$rootfs")"
make_ext4 p2 cloudimg-rootfs "$rootfs"
seed_cloud_init "$work/cloudimg-rootfs.ext4"

step "making the EFI system partition"
make_esp p1 "root=LABEL=cloudimg-rootfs"

step "writing the filesystems into $image"
sparsely write "$image" p1 "$work/esp.vfat"
sparsely write "$image" p2 "$work/cloudimg-rootfs.ext4"
step "done: $here/../boot.sh $image"
