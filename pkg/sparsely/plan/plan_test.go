package plan

import (
	"strings"
	"testing"

	"github.com/alexbathome/sparsely/pkg/sparsely/spec"
)

func TestBuild(t *testing.T) {
	sp, err := spec.Parse(strings.NewReader(`
size: 1G
partitions:
  - {size: 100M, type: efi, fs: vfat, label: EFI}
  - {type: lvm}
lvm:
  - name: vg0
    pvs: [2]
    lvs:
      - {name: data, size: 100M, fs: ext4, label: data}
      - {name: rest}
`))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, s := range Build(sp, "/dev/loop7") {
		got = append(got, s.String())
	}
	want := []string{
		"sfdisk --quiet /dev/loop7",
		"mkfs.vfat -n EFI /dev/loop7p1",
		"pvcreate --yes /dev/loop7p2",
		"vgcreate vg0 /dev/loop7p2",
		"lvcreate --yes --name data --size 100m vg0",
		"lvcreate --yes --name rest --extents 100%FREE vg0",
		"mkfs.ext4 -q -E lazy_itable_init=1,lazy_journal_init=1 -L data /dev/vg0/data",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("got:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if s := Build(sp, "/dev/loop7")[0].Stdin; s != "label: gpt\n,204800,U\n,,V\n" {
		t.Fatalf("sfdisk script = %q", s)
	}
}

func steps(t *testing.T, y string) []string {
	t.Helper()
	sp, err := spec.Parse(strings.NewReader(y))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, s := range Build(sp, "/dev/loop7") {
		out = append(out, s.String())
	}
	return out
}

func TestMDAndRaidLV(t *testing.T) {
	got := steps(t, `
size: 1G
partitions:
  - {size: 100M, type: raid}
  - {size: 100M, type: raid}
  - {size: 100M, type: lvm}
  - {size: 100M, type: lvm}
md:
  - {name: data, level: 1, devices: [1, 2], fs: ext4}
lvm:
  - name: vg0
    pvs: [3, 4]
    lvs:
      - {name: mirror, size: 50M, raid: {level: raid1}}
      - {name: stripe, size: 20%VG, raid: {level: raid0}}
`)
	want := []string{
		"sfdisk --quiet /dev/loop7",
		"mdadm --create /dev/md/data --run --assume-clean --bitmap=none --metadata=1.2 --name=data --level=1 --raid-devices=2 /dev/loop7p1 /dev/loop7p2",
		"mkfs.ext4 -q -E lazy_itable_init=1,lazy_journal_init=1 /dev/md/data",
		"pvcreate --yes /dev/loop7p3 /dev/loop7p4",
		"vgcreate vg0 /dev/loop7p3 /dev/loop7p4",
		"lvcreate --yes --name mirror --size 50m --type raid1 --mirrors 1 --nosync vg0",
		"lvcreate --yes --name stripe --extents 20%VG --type raid0 --stripes 2 vg0",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("got:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestMDAsPVAndGrow(t *testing.T) {
	got := steps(t, `
size: 1G
partitions:
  - {size: 100M, type: raid}
  - {size: 100M, type: raid}
md:
  - {name: pv, level: 1, devices: [1, 2]}
lvm:
  - name: vg0
    md_pvs: [pv]
    lvs:
      - {name: root, size: 50M, grow: true, fs: xfs}
      - {name: var, size: 20M}
`)
	tail := got[len(got)-6:]
	want := []string{
		"pvcreate --yes /dev/md/pv",
		"vgcreate vg0 /dev/md/pv",
		"lvcreate --yes --name root --size 50m vg0",
		"lvcreate --yes --name var --size 20m vg0",
		"lvextend --extents +100%FREE vg0/root",
		"mkfs.xfs -q /dev/vg0/root",
	}
	if strings.Join(tail, "\n") != strings.Join(want, "\n") {
		t.Fatalf("got:\n%s", strings.Join(tail, "\n"))
	}
}
