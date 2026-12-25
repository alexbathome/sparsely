package build

import (
	"fmt"
	"strings"
	"testing"

	"github.com/alexbathome/sparsely/pkg/offline/lvm"
	"github.com/alexbathome/sparsely/pkg/offline/md"
	"github.com/alexbathome/sparsely/pkg/sparsely/spec"
)

// alignCases are where pvcreate (LVM 2.03) starts the extents of a PV on an md
// array with 512 KiB chunks, in KiB. TestPVStartMatchesPvcreate measures them.
var alignCases = []struct {
	level, members int
	start          int64
}{
	{0, 2, 1024}, {0, 3, 1536}, {0, 4, 2048}, {0, 5, 2560},
	{1, 2, 1024},
	{4, 4, 1536},
	{5, 3, 1024}, {5, 4, 1536}, {5, 6, 2560},
	{6, 4, 1024}, {6, 5, 1536},
	{10, 2, 1024}, {10, 3, 1536}, {10, 4, 1024}, {10, 5, 2560}, {10, 6, 1536},
}

// alignSpec is a VG called name on an array of members of mib MiB each.
func alignSpec(t *testing.T, name string, level, members, mib int) spec.Spec {
	t.Helper()
	var parts strings.Builder
	var devices []string
	for i := range members {
		fmt.Fprintf(&parts, "  - {size: %dM, type: raid}\n", mib)
		devices = append(devices, fmt.Sprint(i+1))
	}
	return parse(t, fmt.Sprintf("size: 1G\npartitions:\n%smd: [{name: a, level: %d, devices: [%s]}]\nlvm: [{name: %s, md_pvs: [a], lvs: [{name: x}]}]\n",
		&parts, level, strings.Join(devices, ", "), name))
}

func TestPVStart(t *testing.T) {
	for _, tt := range alignCases {
		t.Run(fmt.Sprintf("raid%d_%d", tt.level, tt.members), func(t *testing.T) {
			s := alignSpec(t, "vg", tt.level, tt.members, 101)
			f := newImage(t)
			if err := Image(f, s); err != nil {
				t.Fatal(err)
			}
			var members []md.OpenMember
			for i := range tt.members {
				p := section{f: f, start: int64(1+101*i) * spec.MiB, size: 101 * spec.MiB}
				m, err := md.Examine(p)
				if err != nil {
					t.Fatal(err)
				}
				members = append(members, md.OpenMember{Member: m, RW: p})
			}
			a, err := md.Open(members)
			if err != nil {
				t.Fatal(err)
			}
			pv, err := lvm.Examine(a)
			if err != nil {
				t.Fatal(err)
			}
			vgs, err := lvm.Open([]lvm.Found{pv})
			if err != nil {
				t.Fatal(err)
			}
			got := vgs[0].PVs[0]
			if got.Start != tt.start*1024 {
				t.Errorf("first extent: got %d KiB, want %d", got.Start/1024, tt.start)
			}
			if want := (a.Size() - tt.start*1024) / lvm.DefaultExtentSize; got.Extents != want {
				t.Errorf("extents: got %d, want %d", got.Extents, want)
			}
		})
	}
}
