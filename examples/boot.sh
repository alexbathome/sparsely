#!/usr/bin/env bash
# boot.sh IMAGE [QEMU ARGS...] boots a disk image under QEMU with UEFI firmware,
# console on this terminal. Leave with Ctrl-a x. Needs qemu-system and the UEFI
# firmware package (qemu-efi-aarch64 or ovmf). Add -snapshot to keep the image
# unchanged.
set -euo pipefail
image=$1
shift
vars=$(mktemp)
trap 'rm -f "$vars"' EXIT

case $(uname -m) in
aarch64)
	code=/usr/share/AAVMF/AAVMF_CODE.no-secboot.fd
	cp /usr/share/AAVMF/AAVMF_VARS.fd "$vars"
	machine=(qemu-system-aarch64 -machine virt)
	;;
x86_64)
	code=/usr/share/OVMF/OVMF_CODE_4M.fd
	cp /usr/share/OVMF/OVMF_VARS_4M.fd "$vars"
	machine=(qemu-system-x86_64 -machine q35)
	;;
*)
	echo "unsupported architecture $(uname -m)" >&2
	exit 1
	;;
esac
# Without KVM the CPU is emulated: it boots, but takes minutes.
if [ -w /dev/kvm ]; then
	accel=(-accel kvm -cpu host)
else
	accel=(-accel tcg,thread=multi -cpu max)
fi

"${machine[@]}" "${accel[@]}" -smp 4 -m 2048 -nographic \
	-drive "if=pflash,format=raw,readonly=on,file=$code" \
	-drive "if=pflash,format=raw,file=$vars" \
	-drive "if=virtio,format=raw,file=$image" \
	-nic user,model=virtio-net-pci "$@"
