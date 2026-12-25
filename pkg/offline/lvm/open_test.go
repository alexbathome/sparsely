package lvm

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/alexbathome/sparsely/pkg/sparsely/spec"
)

// TestOpenUsesNewestMetadata gives Open PVs of one volume group of which one
// missed an update, as happens when it was absent while the group changed.
func TestOpenUsesNewestMetadata(t *testing.T) {
	const size = 64 * spec.MiB
	pin := Pin{VG: strings.Repeat("v", uuidLen), PVs: []string{strings.Repeat("a", uuidLen), strings.Repeat("b", uuidLen)}}
	// commit writes the group as of seqno and returns what its PVs hold.
	commit := func(t *testing.T, seqno uint64, lvSize string) []Found {
		t.Helper()
		var devs []Device
		var files []*os.File
		for i := range 2 {
			f, err := os.Create(filepath.Join(t.TempDir(), "pv"+strconv.Itoa(i)))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := f.Close(); err != nil {
					t.Error(err)
				}
			})
			if err := f.Truncate(size); err != nil {
				t.Fatal(err)
			}
			files = append(files, f)
			devs = append(devs, Device{W: f, Size: size})
		}
		vg := spec.VG{Name: "vg", PVs: []int{1, 2}, LVs: []spec.LV{{Name: "a", Size: lvSize}}}
		if _, err := Create(vg, devs, Options{Seqno: seqno, Pin: pin}); err != nil {
			t.Fatal(err)
		}
		var found []Found
		for _, f := range files {
			x, err := Examine(f)
			if err != nil {
				t.Fatal(err)
			}
			found = append(found, x)
		}
		return found
	}

	// 9 and 10 also tell a numeric comparison from a textual one.
	old, current := commit(t, 9, "8M"), commit(t, 10, "32M")
	tests := []struct {
		name string
		pvs  []Found
	}{
		{"stale first", []Found{old[0], current[1]}},
		{"stale last", []Found{current[0], old[1]}},
		{"stale listed first", []Found{old[1], current[0]}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			vgs, err := Open(tt.pvs)
			if err != nil {
				t.Fatal(err)
			}
			if len(vgs) != 1 {
				t.Fatalf("got %d volume groups, want 1", len(vgs))
			}
			if got, want := vgs[0].LV("a").Size, int64(32*spec.MiB); got != want {
				t.Errorf("size of the LV: got %d, want %d", got, want)
			}
		})
	}
}
