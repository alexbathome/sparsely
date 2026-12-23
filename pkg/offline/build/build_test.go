package build

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/alexbathome/sparsely/pkg/sparsely/spec"
)

func parse(t *testing.T, y string) spec.Spec {
	t.Helper()
	s, err := spec.Parse(strings.NewReader(y))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func newImage(t *testing.T) *os.File {
	t.Helper()
	f, err := os.Create(filepath.Join(t.TempDir(), "disk.img"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := f.Close(); err != nil {
			t.Error(err)
		}
	})
	return f
}

// everything uses each thing that can be built: md, LVM on md and on a
// partition, and a raid LV. %s is a unique prefix for VG names.
const everything = `
size: 1G
partitions:
  - {size: 100M, type: efi}
  - {size: 100M, type: raid}
  - {size: 100M, type: raid}
  - {size: 200M, type: lvm}
  - {type: lvm}
md:
  - {name: PREFIXmd, level: 1, devices: [2, 3]}
lvm:
  - name: PREFIXa
    md_pvs: [PREFIXmd]
    lvs: [{name: root}]
  - name: PREFIXb
    pvs: [4, 5]
    lvs:
      - {name: mirror, size: 64M, raid: {level: raid1}}
      - {name: data}
`

func everythingSpec(t *testing.T, prefix string) spec.Spec {
	t.Helper()
	return parse(t, strings.ReplaceAll(everything, "PREFIX", prefix))
}

func TestImage(t *testing.T) {
	s := everythingSpec(t, "t")
	f := newImage(t)
	// Old content must not survive: parity relies on zeros.
	if _, err := f.WriteString("stale"); err != nil {
		t.Fatal(err)
	}
	if err := Image(f, s, Options{}); err != nil {
		t.Fatal(err)
	}
	fi, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if got := fi.Size(); got != 1<<30 {
		t.Errorf("image is %d bytes, want the 1 GiB of the disk", got)
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		t.Fatal("no block count")
	}
	if used := st.Blocks * 512; used > 4*spec.MiB {
		t.Errorf("a 1 GiB image uses %d bytes on disk; it is not sparse", used)
	}
}

func TestFilesystems(t *testing.T) {
	s := parse(t, `
size: 100M
partitions:
  - {size: 10M, type: efi, fs: vfat}
  - {size: 10M, type: swap}
  - {type: lvm}
lvm:
  - {name: vg, pvs: [3], lvs: [{name: root, fs: ext4}]}
`)
	err := Image(newImage(t), s, Options{})
	if err == nil {
		t.Fatal("Image succeeded with filesystems")
	}
	for _, want := range []string{"partition 1 (vfat)", "partition 2 (swap)", "vg/root (ext4)"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q lacks %q", err, want)
		}
	}
	if err := Image(newImage(t), s, Options{SkipFilesystems: true}); err != nil {
		t.Errorf("Image with SkipFilesystems: %v", err)
	}
}
