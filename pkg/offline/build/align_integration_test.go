//go:build integration

package build

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/alexbathome/sparsely/internal/mdtest"
)

// TestPVStartMatchesPvcreate builds volume groups on arrays and compares where
// their extents start, and how many there are, with what real LVM makes of the
// same array.
func TestPVStartMatchesPvcreate(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Fatal("integration tests need root: go test -tags=integration -exec sudo")
	}
	for i, tt := range alignCases {
		t.Run(fmt.Sprintf("raid%d_%d", tt.level, tt.members), func(t *testing.T) {
			name := fmt.Sprintf("sparsely_align%d_%d", os.Getpid(), i)
			f := newImage(t)
			// With 104 MiB members, a RAID 5 of four holds one extent more
			// when its data is misaligned.
			if err := Image(f, alignSpec(t, name, tt.level, tt.members, 104)); err != nil {
				t.Fatal(err)
			}
			loop := command(t, "losetup", "--find", "--show", "--partscan", f.Name())
			t.Cleanup(func() { command(t, "losetup", "--detach", loop) })
			command(t, "udevadm", "settle")
			var parts []string
			for n := range tt.members {
				parts = append(parts, fmt.Sprintf("%sp%d", loop, n+1))
			}
			dev := mdtest.FreeArray(t)
			command(t, append([]string{"mdadm", "--assemble", dev}, parts...)...)
			t.Cleanup(func() { command(t, "mdadm", "--stop", dev) })
			command(t, "udevadm", "settle")

			config := fmt.Sprintf(`devices { use_devicesfile = 0 filter = [ "a|^%s$|", "r|.*|" ] }`, dev)
			lvm := func(args ...string) string {
				t.Helper()
				return command(t, append([]string{"lvm", args[0], "--config", config}, args[1:]...)...)
			}
			report := func() string {
				t.Helper()
				return strings.Join(strings.Fields(lvm("pvs", "--noheadings", "--units", "k", "-o", "pe_start,pv_mda_size,pv_pe_count", dev)), " ")
			}
			got := report()
			lvm("vgremove", "-ff", "-y", name)
			lvm("pvremove", "-ff", "-y", dev)
			lvm("pvcreate", "-y", dev)
			lvm("vgcreate", name, dev)
			if want := report(); got != want {
				t.Errorf("start, metadata size and extents: got %s, want pvcreate's %s", got, want)
			}
			lvm("vgremove", "-ff", "-y", name)
		})
	}
}
