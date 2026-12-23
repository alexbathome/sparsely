package fuzz_test

import (
	"bytes"
	"io"
	"math/rand/v2"
	"strconv"
	"testing"

	"github.com/alexbathome/sparsely/pkg/offline/lvm"
	"github.com/alexbathome/sparsely/pkg/sparsely/spec"
)

const (
	raidStripe = 1 << stripeShift
	raidRegion = 2 << 20
)

// raidLimits makes VGs small enough to read back whole.
var raidLimits = lvmLimits{minExtentShift: 16, maxExtentShift: 17, maxPVs: 6, maxLVs: 4, maxExtents: 16, minRaidShift: stripeShift}

var raidLevels = map[string]int{"raid0": 0, "raid1": 1, "raid5": 5, "raid6": 6, "raid10": 10}

// imageBytes reads a hidden LV from the PVs that the text says hold it.
func imageBytes(t *testing.T, c vgCase, got textLayout, devs []*memDev, name string) []byte {
	t.Helper()
	var out []byte
	for _, s := range got.lvs[name].segs {
		out = append(out, devs[s.pv].bytes(t, spec.MiB+s.first*c.extent, s.count*c.extent)...)
	}
	return out
}

// FuzzRaidLVWrite writes through raid LVs and checks that they read back and
// that every copy and parity block on the PVs agrees, in LVM's layouts.
func FuzzRaidLVWrite(f *testing.F) {
	seedLVM(f, 300)
	f.Fuzz(func(t *testing.T, data []byte, seed uint64) {
		s := &source{data}
		c := genVG(s, raidLimits)
		v, devs := layout(t, c, seed)
		if v == nil {
			return
		}
		r := rand.New(rand.NewPCG(seed, 0))
		want := map[string][]byte{}
		for i, lv := range v.LVs {
			if c.vg.LVs[i].Raid == nil {
				continue
			}
			w := lv.WriterAt()
			b := make([]byte, lv.Size)
			for range 6 {
				off := int64(s.intn(int(lv.Size)))
				p := make([]byte, min(int64(1+s.intn(3*raidStripe)), lv.Size-off))
				if s.bool() {
					for j := range p {
						p[j] = byte(r.Uint32())
					}
				}
				if n, err := w.WriteAt(p, off); n != len(p) || err != nil {
					t.Fatalf("%s: WriteAt(%d bytes, %d): got %d, %v (%v)", lv.Name, len(p), off, n, err, c)
				}
				copy(b[off:], p)
			}
			if _, err := w.WriteAt([]byte{1, 2}, lv.Size-1); err == nil {
				t.Errorf("%s: write past the end succeeded", lv.Name)
			}
			ra, ok := w.(io.ReaderAt)
			if !ok {
				t.Fatalf("%s: raid writer cannot be read", lv.Name)
			}
			back := make([]byte, lv.Size)
			if _, err := ra.ReadAt(back, 0); err != nil {
				t.Fatalf("%s: ReadAt: %v", lv.Name, err)
			}
			if !bytes.Equal(back, b) {
				t.Fatalf("%s: does not read back what was written (%v)", lv.Name, c)
			}
			want[lv.Name] = b
		}
		// Check the PVs after every LV is written, so that one LV writing
		// over another is caught.
		got := readLayout(t, v)
		for name, b := range want {
			var members [][]byte
			for _, img := range got.lvs[name].images {
				members = append(members, imageBytes(t, c, got, devs, img))
			}
			level := raidLevels[got.lvs[name].kind]
			checkRedundancy(t, level, level == 6, raidStripe, members, b)
		}
	})
}

// FuzzRaidMetadata decodes the dm-raid superblock and write-intent bitmap at
// the start of every rmeta volume.
func FuzzRaidMetadata(f *testing.F) {
	seedLVM(f, 300)
	f.Fuzz(func(t *testing.T, data []byte, seed uint64) {
		c := genVG(&source{data}, raidLimits)
		v, devs := layout(t, c, seed)
		if v == nil {
			return
		}
		got := readLayout(t, v)
		for _, lv := range v.LVs {
			text := got.lvs[lv.Name]
			for i, name := range text.meta {
				m := imageBytes(t, c, got, devs, name)
				level := raidLevels[text.kind]
				if le.Uint32(m) != 0x64526d44 {
					t.Fatalf("%s: bad dm-raid magic %#x", name, le.Uint32(m))
				}
				image := got.lvs[text.images[i]].extents * c.extent
				for field, pair := range map[string][2]uint64{
					"num_devices":    {uint64(le.Uint32(m[8:])), uint64(len(text.images))},
					"array_position": {uint64(le.Uint32(m[12:])), uint64(i)},
					"failed_devices": {le.Uint64(m[24:]), 0},
					"resync_offset":  {le.Uint64(m[40:]), ^uint64(0)},
					"level":          {uint64(le.Uint32(m[48:])), uint64(level)},
					"array_sectors":  {le.Uint64(m[88:]), uint64(lv.Size / 512)},
					"sectors":        {le.Uint64(m[112:]), uint64(image / 512)},
				} {
					if pair[0] != pair[1] {
						t.Errorf("%s %s: got %d, want %d (%v)", name, field, pair[0], pair[1], c)
					}
				}
				bm := m[4096:]
				if string(bm[:4]) != "bitm" {
					t.Fatalf("%s: bad bitmap magic %q", name, bm[:4])
				}
				sync := image
				if level == 1 || level == 10 {
					sync = lv.Size
				}
				if size, chunk := le.Uint64(bm[40:]), le.Uint32(bm[52:]); size != uint64(sync/512) || chunk != raidRegion {
					t.Errorf("%s bitmap: got %d sectors in %d-byte regions, want %d (%v)", name, size, chunk, sync/512, c)
				}
				// Every region must be clean, or the kernel resyncs it.
				for bit := range (sync + raidRegion - 1) / raidRegion {
					if bm[256+bit/8]&(1<<(bit%8)) != 0 {
						t.Fatalf("%s: region %d is dirty (%v)", name, bit, c)
					}
				}
			}
		}
	})
}

// FuzzRaidSmallExtents checks that with extents smaller than a raid stripe the
// writer either refuses the LV or produces one that can be written.
func FuzzRaidSmallExtents(f *testing.F) {
	for shift := range 7 {
		f.Add(uint8(shift), uint8(0), uint8(1))
		f.Add(uint8(shift), uint8(2), uint8(3))
	}
	f.Fuzz(func(t *testing.T, shift, level, mib uint8) {
		extent := int64(1) << (10 + shift%7) // 1 KiB to 64 KiB
		kind := []string{"raid0", "raid1", "raid5", "raid6", "raid10"}[level%5]
		vg := spec.VG{Name: "vg", PVs: []int{1, 2, 3, 4, 5}, LVs: []spec.LV{
			{Name: "a", Size: strconv.Itoa(1+int(mib%8)) + "M", Raid: &spec.Raid{Level: kind}},
		}}
		var pvs []lvm.Device
		for range vg.PVs {
			pvs = append(pvs, lvm.Device{W: newMemDev(16 * spec.MiB), Size: 16 * spec.MiB})
		}
		v, err := lvm.Layout(vg, pvs, lvm.Options{ExtentSize: extent, Time: fixedTime})
		if err != nil {
			if rejected(err) {
				return
			}
			t.Fatalf("Layout: %v", err)
		}
		if err := v.Write(); err != nil {
			knownGap(t, err)
			t.Fatalf("Layout accepted %s with %d-byte extents but Write failed: %v", kind, extent, err)
		}
		lv := v.LVs[0]
		if _, err := lv.WriterAt().WriteAt([]byte("x"), lv.Size-1); err != nil {
			knownGap(t, err)
			t.Fatalf("%s with %d-byte extents cannot be written: %v", kind, extent, err)
		}
	})
}
