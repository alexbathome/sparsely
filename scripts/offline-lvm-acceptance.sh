#!/usr/bin/env bash
# Acceptance test for the offline LVM writer (pkg/offline/lvm).
#
#   scripts/offline-lvm-acceptance.sh                run both stages (asks sudo for stage 2)
#   scripts/offline-lvm-acceptance.sh prepare DIR    stage 1, needs Go, NO root: writes PV images
#   scripts/offline-lvm-acceptance.sh verify DIR     stage 2, needs root, NO Go: copy DIR to any
#                                                    Linux box with lvm2 + e2fsprogs and run it there
#
# Stage 2 attaches loop devices, so it only touches files in DIR and the loop
# devices it creates. It uses VG names sparsely_off_a/_b; refuses to run if
# they exist. A device filter limits LVM to its own loop devices.
#
# What it checks, in order:
#  1. REFERENCE: builds the same layout with real pvcreate/vgcreate/lvcreate/
#     lvextend and records the LV sizes.
#  2. vgchange -ay on the offline-written images.
#  3. LV sizes equal the reference's (validates the rounding rules).
#  4. Marker bytes written offline through the exposed (PV, offset) map read
#     back identically through /dev/<vg>/<lv>, including across PV boundaries.
#  5. mkfs.ext4 + fsck.ext4 -fn on every LV.
set -euo pipefail

VGS=(sparsely_off_a sparsely_off_b)
here=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)

die() { echo "FAIL: $*" >&2; exit 1; }

write_spec() {
  cat >"$1" <<'YAML'
size: 1G
partitions:
  - {size: 96M, type: lvm}   # 23 extents
  - {size: 64M, type: lvm}   # 15 extents
  - {size: 80M, type: lvm}   # 19 extents
lvm:
  - name: sparsely_off_a     # 38 extents over two PVs
    pvs: [1, 2]
    lvs:
      - {name: abs, size: 10M}      # rounds up to 12M = 3 extents
      - {name: pvg, size: 20%VG}    # floor(38*20/100) = 7
      - {name: pfr, size: 25%FREE}  # floor(28*25/100) = 7
      - {name: span, size: 80M}     # 20 extents: 6 left on PV1 + 14 on PV2 => spans
      - {name: rest}                # 100%FREE = 1
  - name: sparsely_off_b
    pvs: [3]
    lvs:
      - {name: g, size: 8M, grow: true}
      - {name: h, size: 8M}
YAML
}

# The LVM commands equivalent to write_spec, used to build the reference. Keep
# the two in step.
write_ref_commands() {
  cat >"$1" <<'CMDS'
lvcreate --yes --name abs --size 10m sparsely_off_a
lvcreate --yes --name pvg --extents 20%VG sparsely_off_a
lvcreate --yes --name pfr --extents 25%FREE sparsely_off_a
lvcreate --yes --name span --size 80m sparsely_off_a
lvcreate --yes --name rest --extents 100%FREE sparsely_off_a
lvcreate --yes --name g --size 8m sparsely_off_b
lvcreate --yes --name h --size 8m sparsely_off_b
lvextend --extents +100%FREE sparsely_off_b/g
CMDS
}

prepare() {
  local dir=$1
  mkdir -p "$dir/img"
  write_spec "$dir/spec.yaml"
  (cd "$here" && go build -o "$dir/lvmimg" ./cmd/lvmimg)
  rm -f "$dir"/img/*.img
  "$dir/lvmimg" -spec "$dir/spec.yaml" -dir "$dir/img" >"$dir/manifest.tsv"
  write_ref_commands "$dir/ref-commands.txt"
  echo "prepared $dir (unprivileged): $(grep -c '^lv' "$dir/manifest.tsv") LVs, images in $dir/img"
}

# --- stage 2 ---------------------------------------------------------------

LOOPS=()
conf=""
L() { local c=$1; shift; lvm "$c" "$@" --config "$conf" </dev/null; }

cleanup() {
  set +e
  for vg in "${VGS[@]}"; do
    L vgchange -an "$vg" >/dev/null 2>&1
    L vgremove -ff -y "$vg" >/dev/null 2>&1
  done
  for d in "${LOOPS[@]}"; do L pvremove -ff -y "$d" >/dev/null 2>&1; losetup -d "$d" 2>/dev/null; done
}

ATTACHED=""
attach() { # file -> sets ATTACHED to the loop device, records it, refreshes the filter.
  # Not run in a subshell, or the bookkeeping would be lost.
  local dev
  dev=$(losetup --find --show "$1")
  ATTACHED=$dev
  LOOPS+=("$dev")
  local accept="" d
  for d in "${LOOPS[@]}"; do accept+="\"a|^${d}\$|\", "; done
  conf="devices { use_devicesfile = 0 filter = [ ${accept}\"r|.*|\" ] }"
  [[ ${NO_UDEV:-} ]] && conf+=" activation { udev_sync = 0 udev_rules = 0 }"
}

verify() {
  local dir=$1
  [[ $EUID -eq 0 ]] || die "stage 2 needs root"
  for t in lvm losetup mkfs.ext4 fsck.ext4 dd sha256sum; do command -v "$t" >/dev/null || die "$t not installed"; done
  # Look with LVM's normal configuration, before any filter hides things.
  existing=$(lvm vgs --noheadings -o vg_name </dev/null 2>/dev/null | tr -d ' ')
  for vg in "${VGS[@]}"; do
    grep -qx "$vg" <<<"$existing" && die "volume group $vg already exists on this machine"
  done
  conf='devices { use_devicesfile = 0 filter = [ "r|.*|" ] }'
  trap cleanup EXIT

  echo "== 1. reference: the same layout built by real LVM"
  declare -A ref
  while IFS=$'\t' read -r kind vg files; do
    [[ $kind == vg ]] || continue
    local devs=() f
    for f in $files; do
      truncate -s "$(stat -c %s "$dir/img/$f")" "$dir/ref-$f"
      attach "$dir/ref-$f"; devs+=("$ATTACHED")
    done
    L pvcreate --yes "${devs[@]}" >/dev/null
    L vgcreate "$vg" "${devs[@]}" >/dev/null
    local line
    while read -r line; do
      [[ $line =~ [[:space:]]$vg(/|$) ]] || continue
      set -- $line; local c=$1; shift
      L "$c" "$@" >/dev/null
    done <"$dir/ref-commands.txt"
    while IFS=$'\t' read -r name size; do ref["$vg/$name"]=$size; done \
      < <(L lvs --noheadings --nosuffix --units b -o lv_name,lv_size --separator $'\t' "$vg" | sed 's/^ *//')
    L vgchange -an "$vg" >/dev/null
    L vgremove -ff -y "$vg" >/dev/null
    for d in "${devs[@]}"; do L pvremove -ff -y "$d" >/dev/null; done
  done <"$dir/manifest.tsv"
  cleanup; LOOPS=()

  echo "== 2. attach the offline-written images and vgchange -ay"
  while IFS=$'\t' read -r kind vg files; do
    [[ $kind == vg ]] || continue
    for f in $files; do attach "$dir/img/$f"; done
  done <"$dir/manifest.tsv"
  L pvscan --cache >/dev/null 2>&1 || true
  for vg in "${VGS[@]}"; do
    out=$(L vgchange -ay "$vg" 2>&1) || die "vgchange -ay $vg: $out"
    echo "$out" | sed 's/^/   /'
    grep -qiE 'inconsistent|mismatch|checksum|bad ' <<<"$out" && die "vgchange reported a metadata problem for $vg"
    L vgck "$vg" || die "vgck $vg"
  done
  command -v udevadm >/dev/null && udevadm settle

  echo "== 3. LV sizes against the reference (rounding rules)"
  local bad=0
  while IFS=$'\t' read -r kind vg lv size segs; do
    [[ $kind == lv ]] || continue
    real=$(L lvs --noheadings --nosuffix --units b -o lv_size "$vg/$lv" | tr -d ' ')
    if [[ $size == "$real" && $real == "${ref[$vg/$lv]:-}" ]]; then
      echo "   ok   $vg/$lv  $real bytes (offline said $size, reference ${ref[$vg/$lv]}, $segs segment(s))"
    else
      echo "   BAD  $vg/$lv: offline $size, activated $real, reference ${ref[$vg/$lv]:-?}"; bad=1
    fi
  done <"$dir/manifest.tsv"
  [[ $bad == 0 ]] || die "size mismatch"

  echo "== 4. marker bytes through the device-mapper devices"
  while IFS=$'\t' read -r kind vg lv off len sum; do
    [[ $kind == mark ]] || continue
    got=$(dd if="/dev/$vg/$lv" iflag=skip_bytes,count_bytes skip="$off" count="$len" status=none | sha256sum | cut -d' ' -f1)
    [[ $got == "$sum" ]] || die "$vg/$lv: bytes at $off differ from what was written offline"
  done <"$dir/manifest.tsv"
  echo "   $(grep -c '^mark' "$dir/manifest.tsv") markers match"

  echo "== 5. mkfs.ext4 + fsck on every LV"
  while IFS=$'\t' read -r kind vg lv _; do
    [[ $kind == lv ]] || continue
    mkfs.ext4 -q -F "/dev/$vg/$lv"
    fsck.ext4 -fn "/dev/$vg/$lv" >/dev/null || die "fsck $vg/$lv"
    echo "   ok   $vg/$lv"
  done <"$dir/manifest.tsv"
  echo "PASS"
}

case "${1:-all}" in
  prepare) prepare "${2:?usage: prepare DIR}" ;;
  verify)  verify "${2:?usage: verify DIR}" ;;
  all)
    work=$(mktemp -d)
    prepare "$work"
    echo "stage 2 needs root; running: sudo $0 verify $work"
    sudo "$(readlink -f "${BASH_SOURCE[0]}")" verify "$work"
    ;;
  *) die "usage: $0 [prepare DIR | verify DIR]" ;;
esac
