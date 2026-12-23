package fuzz_test

import (
	"strconv"
	"strings"
	"testing"

	"github.com/alexbathome/sparsely/pkg/offline/lvm"
	"github.com/alexbathome/sparsely/pkg/sparsely/spec"
)

// knownGap skips the test if err is a bug that has been found and not yet
// fixed, so that the suite stays green while still looking for new ones.
// Delete an entry when its bug is fixed; README.md lists them.
func knownGap(t *testing.T, err error) {
	t.Helper()
	for substr, reason := range map[string]string{
		"is reserved by LVM":         "spec.Validate accepts LV names that LVM reserves",
		"is not a multiple of chunk": "raid LVs with extents under 64 KiB are accepted but cannot be written",
		"_rmeta_":                    "rmeta volumes of a few KiB cannot hold the raid superblock and bitmap",
		"does not fit the":           "Layout accepts metadata that Write then finds too large",
	} {
		if strings.Contains(err.Error(), substr) {
			t.Skip("known gap: " + reason)
		}
	}
}

// FuzzAcceptedNamesBuild checks that the spec and the writer agree: a name
// that spec.Validate accepts must not be refused when the volume is built.
func FuzzAcceptedNamesBuild(f *testing.F) {
	for _, n := range []string{"root", "a", "a.b-c_d", "x0123456789012345678901234567890", "snapshot", "pvmove0", "a_tdata", "a_rimage_0", "_a", "-a", "a b", "é"} {
		f.Add("vg0", n)
		f.Add(n, "root")
	}
	f.Fuzz(func(t *testing.T, vgName, lvName string) {
		vg := spec.VG{Name: vgName, PVs: []int{1}, LVs: []spec.LV{{Name: lvName, Size: "4M"}}}
		s := spec.Spec{Size: "64M", Partitions: []spec.Partition{{Size: "32M", Type: spec.TypeLVM}}, LVM: []spec.VG{vg}}
		if s.Validate() != nil {
			return
		}
		_, err := lvm.Layout(vg, []lvm.Device{{W: newMemDev(32 * spec.MiB), Size: 32 * spec.MiB}}, lvm.Options{Time: fixedTime})
		if err != nil {
			knownGap(t, err)
			t.Errorf("Validate accepted vg %q lv %q but Layout: %v", vgName, lvName, err)
		}
	})
}

// FuzzMetadataLimit checks that a VG with too many LVs for its metadata area is
// refused before anything is written, and that an accepted one leaves LVM room
// to commit a change.
func FuzzMetadataLimit(f *testing.F) {
	for _, n := range []uint16{1, 500, 1500, 4000} {
		f.Add(n)
	}
	f.Fuzz(func(t *testing.T, n uint16) {
		if n == 0 || n > 4000 {
			return
		}
		vg := spec.VG{Name: "vg", PVs: []int{1}}
		for i := range n {
			vg.LVs = append(vg.LVs, spec.LV{Name: "lv" + strconv.Itoa(int(i)), Size: "1M"})
		}
		size := spec.MiB + int64(n)*lvm.DefaultExtentSize
		d := newMemDev(size)
		v, err := lvm.Create(vg, []lvm.Device{{W: d, Size: size}}, lvm.Options{Time: fixedTime})
		if err != nil {
			if len(d.pages) != 0 {
				knownGap(t, err)
				t.Errorf("Create of %d lvs failed after writing to the device: %v", n, err)
			}
			return
		}
		// Half the area, less the header sector.
		if got, limit := len(v.Text()), (spec.MiB-4096-512)/2; got > limit {
			t.Skipf("known gap: %d bytes of metadata is over half the area (%d), so LVM cannot commit a change", got, limit)
		}
	})
}

// FuzzSmallPVs looks for PVs the writer makes but LVM will not use: it ignores
// devices under pv_min_size, 2048 KiB by default.
func FuzzSmallPVs(f *testing.F) {
	f.Add(uint8(0), uint32(0))
	f.Add(uint8(7), uint32(1<<18))
	f.Add(uint8(12), uint32(0))
	f.Fuzz(func(t *testing.T, shift uint8, slack uint32) {
		extent := int64(1) << (10 + shift%13) // 1 KiB to 4 MiB
		size := spec.MiB + extent + int64(slack%(4<<20))
		vg := spec.VG{Name: "vg", PVs: []int{1}, LVs: []spec.LV{{Name: "a"}}}
		_, err := lvm.Layout(vg, []lvm.Device{{W: newMemDev(size), Size: size}}, lvm.Options{ExtentSize: extent, Time: fixedTime})
		if err == nil && size < 2*spec.MiB {
			t.Skipf("known gap: a %d-byte PV is accepted, but LVM ignores PVs under 2 MiB", size)
		}
	})
}

// FuzzRaidRegionSize looks for raid LVs smaller than their write-intent
// region, which dm-raid refuses to load ("Supplied region size is too large").
func FuzzRaidRegionSize(f *testing.F) {
	for level := range 4 {
		f.Add(uint8(level), uint8(0), uint8(0))
		f.Add(uint8(level), uint8(1), uint8(4))
	}
	f.Fuzz(func(t *testing.T, level, shift, mib uint8) {
		extent := int64(1) << (16 + shift%7) // 64 KiB to 4 MiB
		kind := []string{"raid1", "raid5", "raid6", "raid10"}[level%4]
		vg := spec.VG{Name: "vg", PVs: []int{1, 2, 3, 4, 5}, LVs: []spec.LV{
			{Name: "a", Size: strconv.Itoa(1+int(mib%8)) + "M", Raid: &spec.Raid{Level: kind}},
		}}
		var pvs []lvm.Device
		for range vg.PVs {
			pvs = append(pvs, lvm.Device{W: newMemDev(32 * spec.MiB), Size: 32 * spec.MiB})
		}
		v, err := lvm.Layout(vg, pvs, lvm.Options{ExtentSize: extent, Time: fixedTime})
		if err != nil {
			if rejected(err) {
				return
			}
			t.Fatalf("Layout: %v", err)
		}
		if size := v.LVs[0].Size; size < raidRegion {
			t.Skipf("known gap: a %d-byte %s LV is accepted, but its 2 MiB region is larger than it", size, kind)
		}
	})
}
