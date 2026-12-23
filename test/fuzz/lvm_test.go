package fuzz_test

import (
	"bytes"
	"math/big"
	"strconv"
	"strings"
	"testing"

	"github.com/alexbathome/sparsely/pkg/offline/lvm"
	"github.com/alexbathome/sparsely/pkg/sparsely/spec"
)

func FuzzExtentsFor(f *testing.F) {
	f.Add(int64(100<<20), uint8(0), uint8(22), int64(2559), int64(2559))
	f.Add(int64(0), uint8(50), uint8(22), int64(2559), int64(51))
	f.Add(int64(1<<20), uint8(1), uint8(10), int64(100), int64(0))
	f.Fuzz(func(t *testing.T, size int64, pct, shift uint8, total, free int64) {
		// The ranges a validated spec can reach: at most MaxDiskSize, in
		// extents of at least 1 KiB.
		const maxExtents = spec.MaxDiskSize / 1024
		if size < 0 || size > spec.MaxDiskSize || total < 0 || total > maxExtents || free < 0 || free > total {
			return
		}
		es := int64(1) << (10 + shift%21)
		var want big.Int
		sz := spec.LVSize{Bytes: size}
		switch p := int64(pct % 101); {
		case p == 0:
			want.Div(big.NewInt(size+es-1), big.NewInt(es))
		default:
			base, kind := total, "%VG"
			if pct > 127 {
				base, kind = free, "%FREE"
			}
			sz = spec.LVSize{Extents: strconv.FormatInt(p, 10) + kind}
			want.Div(new(big.Int).Mul(big.NewInt(p), big.NewInt(base)), big.NewInt(100))
		}
		got, err := lvm.ExtentsFor(sz, es, total, free)
		if (err != nil) != (want.Sign() == 0) {
			t.Fatalf("ExtentsFor(%+v, %d, %d, %d): got %d, %v; want %v", sz, es, total, free, got, err, &want)
		}
		if err == nil && got != want.Int64() {
			t.Errorf("ExtentsFor(%+v, %d, %d, %d): got %d, want %v", sz, es, total, free, got, &want)
		}
	})
}

// seedLVM adds the smallest case and n random ones.
func seedLVM(f *testing.F, n int) {
	f.Add([]byte{}, uint64(1))
	for i, data := range randomInputs(n) {
		f.Add(data, uint64(i))
	}
}

// layout runs lvm.Create over in-memory PVs. It returns a nil VG when the
// writer rejects the case for one of the reasons a valid spec allows.
func layout(t *testing.T, c vgCase, seed uint64) (*lvm.VG, []*memDev) {
	t.Helper()
	if err := c.spec().Validate(); err != nil {
		t.Fatalf("generator made an invalid spec (%v): %v", c, err)
	}
	var devs []*memDev
	var pvs []lvm.Device
	for _, size := range c.pvs {
		d := newMemDev(size)
		devs = append(devs, d)
		pvs = append(pvs, lvm.Device{W: d, Size: size})
	}
	v, err := lvm.Create(c.vg, pvs, lvm.Options{ExtentSize: c.extent, Seed: &seed, Time: fixedTime})
	if err != nil {
		if rejected(err) {
			return nil, nil
		}
		t.Fatalf("Create (%v): %v", c, err)
	}
	return v, devs
}

// rejected reports whether err is a refusal a valid spec can meet: it does not
// fit, or it asks for something the writer documents as unsupported.
func rejected(err error) bool {
	for _, ok := range []string{
		"insufficient free space",
		"with no extents",
		"needs at least",
		"raid10 supports only 1 mirror",
	} {
		if strings.Contains(err.Error(), ok) {
			return true
		}
	}
	return false
}

// textLayout is the allocation as the on-disk text describes it.
type textLayout struct {
	lvs   map[string]*textLV
	order []string // as written
}

type textLV struct {
	kind    string // "striped" for linear LVs, else the raid type
	extents int64
	segs    []textSeg // linear LVs only
	images  []string  // raid LVs only
	meta    []string  // raid LVs other than raid0
}

type textSeg struct {
	start, count, first int64
	pv                  int
}

// readLayout reads every LV, hidden ones included, out of the VG text.
func readLayout(t *testing.T, v *lvm.VG) textLayout {
	t.Helper()
	root := parseLVMText(t, strings.TrimRight(string(v.Text()), "\x00"))
	lvs := root.child(t, v.Name, "logical_volumes")
	out := textLayout{lvs: map[string]*textLV{}, order: lvs.order}
	for _, name := range lvs.order {
		s := lvs.child(t, name)
		lv := &textLV{}
		for i := range s.int(t, "segment_count") {
			seg := s.child(t, "segment"+strconv.FormatInt(i+1, 10))
			lv.kind = seg.values["type"]
			n := seg.int(t, "extent_count")
			lv.extents += n
			if lv.kind == "striped" {
				pv, first := seg.stripe(t)
				index, err := strconv.Atoi(strings.TrimPrefix(pv, "pv"))
				if err != nil || index < 0 || index >= len(v.PVs) {
					t.Fatalf("%s: unknown pv %q", name, pv)
				}
				lv.segs = append(lv.segs, textSeg{start: seg.int(t, "start_extent"), count: n, first: first, pv: index})
				continue
			}
			list := seg.values["raids"]
			if lv.kind == "raid0" {
				list = seg.values["raid0_lvs"]
			}
			names := strings.FieldsFunc(list, func(r rune) bool { return strings.ContainsRune(`[]", `, r) })
			for j, n := range names {
				if lv.kind != "raid0" && j%2 == 0 {
					lv.meta = append(lv.meta, n)
				} else {
					lv.images = append(lv.images, n)
				}
			}
		}
		out.lvs[name] = lv
	}
	return out
}

// pvOf returns the PV holding a hidden image or metadata LV.
func (l textLayout) pvOf(t *testing.T, name string) int {
	t.Helper()
	lv := l.lvs[name]
	if lv == nil || len(lv.segs) != 1 {
		t.Fatalf("raid sub-LV %q is missing or not in one piece", name)
	}
	return lv.segs[0].pv
}

// FuzzLayout checks the sizing and placement rules of a volume group.
func FuzzLayout(f *testing.F) {
	seedLVM(f, 500)
	f.Fuzz(func(t *testing.T, data []byte, seed uint64) {
		c := genVG(&source{data}, defaultLimits)
		v, _ := layout(t, c, seed)
		if v == nil {
			return
		}
		var total int64
		for i, pv := range v.PVs {
			if want := (c.pvs[i] - spec.MiB) / c.extent; pv.Extents != want {
				t.Errorf("pv%d: got %d extents, want %d (%v)", i, pv.Extents, want, c)
			}
			total += pv.Extents
		}
		got := readLayout(t, v)

		// No extent is allocated twice, and segments are contiguous.
		used := make([]map[int64]string, len(v.PVs))
		for i := range used {
			used[i] = map[int64]string{}
		}
		var allocated int64
		for _, name := range got.order {
			var at int64
			for _, s := range got.lvs[name].segs {
				if s.start != at || s.count <= 0 || s.first < 0 || s.first+s.count > v.PVs[s.pv].Extents {
					t.Fatalf("%s: malformed segment %+v (%v)", name, s, c)
				}
				for e := s.first; e < s.first+s.count; e++ {
					if other, ok := used[s.pv][e]; ok {
						t.Fatalf("extent %d of pv%d belongs to both %s and %s (%v)", e, s.pv, other, name, c)
					}
					used[s.pv][e] = name
				}
				at += s.count
				allocated += s.count
			}
		}

		free := total
		grew := false
		for i, s := range c.vg.LVs {
			lv, text := v.LVs[i], got.lvs[s.Name]
			if text == nil || text.extents != lv.Extents || lv.Size != lv.Extents*c.extent {
				t.Fatalf("%s: %d extents, %d bytes, text %+v (%v)", s.Name, lv.Extents, lv.Size, text, c)
			}
			sz, err := spec.ParseLVSize(s.Size)
			if err != nil {
				t.Fatal(err)
			}
			// minimum is what the spec asks for before growing.
			var minimum int64
			if sz.Extents == "" {
				minimum = (sz.Bytes + c.extent - 1) / c.extent
			} else {
				pct, kind, _ := strings.Cut(sz.Extents, "%")
				p, err := strconv.ParseInt(pct, 10, 64)
				if err != nil {
					t.Fatal(err)
				}
				base := total
				if kind == "FREE" {
					base = free
				}
				minimum = p * base / 100
			}
			if s.Raid == nil {
				want := minimum
				if s.Grow {
					grew = true // checked through the free space below
					if lv.Extents < want {
						t.Errorf("%s: got %d extents, want at least %d (%v)", s.Name, lv.Extents, want, c)
					}
				} else if lv.Extents != want {
					t.Errorf("%s: got %d extents, want %d (%v)", s.Name, lv.Extents, want, c)
				}
				free -= want
				continue
			}
			free -= checkRaidShape(t, c, got, s, lv.Extents, sz, minimum)
		}
		if grew && allocated != total {
			t.Errorf("a growing lv left %d extents free (%v)", total-allocated, c)
		}
	})
}

// checkRaidShape checks the images of a raid LV and returns how many extents
// they and their metadata use.
func checkRaidShape(t *testing.T, c vgCase, got textLayout, s spec.LV, extents int64, sz spec.LVSize, minimum int64) int64 {
	t.Helper()
	stripes, mirrors, err := s.Raid.Resolve(len(c.pvs))
	if err != nil {
		t.Fatal(err)
	}
	images := map[string]int{"raid0": stripes, "raid1": mirrors + 1, "raid5": stripes + 1, "raid6": stripes + 2, "raid10": stripes * 2}[s.Raid.Level]
	data := int64(stripes)
	if s.Raid.Level == "raid1" {
		data = 1
	}
	lv := got.lvs[s.Name]
	metas := images
	if s.Raid.Level == "raid0" {
		metas = 0
	}
	if lv.kind != s.Raid.Level || len(lv.images) != images || len(lv.meta) != metas {
		t.Fatalf("%s: got %s with %d images and %d metadata LVs, want %d images (%v)", s.Name, lv.kind, len(lv.images), len(lv.meta), images, c)
	}
	// An absolute size is rounded up to whole stripes, no further.
	if sz.Extents == "" && (extents < minimum || extents >= minimum+data) {
		t.Errorf("%s: got %d extents for %d in %d stripes (%v)", s.Name, extents, minimum, data, c)
	}
	var total int64
	seen := map[int]bool{}
	for i, img := range lv.images {
		pv := got.pvOf(t, img)
		if seen[pv] {
			t.Errorf("%s: two images on pv%d (%v)", s.Name, pv, c)
		}
		seen[pv] = true
		if got.lvs[img].extents*data != extents {
			t.Errorf("%s: image %d has %d extents, lv has %d in %d stripes (%v)", s.Name, i, got.lvs[img].extents, extents, data, c)
		}
		total += got.lvs[img].extents
		if metas > 0 {
			if m := got.pvOf(t, lv.meta[i]); m != pv {
				t.Errorf("%s: image %d is on pv%d but its metadata on pv%d (%v)", s.Name, i, pv, m, c)
			}
			total += got.lvs[lv.meta[i]].extents
		}
	}
	return total
}

// FuzzMetadata decodes what was written to each PV, from the label down to the
// text, and checks it against the returned layout.
func FuzzMetadata(f *testing.F) {
	seedLVM(f, 500)
	f.Fuzz(func(t *testing.T, data []byte, seed uint64) {
		c := genVG(&source{data}, defaultLimits)
		v, devs := layout(t, c, seed)
		if v == nil {
			return
		}
		for i, d := range devs {
			head := d.bytes(t, 0, spec.MiB)
			label := head[512:1024]
			if string(label[:8]) != "LABELONE" || le.Uint64(label[8:]) != 1 || string(label[24:32]) != "LVM2 001" {
				t.Fatalf("pv%d: bad label header %q", i, label[:32])
			}
			if got, want := le.Uint32(label[16:]), lvmCRC(label[20:]); got != want {
				t.Errorf("pv%d label crc: got %#x, want %#x", i, got, want)
			}
			ph := label[le.Uint32(label[20:]):]
			if got := string(ph[:32]); got != v.PVs[i].UUID {
				t.Errorf("pv%d uuid: got %q, want %q", i, got, v.PVs[i].UUID)
			}
			if got, want := le.Uint64(ph[32:]), uint64(c.pvs[i]/512*512); got != want {
				t.Errorf("pv%d device size: got %d, want %d", i, got, want)
			}
			// The data area list, then the metadata area list.
			if start, mda, size := le.Uint64(ph[40:]), le.Uint64(ph[72:]), le.Uint64(ph[80:]); start != spec.MiB || mda != 4096 || size != spec.MiB-4096 {
				t.Errorf("pv%d areas: got data %d, mda %d+%d", i, start, mda, size)
			}

			mda := head[4096:]
			if got, want := le.Uint32(mda), lvmCRC(mda[4:512]); got != want {
				t.Errorf("pv%d mda header crc: got %#x, want %#x", i, got, want)
			}
			off, size := le.Uint64(mda[40:]), le.Uint64(mda[48:])
			// LVM commits by writing a second copy beside the first, so a
			// text over half the area could never be changed.
			if size == 0 || off < 512 || size > uint64(len(mda)-512)/2 || off+size > uint64(len(mda)) {
				t.Fatalf("pv%d: text of %d bytes at %d does not fit the metadata area", i, size, off)
			}
			text := mda[off : off+size]
			if got, want := le.Uint32(mda[56:]), lvmCRC(text); got != want {
				t.Errorf("pv%d text crc: got %#x, want %#x", i, got, want)
			}
			if !bytes.Equal(text, v.Text()) {
				t.Errorf("pv%d: text on disk differs from Text()", i)
			}
		}
		checkText(t, v, c)
	})
}

func checkText(t *testing.T, v *lvm.VG, c vgCase) {
	t.Helper()
	text := v.Text()
	if len(text) == 0 || text[len(text)-1] != 0 || bytes.IndexByte(text, 0) != len(text)-1 {
		t.Fatal("text must end in its only NUL")
	}
	root := parseLVMText(t, string(text[:len(text)-1]))
	vg := root.child(t, v.Name)
	if got := vg.int(t, "extent_size"); got != c.extent/512 {
		t.Errorf("extent_size: got %d, want %d sectors", got, c.extent/512)
	}
	ids := map[string]bool{vg.values["id"]: true}
	unique := func(id string) {
		if len(id) != 38 || ids[id] {
			t.Errorf("uuid %q is malformed or repeated", id)
		}
		ids[id] = true
	}
	pvs := vg.child(t, "physical_volumes")
	if len(pvs.order) != len(v.PVs) {
		t.Fatalf("got %d physical volumes, want %d", len(pvs.order), len(v.PVs))
	}
	for _, pv := range v.PVs {
		s := pvs.child(t, pv.Name)
		unique(s.values["id"])
		if s.values["id"] != lvm.FormatUUID(pv.UUID) || s.int(t, "pe_count") != pv.Extents ||
			s.int(t, "pe_start") != pv.Start/512 || s.int(t, "dev_size") != pv.Size/512 {
			t.Errorf("%s: text %v does not match %+v", pv.Name, s.values, pv)
		}
	}
	lvs := vg.child(t, "logical_volumes")
	for _, name := range lvs.order {
		unique(lvs.child(t, name).values["id"])
	}
	var visible []string
	for _, name := range lvs.order {
		if strings.Contains(lvs.child(t, name).values["status"], "VISIBLE") {
			visible = append(visible, name)
		}
	}
	if len(visible) != len(v.LVs) {
		t.Fatalf("got visible LVs %q, want %d of them", visible, len(v.LVs))
	}
	for i, lv := range v.LVs {
		if visible[i] != lv.Name {
			t.Fatalf("lv %d: got %q, want %q", i, visible[i], lv.Name)
		}
		if len(lv.Segments) == 0 {
			continue // raid: FuzzLayout and FuzzRaidMetadata cover these
		}
		s := lvs.child(t, lv.Name)
		if got := s.int(t, "segment_count"); got != int64(len(lv.Segments)) || len(s.order) != len(lv.Segments) {
			t.Fatalf("%s: segment_count %d, %d sections, want %d", lv.Name, got, len(s.order), len(lv.Segments))
		}
		for j, seg := range lv.Segments {
			sec := s.child(t, "segment"+strconv.Itoa(j+1))
			pv, first := sec.stripe(t)
			if sec.int(t, "start_extent") != seg.LVOffset/c.extent || sec.int(t, "extent_count") != seg.Length/c.extent ||
				pv != seg.PV.Name || first != (seg.PVOffset-seg.PV.Start)/c.extent {
				t.Errorf("%s segment %d: text %v does not match %+v", lv.Name, j+1, sec.values, seg)
			}
		}
	}
}

// FuzzLVWrite writes through LV writers and checks the bytes land where the
// segments say, nowhere else, and past-the-end writes fail.
func FuzzLVWrite(f *testing.F) {
	seedLVM(f, 200)
	f.Fuzz(func(t *testing.T, data []byte, seed uint64) {
		s := &source{data}
		lim := lvmLimits{minExtentShift: 10, maxExtentShift: 16, maxPVs: 4, maxLVs: 6, maxExtents: 16}
		c := genVG(s, lim) // no raid: see FuzzRaidLVWrite
		v, devs := layout(t, c, seed)
		if v == nil {
			return
		}
		index := map[*lvm.PV]int{}
		want := make([][]byte, len(devs))
		for i, d := range devs {
			index[v.PVs[i]] = i
			want[i] = d.bytes(t, 0, d.size)
		}
		for n := range 12 {
			lv := v.LVs[s.intn(len(v.LVs))]
			off := int64(s.intn(int(lv.Size)))
			// Aim at segment boundaries half the time.
			if s.bool() {
				off = max(0, lv.Segments[s.intn(len(lv.Segments))].LVOffset-int64(s.intn(64)))
			}
			p := bytes.Repeat([]byte{byte(n + 1)}, 1+s.intn(3*int(c.extent)))
			got, err := lv.WriterAt().WriteAt(p, off)
			fits := int64(len(p)) <= lv.Size-off
			if (err == nil) != fits || got != int(min(int64(len(p)), lv.Size-off)) {
				t.Fatalf("%s: write of %d at %d in %d bytes: got %d, %v", lv.Name, len(p), off, lv.Size, got, err)
			}
			for _, seg := range lv.Segments {
				lo, hi := max(off, seg.LVOffset), min(off+int64(len(p)), seg.LVOffset+seg.Length)
				if lo < hi {
					copy(want[index[seg.PV]][seg.PVOffset+lo-seg.LVOffset:], p[lo-off:hi-off])
				}
			}
		}
		for i, d := range devs {
			if !bytes.Equal(d.bytes(t, 0, d.size), want[i]) {
				t.Errorf("pv%d differs from what the segments predict (%v)", i, c)
			}
		}
	})
}
