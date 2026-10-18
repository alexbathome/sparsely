package spec

import (
	"strings"
	"testing"
)

const good = `
size: 1G
partitions:
  - {size: 100M, type: efi, fs: vfat, label: EFI}
  - {size: 200M, type: linux, fs: ext4, label: root}
  - {type: lvm}
lvm:
  - name: vg0
    pvs: [3]
    lvs:
      - {name: data, size: 100M, fs: xfs}
      - {name: rest}
`

func TestParseGood(t *testing.T) {
	s, err := Parse(strings.NewReader(good))
	if err != nil {
		t.Fatal(err)
	}
	if s.DiskBytes() != 1<<30 {
		t.Fatalf("disk = %d", s.DiskBytes())
	}
}

func TestInvalid(t *testing.T) {
	cases := map[string]string{
		"unknown field":      "size: 1G\nbogus: 1\n",
		"bad size":           "size: lots\n",
		"unaligned":          "size: 1500K\n",
		"too big partitions": "size: 10M\npartitions:\n  - {size: 10M, type: linux}\n",
		"middle rest":        "size: 1G\npartitions:\n  - {type: linux}\n  - {size: 10M, type: linux}\n",
		"bad type":           "size: 1G\npartitions:\n  - {size: 10M, type: ntfs}\n",
		"lvm with fs":        "size: 1G\npartitions:\n  - {size: 10M, type: lvm, fs: ext4}\n",
		"pv not lvm":         "size: 1G\npartitions:\n  - {size: 10M, type: linux}\nlvm:\n  - {name: v, pvs: [1], lvs: [{name: a}]}\n",
		"pv out of range":    "size: 1G\nlvm:\n  - {name: v, pvs: [1], lvs: [{name: a}]}\n",
		"option injection":   "size: 1G\npartitions:\n  - {size: 10M, type: linux, fs: ext4, label: -x}\n",
		"label too long":     "size: 1G\npartitions:\n  - {size: 10M, type: efi, fs: vfat, label: ABCDEFGHIJKL}\n",
		"vg name":            "size: 1G\npartitions:\n  - {size: 10M, type: lvm}\nlvm:\n  - {name: '../x', pvs: [1], lvs: [{name: a}]}\n",
		"md wrong part type": "size: 1G\npartitions:\n  - {size: 10M, type: linux}\n  - {size: 10M, type: linux}\nmd:\n  - {name: a, level: 1, devices: [1, 2]}\n",
		"md too few":         "size: 1G\npartitions:\n  - {size: 10M, type: raid}\nmd:\n  - {name: a, level: 5, devices: [1]}\n",
		"md bad level":       "size: 1G\npartitions:\n  - {size: 10M, type: raid}\n  - {size: 10M, type: raid}\nmd:\n  - {name: a, level: 3, devices: [1, 2]}\n",
		"md pv has fs":       "size: 1G\npartitions:\n  - {size: 10M, type: raid}\n  - {size: 10M, type: raid}\nmd:\n  - {name: a, level: 1, devices: [1, 2], fs: ext4}\nlvm:\n  - {name: v, md_pvs: [a], lvs: [{name: x}]}\n",
		"md_pv unknown":      "size: 1G\nlvm:\n  - {name: v, md_pvs: [nope], lvs: [{name: x}]}\n",
		"raid1 one pv":       "size: 1G\npartitions:\n  - {size: 10M, type: lvm}\nlvm:\n  - {name: v, pvs: [1], lvs: [{name: x, size: 1M, raid: {level: raid1}}]}\n",
		"raid5 two pvs":      "size: 1G\npartitions:\n  - {size: 10M, type: lvm}\n  - {size: 10M, type: lvm}\nlvm:\n  - {name: v, pvs: [1, 2], lvs: [{name: x, size: 1M, raid: {level: raid5}}]}\n",
		"raid bad level":     "size: 1G\npartitions:\n  - {size: 10M, type: lvm}\nlvm:\n  - {name: v, pvs: [1], lvs: [{name: x, size: 1M, raid: {level: raid2}}]}\n",
		"grow no size":       "size: 1G\npartitions:\n  - {size: 10M, type: lvm}\nlvm:\n  - {name: v, pvs: [1], lvs: [{name: x, grow: true}]}\n",
		"two grows":          "size: 1G\npartitions:\n  - {size: 10M, type: lvm}\nlvm:\n  - {name: v, pvs: [1], lvs: [{name: x, size: 1M, grow: true}, {name: y, size: 1M, grow: true}]}\n",
		"grow with rest":     "size: 1G\npartitions:\n  - {size: 10M, type: lvm}\nlvm:\n  - {name: v, pvs: [1], lvs: [{name: x, size: 1M, grow: true}, {name: y}]}\n",
		"bad percent":        "size: 1G\npartitions:\n  - {size: 10M, type: lvm}\nlvm:\n  - {name: v, pvs: [1], lvs: [{name: x, size: 101%VG}]}\n",
		"dos 5 parts":        "size: 1G\ntable: dos\npartitions:\n  - {size: 1M, type: linux}\n  - {size: 1M, type: linux}\n  - {size: 1M, type: linux}\n  - {size: 1M, type: linux}\n  - {size: 1M, type: linux}\n",
	}
	for name, y := range cases {
		if _, err := Parse(strings.NewReader(y)); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}
