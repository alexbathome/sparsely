package volume_test

import (
	"bytes"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/alexbathome/sparsely/pkg/offline/build"
	"github.com/alexbathome/sparsely/pkg/offline/volume"
	"github.com/alexbathome/sparsely/pkg/sparsely/spec"
)

// layout has every kind of volume and every level of array.
const layout = `
size: 420M
partitions:
  - {size: 16M, type: linux}
  - {size: 8M, type: raid}
  - {size: 8M, type: raid}
  - {size: 8M, type: raid}
  - {size: 8M, type: raid}
  - {size: 8M, type: raid}
  - {size: 8M, type: raid}
  - {size: 40M, type: lvm}
  - {size: 40M, type: lvm}
  - {size: 40M, type: lvm}
  - {size: 40M, type: lvm}
  - {type: lvm}
md:
  - {name: plain, level: 5, devices: [2, 3, 4]}
  - {name: pv, level: 1, devices: [5, 6]}
lvm:
  - name: onmd
    md_pvs: [pv]
    lvs: [{name: root}]
  - name: vg
    pvs: [8, 9, 10, 11, 12]
    lvs:
      - {name: r0, size: 8M, raid: {level: raid0, stripes: 3}}
      - {name: r1, size: 8M, raid: {level: raid1}}
      - {name: r5, size: 8M, raid: {level: raid5, stripes: 3}}
      - {name: r6, size: 8M, raid: {level: raid6, stripes: 3}}
      - {name: r10, size: 8M, raid: {level: raid10}}
      - {name: linear}
`

func open(t *testing.T, path string) (*os.File, []volume.Volume) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := f.Close(); err != nil {
			t.Error(err)
		}
	})
	fi, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	vols, err := volume.Find(f, fi.Size())
	if err != nil {
		t.Fatal(err)
	}
	return f, vols
}

func buildImage(t *testing.T, y string) string {
	t.Helper()
	s, err := spec.Parse(strings.NewReader(y))
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(t.TempDir(), "disk.img"))
	if err != nil {
		t.Fatal(err)
	}
	if err := build.Image(f, s, build.Options{SkipFilesystems: true}); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return f.Name()
}

// p7 is a raid partition that no array uses.
var writable = []string{"md/plain", "onmd/root", "p1", "p7", "vg/linear", "vg/r0", "vg/r1", "vg/r10", "vg/r5", "vg/r6"}

func TestFindAndFill(t *testing.T) {
	path := buildImage(t, layout)
	_, vols := open(t, path)
	var got []string
	for _, v := range vols {
		if v.Holds == "" {
			got = append(got, v.Name)
		}
	}
	slices.Sort(got)
	if strings.Join(got, " ") != strings.Join(writable, " ") {
		t.Fatalf("writable volumes = %v, want %v", got, writable)
	}

	// Fill every volume to the brim with its own data, then check that a
	// fresh look at the image finds it all: no volume overlaps another.
	data := map[string][]byte{}
	for i, name := range writable {
		v, err := volume.Lookup(vols, name)
		if err != nil {
			t.Fatal(err)
		}
		b := make([]byte, v.Size)
		rng := rand.NewChaCha8([32]byte{byte(i)})
		if _, err := rng.Read(b); err != nil {
			t.Fatal(err)
		}
		if n, err := v.Fill(bytes.NewReader(b)); err != nil || n != v.Size {
			t.Fatalf("Fill(%s) = %d, %v", name, n, err)
		}
		data[name] = b
	}
	_, again := open(t, path)
	for _, name := range writable {
		v, err := volume.Lookup(again, name)
		if err != nil {
			t.Fatal(err)
		}
		got := make([]byte, v.Size)
		if _, err := v.ReadAt(got, 0); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, data[name]) {
			t.Errorf("%s does not read back", name)
		}
	}
}

func TestRefusals(t *testing.T) {
	_, vols := open(t, buildImage(t, layout))
	for name, want := range map[string]string{
		"p2":     "member of md/plain",
		"p8":     "physical volume",
		"md/pv":  "physical volume",
		"vg/nah": "no volume",
	} {
		if _, err := volume.Lookup(vols, name); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Lookup(%s) error = %v, want %q", name, err, want)
		}
	}
	v, err := volume.Lookup(vols, "p1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := v.Fill(bytes.NewReader(make([]byte, v.Size+1))); err == nil {
		t.Error("Fill accepted a source larger than the volume")
	}
}

func TestFillStaysSparse(t *testing.T) {
	path := buildImage(t, layout)
	_, vols := open(t, path)
	used := func() int64 {
		var st syscall.Stat_t
		if err := syscall.Stat(path, &st); err != nil {
			t.Fatal(err)
		}
		return st.Blocks * 512
	}
	before := used()
	for _, name := range writable {
		v, err := volume.Lookup(vols, name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := v.Fill(bytes.NewReader(make([]byte, v.Size))); err != nil {
			t.Fatal(err)
		}
	}
	if after := used(); after != before {
		t.Errorf("writing zeros grew the image from %d to %d bytes", before, after)
	}
}
