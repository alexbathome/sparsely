# Shared by the Ubuntu examples: source it, do not run it.
#
# Everything here works as a normal user. Filesystems are built in plain files
# (mke2fs, mtools) and copied into the image with `sparsely write`.
#
# Needs: curl, sha256sum, dpkg-deb, mke2fs and debugfs (e2fsprogs 1.47.1 or
# later, for tarball input), mkfs.vfat (dosfstools), mtools and Go.

set -euo pipefail
PATH="$PATH:/usr/sbin:/sbin"

repo=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
release=26.04
case $(uname -m) in
aarch64)
	arch=arm64 efi_name=BOOTAA64.EFI console=ttyAMA0
	mirror=http://ports.ubuntu.com/ubuntu-ports
	boot_deb_sha=1acff7a7240b29f52f8a6b00e7c5578a32bfbcaee15e7c357a2fe359a09cf039
	;;
x86_64)
	arch=amd64 efi_name=BOOTX64.EFI console=ttyS0
	mirror=http://archive.ubuntu.com/ubuntu
	boot_deb_sha=068d9c2f0c450c47869669367738057a604e5b8bab3b194ec7808c6e6e712ca6
	;;
*)
	echo "unsupported architecture $(uname -m)" >&2
	exit 1
	;;
esac
boot_deb=systemd-boot-efi_259.5-0ubuntu3_$arch.deb

cache=${SPARSELY_EXAMPLE_CACHE:-${XDG_CACHE_HOME:-$HOME/.cache}/sparsely-examples}/ubuntu-$release-$arch
name=ubuntu-$release-server-cloudimg-$arch
rootfs=$cache/$name-root.tar.xz
kernel=$cache/$name-vmlinuz-generic
initrd=$cache/$name-initrd-generic

step() { echo "==> $*" >&2; }

# download FILE URL keeps a partly fetched file from looking complete.
download() {
	[ -s "$1" ] && return
	step "downloading $2"
	curl -fSL --progress-bar -o "$1.part" "$2"
	mv "$1.part" "$1"
}

# fetch_ubuntu downloads the rootfs, kernel, initrd and boot loader, and checks
# them: the first three against Ubuntu's SHA256SUMS (which is not itself
# signature-checked here), the boot loader against the hash above.
fetch_ubuntu() {
	mkdir -p "$cache"
	local base=https://cloud-images.ubuntu.com/releases/$release/release
	download "$cache/SHA256SUMS" "$base/SHA256SUMS"
	download "$cache/unpacked.SHA256SUMS" "$base/unpacked/SHA256SUMS"
	download "$rootfs" "$base/$(basename "$rootfs")"
	download "$kernel" "$base/unpacked/$(basename "$kernel")"
	download "$initrd" "$base/unpacked/$(basename "$initrd")"
	download "$cache/$boot_deb" "$mirror/pool/universe/s/systemd/$boot_deb"
	step "checking downloads (delete $cache if this fails: the release may have moved on)"
	(
		cd "$cache"
		for f in "$rootfs" "$kernel" "$initrd"; do
			f=$(basename "$f")
			cat SHA256SUMS unpacked.SHA256SUMS | grep -F " *$f" | sha256sum -c --quiet
		done
		echo "$boot_deb_sha  $boot_deb" | sha256sum -c --quiet
	)
}

sparsely() { (cd "$repo" && go run ./cmd/sparsely "$@"); }

# build_layout SPEC IMAGE makes the partitions, arrays and volumes. It sets
# image and work, a scratch directory beside the image that is removed on exit.
build_layout() {
	image=$(realpath -m "$2")
	work=$(mktemp -d "$(dirname "$image")/.sparsely-example.XXXXXX")
	trap 'rm -rf "$work"' EXIT
	step "building the layout"
	sparsely build -f "$(realpath "$1")" -o "$image" --skip-filesystems --force
}

# volume_bytes NAME is the size of a volume of the image.
volume_bytes() {
	sparsely ls "$image" | awk -v v="$1" '$1 == v { print $2; found = 1 } END { exit !found }'
}

# make_ext4 VOLUME LABEL [SOURCE] formats a file the size of VOLUME, filled
# from a directory or tarball. Ownership, modes and capabilities come from the
# tarball, so no root is needed.
make_ext4() {
	local fs=$work/$2.ext4 bytes
	bytes=$(volume_bytes "$1")
	truncate -s "$bytes" "$fs"
	mke2fs -q -t ext4 -L "$2" ${3:+-d "$3"} "$fs"
}

# seed_cloud_init FS puts a NoCloud seed in the root filesystem, which makes
# cloud-init set a password on first boot and report on the console.
seed_cloud_init() {
	local seed=/var/lib/cloud/seed/nocloud
	cat >"$work/user-data" <<-USERDATA
		#cloud-config
		password: ${PASSWORD:-ubuntu}
		chpasswd: {expire: false}
		runcmd:
		  - |
		    {
		      echo "sparsely-example: root is \$(findmnt -no SOURCE /)"
		      echo "sparsely-example: \$(grep -c . /proc/mdstat) lines of mdstat"
		      grep '^md' /proc/mdstat | sed 's/^/sparsely-example: /'
		      findmnt -no SOURCE /srv | sed 's/^/sparsely-example: srv is /'
		      echo "sparsely-example: state \$(systemctl is-system-running)"
		      echo "sparsely-example: done"
		    } >/dev/console
	USERDATA
	printf 'instance-id: sparsely-example\nlocal-hostname: sparsely\n' >"$work/meta-data"
	{
		for d in /var/lib/cloud /var/lib/cloud/seed "$seed"; do echo "mkdir $d"; done
		for f in user-data meta-data; do
			echo "write $work/$f $seed/$f"
			echo "set_inode_field $seed/$f uid 0"
			echo "set_inode_field $seed/$f gid 0"
		done
	} >"$work/seed.debugfs"
	debugfs -w -f "$work/seed.debugfs" "$1" >/dev/null 2>&1
	# debugfs exits 0 even when a command fails.
	debugfs -R "cat $seed/user-data" "$1" 2>/dev/null | cmp -s - "$work/user-data" ||
		{ echo "could not add the cloud-init seed to $1" >&2; exit 1; }
}

# make_esp VOLUME CMDLINE builds an EFI system partition holding systemd-boot,
# the kernel and the initrd.
make_esp() {
	local esp=$work/esp.vfat
	truncate -s "$(volume_bytes "$1")" "$esp"
	mkfs.vfat -F 32 -n ESP "$esp" >/dev/null
	dpkg-deb -x "$cache/$boot_deb" "$work/boot-deb"
	local loader
	loader=$(find "$work/boot-deb" -name 'systemd-boot*.efi' | head -n 1)
	printf 'timeout 0\ndefault ubuntu.conf\n' >"$work/loader.conf"
	cat >"$work/ubuntu.conf" <<-ENTRY
		title   Ubuntu $release
		linux   /ubuntu/vmlinuz
		initrd  /ubuntu/initrd.img
		options $2 rw console=tty0 console=$console
	ENTRY
	mmd -i "$esp" ::/EFI ::/EFI/BOOT ::/loader ::/loader/entries ::/ubuntu
	mcopy -i "$esp" "$loader" "::/EFI/BOOT/$efi_name"
	mcopy -i "$esp" "$work/loader.conf" ::/loader/loader.conf
	mcopy -i "$esp" "$work/ubuntu.conf" ::/loader/entries/ubuntu.conf
	mcopy -i "$esp" "$kernel" ::/ubuntu/vmlinuz
	mcopy -i "$esp" "$initrd" ::/ubuntu/initrd.img
}
