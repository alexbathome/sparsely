package build

import (
	"bytes"
	"os"
	"testing"
	"time"
)

// TestSeed builds the same spec repeatedly: only the seed may make a
// difference.
func TestSeed(t *testing.T) {
	s := parse(t, `
size: 96M
partitions:
  - {size: 1M, type: linux}
  - {size: 16M, type: raid}
  - {size: 16M, type: raid}
  - {size: 16M, type: raid}
  - {size: 16M, type: raid}
  - {type: lvm}
md:
  - {name: a, level: 1, devices: [2, 3]}
  - {name: b, level: 1, devices: [4, 5]}
lvm:
  - {name: vg, pvs: [6], lvs: [{name: x}]}
  - {name: onmd, md_pvs: [a], lvs: [{name: x}]}
`)
	image := func(seed uint64) []byte {
		t.Helper()
		f := newImage(t)
		if err := ImageWith(f, s, Options{Seed: &seed, Time: time.Unix(1_700_000_000, 0).UTC()}); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(f.Name())
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	first := image(1)
	if !bytes.Equal(first, image(1)) {
		t.Error("the same seed gave different images")
	}
	if bytes.Equal(first, image(2)) {
		t.Error("another seed gave the same image")
	}
	// The set UUID of an array is 16 bytes into the superblock, which is 4 KiB
	// into a member. The arrays must not share one.
	set := func(mib int) []byte { return first[mib<<20+4096+16:][:16] }
	if !bytes.Equal(set(2), set(18)) {
		t.Error("members of one array have different set uuids")
	}
	if bytes.Equal(set(2), set(34)) {
		t.Error("two arrays share a set uuid")
	}
}
