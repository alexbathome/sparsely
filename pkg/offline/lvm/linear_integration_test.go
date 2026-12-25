//go:build integration

package lvm

import (
	"bytes"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alexbathome/sparsely/pkg/sparsely/spec"
)

// linearCases are volume groups of linear LVs, with the commands that make the
// same LVs with real LVM. {vg} stands for the name of the group.
var linearCases = []struct {
	name     string
	pvs      []int64 // MiB
	lvs      []spec.LV
	commands []string
}{
	{
		name: "every kind of size, over two PVs", // 23 + 15 extents
		pvs:  []int64{96, 64},
		lvs: []spec.LV{
			{Name: "abs", Size: "10M"},     // rounds up to 3 extents
			{Name: "pvg", Size: "20%VG"},   // 7.6 rounds down to 7
			{Name: "pfr", Size: "25%FREE"}, // 7 of 28
			{Name: "span", Size: "80M"},    // 20: more than either PV has left
			{Name: "rest"},                 // 1
		},
		commands: []string{
			"lvcreate --yes --name abs --size 10m {vg}",
			"lvcreate --yes --name pvg --extents 20%VG {vg}",
			"lvcreate --yes --name pfr --extents 25%FREE {vg}",
			"lvcreate --yes --name span --size 80m {vg}",
			"lvcreate --yes --name rest --extents 100%FREE {vg}",
		},
	},
	{
		name: "grow",
		pvs:  []int64{80},
		lvs:  []spec.LV{{Name: "g", Size: "8M", Grow: true}, {Name: "h", Size: "8M"}},
		commands: []string{
			"lvcreate --yes --name g --size 8m {vg}",
			"lvcreate --yes --name h --size 8m {vg}",
			"lvextend --extents +100%FREE {vg}/g",
		},
	},
}

// TestKernelActivatesLinear activates offline-written linear LVs, compares
// their sizes with those of LVs that LVM made, and reads back what was written
// into them.
func TestKernelActivatesLinear(t *testing.T) {
	for i, tt := range linearCases {
		t.Run(tt.name, func(t *testing.T) {
			images := func() []string {
				t.Helper()
				dir := t.TempDir()
				var paths []string
				for n, mib := range tt.pvs {
					p := filepath.Join(dir, fmt.Sprintf("pv%d.img", n))
					if err := os.WriteFile(p, nil, 0o600); err != nil {
						t.Fatal(err)
					}
					if err := os.Truncate(p, mib*spec.MiB); err != nil {
						t.Fatal(err)
					}
					paths = append(paths, p)
				}
				return paths
			}
			// sizes lists every LV of a group with its size in bytes.
			sizes := func(h host, vg string) string {
				t.Helper()
				out := h.lvm(t, "lvs", "--noheadings", "--nosuffix", "--units", "b", "-o", "lv_name,lv_size", "-O", "lv_name", vg)
				return strings.Join(strings.Fields(out), " ")
			}

			ref := fmt.Sprintf("sparsely_linref%d_%d", os.Getpid(), i)
			real := newHost(t, images())
			real.lvm(t, "pvcreate", append([]string{"--yes"}, real.loops...)...)
			real.lvm(t, "vgcreate", append([]string{ref}, real.loops...)...)
			t.Cleanup(func() { real.lvm(t, "vgremove", "-ff", "--yes", ref) })
			for _, c := range tt.commands {
				args := strings.Fields(strings.ReplaceAll(c, "{vg}", ref))
				real.lvm(t, args[0], args[1:]...)
			}

			name := fmt.Sprintf("sparsely_lin%d_%d", os.Getpid(), i)
			paths := images()
			var devs []Device
			for n, p := range paths {
				f, err := os.OpenFile(p, os.O_RDWR, 0)
				if err != nil {
					t.Fatal(err)
				}
				defer f.Close()
				devs = append(devs, Device{W: f, Size: tt.pvs[n] * spec.MiB})
			}
			v, err := Create(spec.VG{Name: name, PVs: make([]int, len(paths)), LVs: tt.lvs}, devs, Options{})
			if err != nil {
				t.Fatal(err)
			}
			want := map[string][]byte{}
			rng := rand.NewChaCha8([32]byte{5})
			for _, lv := range v.LVs {
				b := make([]byte, lv.Size)
				if _, err := rng.Read(b); err != nil {
					t.Fatal(err)
				}
				if _, err := lv.WriterAt().WriteAt(b, 0); err != nil {
					t.Fatal(err)
				}
				want[lv.Name] = b
			}

			h := newHost(t, paths)
			t.Cleanup(func() { h.lvm(t, "vgchange", "-an", name) })
			h.lvm(t, "vgck", name)
			h.lvm(t, "vgchange", "-ay", name)
			command(t, "udevadm", "settle")
			if got, want := sizes(h, name), sizes(real, ref); got != want {
				t.Errorf("sizes: got %s, want lvcreate's %s", got, want)
			}
			for _, lv := range v.LVs {
				f, err := os.Open("/dev/" + name + "/" + lv.Name)
				if err != nil {
					t.Fatal(err)
				}
				got, err := io.ReadAll(f)
				if cerr := f.Close(); cerr != nil {
					t.Fatal(cerr)
				}
				if err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(got, want[lv.Name]) {
					t.Errorf("%s: kernel reads %d bytes that differ from the %d written", lv.Name, len(got), len(want[lv.Name]))
				}
			}
		})
	}
}
