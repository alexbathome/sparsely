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
	if err := build.Image(f, s); err != nil {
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

// TestFillAlignsMirrors checks the whole path: Fill must not trust that a block
// matching on one copy matches on the others.
func TestFillAlignsMirrors(t *testing.T) {
	const content = "the same on both"
	for _, name := range []string{"onmd/root", "vg/r1", "vg/r10"} {
		t.Run(name, func(t *testing.T) {
			path := buildImage(t, layout)
			f, vols := open(t, path)
			fill := func() {
				t.Helper()
				v, err := volume.Lookup(vols, name)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := v.Fill(strings.NewReader(content)); err != nil {
					t.Fatal(err)
				}
			}
			offsets := func() []int64 {
				t.Helper()
				raw, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				var out []int64
				for at := 0; ; {
					i := bytes.Index(raw[at:], []byte(content))
					if i < 0 {
						return out
					}
					out = append(out, int64(at+i))
					at += i + 1
				}
			}
			fill()
			copies := offsets()
			if len(copies) != 2 {
				t.Fatalf("content is at %v, want two copies", copies)
			}
			for _, off := range copies {
				if _, err := f.WriteAt(make([]byte, len(content)), off); err != nil {
					t.Fatal(err)
				}
				fill()
				if got := offsets(); !slices.Equal(got, copies) {
					t.Errorf("copies after losing the one at %d and writing again: got %v, want %v", off, got, copies)
				}
			}
		})
	}
}

// TestFillReplacesContents writes a short source over a full volume: nothing
// of the old contents may remain, nor the space they took.
func TestFillReplacesContents(t *testing.T) {
	path := buildImage(t, layout)
	_, vols := open(t, path)
	used := func() int64 {
		t.Helper()
		var st syscall.Stat_t
		if err := syscall.Stat(path, &st); err != nil {
			t.Fatal(err)
		}
		return st.Blocks * 512
	}
	for _, name := range writable {
		t.Run(name, func(t *testing.T) {
			v, err := volume.Lookup(vols, name)
			if err != nil {
				t.Fatal(err)
			}
			before := used()
			if _, err := v.Fill(bytes.NewReader(bytes.Repeat([]byte{0xa5}, int(v.Size)))); err != nil {
				t.Fatal(err)
			}
			const content = "short"
			n, err := v.Fill(strings.NewReader(content))
			if err != nil {
				t.Fatal(err)
			}
			if n != int64(len(content)) {
				t.Errorf("Fill: got %d bytes, want %d", n, len(content))
			}
			got := make([]byte, v.Size)
			if _, err := v.ReadAt(got, 0); err != nil {
				t.Fatal(err)
			}
			want := make([]byte, v.Size)
			copy(want, content)
			if !bytes.Equal(got, want) {
				t.Error("old contents are left after the new ones")
			}
			// A block for the content on each copy or parity member.
			if grown := used() - before; grown > 64<<10 {
				t.Errorf("the image still uses %d more bytes than before", grown)
			}
		})
	}
}
