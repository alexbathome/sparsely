package lvm

import (
	"bytes"
	"testing"

	"github.com/alexbathome/sparsely/pkg/sparsely/spec"
)

// TestRaidSizes expects the sizes lvcreate 2.03.31 gave on PVs of 25 extents.
func TestRaidSizes(t *testing.T) {
	tests := []struct {
		name, level, size    string
		pvs, stripes, images int
		want                 int64
	}{
		{"raid1 all", "raid1", "100%FREE", 2, 0, 2, 24},
		{"raid1 half", "raid1", "50%VG", 2, 0, 2, 12},
		{"raid1 third", "raid1", "33%VG", 2, 0, 2, 8},
		{"raid5 all", "raid5", "100%VG", 3, 2, 3, 48},
		{"raid5 half", "raid5", "50%VG", 3, 2, 3, 38},
		{"raid5 bytes", "raid5", "20M", 3, 2, 3, 6},
		{"raid0 all", "raid0", "100%FREE", 3, 3, 3, 75},
		{"raid0 half", "raid0", "50%FREE", 3, 3, 3, 39},
		{"raid6 all", "raid6", "100%FREE", 5, 3, 5, 72},
		{"raid6 half", "raid6", "50%VG", 5, 3, 5, 63},
		{"raid10 all", "raid10", "100%FREE", 4, 2, 4, 48},
		{"raid10 half", "raid10", "50%VG", 4, 2, 4, 26},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			vg := spec.VG{Name: "lab", PVs: make([]int, tt.pvs), LVs: []spec.LV{
				{Name: "a", Size: tt.size, Raid: &spec.Raid{Level: tt.level, Stripes: tt.stripes}},
			}}
			var pvs []Device
			for range tt.pvs {
				pvs = append(pvs, Device{W: newSparse(), Size: 101 * spec.MiB})
			}
			v, err := Create(vg, pvs, Options{Time: fixedTime, Seed: u64(1)})
			if err != nil {
				t.Fatal(err)
			}
			lv := v.LV("a")
			if lv.Extents != tt.want {
				t.Errorf("Extents = %d, want %d", lv.Extents, tt.want)
			}
			if got := len(lv.raid.images); got != tt.images {
				t.Errorf("images = %d, want %d", got, tt.images)
			}
			want := bytes.Repeat([]byte("sparsely"), 1<<15)
			if _, err := lv.WriterAt().WriteAt(want, lv.Size-int64(len(want))); err != nil {
				t.Fatal(err)
			}
			a, err := lv.array()
			if err != nil {
				t.Fatal(err)
			}
			if a.Size() != lv.Size {
				t.Errorf("array is %d bytes, lv %d", a.Size(), lv.Size)
			}
			got := make([]byte, len(want))
			if _, err := a.ReadAt(got, lv.Size-int64(len(got))); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, want) {
				t.Error("read back differs")
			}
		})
	}
}
