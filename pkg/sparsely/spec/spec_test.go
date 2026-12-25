package spec

import (
	"slices"
	"strings"
	"testing"
)

const good = `
size: 1G
partitions:
  - {size: 100M, type: efi}
  - {size: 200M, type: linux}
  - {type: lvm}
lvm:
  - name: vg0
    pvs: [3]
    lvs:
      - {name: data, size: 100M}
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
		"partition fs":       "size: 1G\npartitions:\n  - {size: 10M, type: linux, fs: ext4}\n",
		"partition label":    "size: 1G\npartitions:\n  - {size: 10M, type: linux, label: root}\n",
		"md fs":              "size: 1G\npartitions:\n  - {size: 10M, type: raid}\n  - {size: 10M, type: raid}\nmd:\n  - {name: a, level: 1, devices: [1, 2], fs: ext4}\n",
		"lv fs":              "size: 1G\npartitions:\n  - {size: 10M, type: lvm}\nlvm:\n  - {name: v, pvs: [1], lvs: [{name: a, fs: ext4}]}\n",
		"pv not lvm":         "size: 1G\npartitions:\n  - {size: 10M, type: linux}\nlvm:\n  - {name: v, pvs: [1], lvs: [{name: a}]}\n",
		"pv out of range":    "size: 1G\nlvm:\n  - {name: v, pvs: [1], lvs: [{name: a}]}\n",
		"vg name":            "size: 1G\npartitions:\n  - {size: 10M, type: lvm}\nlvm:\n  - {name: '../x', pvs: [1], lvs: [{name: a}]}\n",
		"md wrong part type": "size: 1G\npartitions:\n  - {size: 10M, type: linux}\n  - {size: 10M, type: linux}\nmd:\n  - {name: a, level: 1, devices: [1, 2]}\n",
		"md too few":         "size: 1G\npartitions:\n  - {size: 10M, type: raid}\nmd:\n  - {name: a, level: 5, devices: [1]}\n",
		"md bad level":       "size: 1G\npartitions:\n  - {size: 10M, type: raid}\n  - {size: 10M, type: raid}\nmd:\n  - {name: a, level: 3, devices: [1, 2]}\n",
		"md_pv unknown":      "size: 1G\nlvm:\n  - {name: v, md_pvs: [nope], lvs: [{name: x}]}\n",
		"raid1 one pv":       "size: 1G\npartitions:\n  - {size: 10M, type: lvm}\nlvm:\n  - {name: v, pvs: [1], lvs: [{name: x, size: 1M, raid: {level: raid1}}]}\n",
		"raid5 two pvs":      "size: 1G\npartitions:\n  - {size: 10M, type: lvm}\n  - {size: 10M, type: lvm}\nlvm:\n  - {name: v, pvs: [1, 2], lvs: [{name: x, size: 1M, raid: {level: raid5}}]}\n",
		"raid bad level":     "size: 1G\npartitions:\n  - {size: 10M, type: lvm}\nlvm:\n  - {name: v, pvs: [1], lvs: [{name: x, size: 1M, raid: {level: raid2}}]}\n",
		"grow no size":       "size: 1G\npartitions:\n  - {size: 10M, type: lvm}\nlvm:\n  - {name: v, pvs: [1], lvs: [{name: x, grow: true}]}\n",
		"two grows":          "size: 1G\npartitions:\n  - {size: 10M, type: lvm}\nlvm:\n  - {name: v, pvs: [1], lvs: [{name: x, size: 1M, grow: true}, {name: y, size: 1M, grow: true}]}\n",
		"grow with rest":     "size: 1G\npartitions:\n  - {size: 10M, type: lvm}\nlvm:\n  - {name: v, pvs: [1], lvs: [{name: x, size: 1M, grow: true}, {name: y}]}\n",
		"bad percent":        "size: 1G\npartitions:\n  - {size: 10M, type: lvm}\nlvm:\n  - {name: v, pvs: [1], lvs: [{name: x, size: 101%VG}]}\n",
		"second document":    "size: 1G\n---\nsize: 2G\n",
		"reserved lv name":   "size: 1G\npartitions:\n  - {size: 20M, type: lvm}\n  - {size: 20M, type: lvm}\nlvm:\n  - {name: v, pvs: [1, 2], lvs: [{name: pvmove0}]}\n",
		"reserved lv suffix": "size: 1G\npartitions:\n  - {size: 20M, type: lvm}\n  - {size: 20M, type: lvm}\nlvm:\n  - {name: v, pvs: [1, 2], lvs: [{name: a_rimage_0}]}\n",
		"raid grow":          "size: 1G\npartitions:\n  - {size: 20M, type: lvm}\n  - {size: 20M, type: lvm}\nlvm:\n  - {name: v, pvs: [1, 2], lvs: [{name: x, size: 8M, grow: true, raid: {level: raid1}}]}\n",
		"raid10 two mirrors": "size: 1G\npartitions: [{size: 20M, type: lvm}, {size: 20M, type: lvm}, {size: 20M, type: lvm}, {size: 20M, type: lvm}, {size: 20M, type: lvm}, {size: 20M, type: lvm}]\nlvm:\n  - {name: v, pvs: [1, 2, 3, 4, 5, 6], lvs: [{name: x, size: 8M, raid: {level: raid10, mirrors: 2}}]}\n",
		"vg md and array":    "size: 1G\npartitions: [{size: 20M, type: raid}, {size: 20M, type: raid}, {type: lvm}]\nmd: [{name: x, level: 1, devices: [1, 2]}]\nlvm: [{name: md, pvs: [3], lvs: [{name: x}]}]\n",
		"bios on dos":        "size: 1G\ntable: dos\npartitions: [{size: 1M, type: bios}]\n",
		"active on gpt":      "size: 1G\npartitions: [{size: 1M, type: linux, active: true}]\n",
		"two active":         "size: 1G\ntable: dos\npartitions: [{size: 1M, type: linux, active: true}, {size: 1M, type: linux, active: true}]\n",
		"disk uuid":          "size: 1G\nuuid: nope\n",
		"zero uuid":          "size: 1G\nuuid: 00000000-0000-0000-0000-000000000000\n",
		"dos uuid":           "size: 1G\ntable: dos\nuuid: 11111111-2222-4333-8444-555555555555\n",
		"partition uuid":     "size: 1G\npartitions: [{type: linux, uuid: xyz}]\n",
		"same uuid":          "size: 1G\npartitions: [{size: 1M, type: linux, uuid: AAAAAAAA-bbbb-4ccc-8ddd-eeeeeeeeeeee}, {type: linux, uuid: aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee}]\n",
		"uuid of the disk":   "size: 1G\nuuid: 11111111-2222-4333-8444-555555555555\npartitions: [{type: linux, uuid: 11111111-2222-4333-8444-555555555555}]\n",
		"dos partition uuid": "size: 1G\ntable: dos\npartitions: [{type: linux, uuid: 11111111-2222-4333-8444-555555555555}]\n",
		"dos partition name": "size: 1G\ntable: dos\npartitions: [{type: linux, name: x}]\n",
		"long name":          "size: 1G\npartitions: [{type: linux, name: xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx}]\n",
		"control in name":    "size: 1G\npartitions: [{type: linux, name: \"a\\tb\"}]\n",
		"dos 5 parts":        "size: 1G\ntable: dos\npartitions:\n  - {size: 1M, type: linux}\n  - {size: 1M, type: linux}\n  - {size: 1M, type: linux}\n  - {size: 1M, type: linux}\n  - {size: 1M, type: linux}\n",
	}
	for name, y := range cases {
		if _, err := Parse(strings.NewReader(y)); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func TestWarnings(t *testing.T) {
	tests := []struct {
		name, spec string
		want       []string
	}{
		{"everything used", good, nil},
		{
			"unused members",
			"size: 1G\npartitions: [{size: 8M, type: lvm}, {size: 8M, type: raid}, {size: 8M, type: swap}]\n",
			[]string{"partition 1 has type lvm but is in no volume group", "partition 2 has type raid but is in no array"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, err := Parse(strings.NewReader(tt.spec))
			if err != nil {
				t.Fatal(err)
			}
			if got := s.Warnings(); !slices.Equal(got, tt.want) {
				t.Errorf("Warnings: got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestCheckLVName(t *testing.T) {
	tests := []struct {
		name     string
		reserved bool
	}{
		{"root", false},
		{"my_data", false},
		{"cvol", false},
		{"a_snapshot", false},
		{"snapshots", true},
		{"pvmove0", true},
		{"a_cvol", true},
		{"a_rimage_0", true},
		{"a_tdatabase", true}, // lvcreate looks anywhere in the name
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := CheckLVName(tt.name); (err != nil) != tt.reserved {
				t.Errorf("CheckLVName(%q): got %v, want reserved = %v", tt.name, err, tt.reserved)
			}
		})
	}
}
