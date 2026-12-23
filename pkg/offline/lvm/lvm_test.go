package lvm

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/alexbathome/sparsely/pkg/offline/md"
	"github.com/alexbathome/sparsely/pkg/sparsely/spec"
)

// sparseDev is an in-memory device that only stores what was written.
type sparseDev struct {
	chunks map[int64][]byte // keyed by write offset, in write order below
	order  []int64
}

func newSparse() *sparseDev { return &sparseDev{chunks: map[int64][]byte{}} }

func (d *sparseDev) WriteAt(p []byte, off int64) (int, error) {
	if _, ok := d.chunks[off]; !ok {
		d.order = append(d.order, off)
	}
	d.chunks[off] = bytes.Clone(p)
	return len(p), nil
}

// read materialises [off, off+n), later writes winning.
func (d *sparseDev) read(off, n int64) []byte {
	out := make([]byte, n)
	for _, o := range d.order {
		c := d.chunks[o]
		lo, hi := max(o, off), min(o+int64(len(c)), off+n)
		if lo < hi {
			copy(out[lo-off:], c[lo-o:hi-o])
		}
	}
	return out
}

func (d *sparseDev) ReadAt(p []byte, off int64) (int, error) {
	copy(p, d.read(off, int64(len(p))))
	return len(p), nil
}

func u64(seed uint64) *uint64 { return &seed }

var fixedTime = time.Date(2026, 12, 13, 11, 10, 52, 0, time.UTC)

func vgSpec(lvs ...spec.LV) spec.VG {
	return spec.VG{Name: "lab", PVs: []int{1}, LVs: lvs}
}

func mustCreate(t *testing.T, vg spec.VG, sizes []int64, opt Options) (*VG, []*sparseDev) {
	t.Helper()
	var devs []*sparseDev
	var pvs []Device
	for _, s := range sizes {
		d := newSparse()
		devs = append(devs, d)
		pvs = append(pvs, Device{W: d, Size: s})
	}
	vg.PVs = make([]int, len(sizes))
	if opt.Time.IsZero() {
		opt.Time = fixedTime
	}
	v, err := Create(vg, pvs, opt)
	if err != nil {
		t.Fatal(err)
	}
	return v, devs
}

func TestChecksumKnownValue(t *testing.T) {
	// 0xf597a6cf is the initial value, so an empty input returns it.
	if got := checksum(nil); got != crcInit {
		t.Errorf("checksum(nil) = %#x, want %#x", got, crcInit)
	}
}

func TestUUID(t *testing.T) {
	a, b := newIDSource(u64(7)), newIDSource(u64(7))
	seen := map[string]bool{}
	for range 1000 {
		x, y := a.next(), b.next()
		if x != y {
			t.Fatalf("same seed gave %q and %q", x, y)
		}
		if seen[x] {
			t.Fatalf("duplicate %q", x)
		}
		seen[x] = true
		if err := checkID(x); err != nil {
			t.Fatal(err)
		}
	}
	if got := FormatUUID("3btF2SocubkPJFYutKdljte6yCfL0dwP"); got != "3btF2S-ocub-kPJF-YutK-dljt-e6yC-fL0dwP" {
		t.Errorf("FormatUUID = %q", got)
	}
	if x, y := newIDSource(u64(1)).next(), newIDSource(u64(2)).next(); x == y {
		t.Error("different seeds gave the same uuid")
	}
	if x, y := newIDSource(nil).next(), newIDSource(nil).next(); x == y {
		t.Error("unseeded sources agree")
	}
}

func TestExtentsFor(t *testing.T) {
	const es = 4 * spec.MiB
	tests := []struct {
		name        string
		size        spec.LVSize
		total, free int64
		want        int64
		wantErr     bool
	}{
		{name: "exact", size: spec.LVSize{Bytes: 100 * spec.MiB}, want: 25},
		{name: "rounds up 1M", size: spec.LVSize{Bytes: 1 * spec.MiB}, want: 1},
		{name: "rounds up 5M", size: spec.LVSize{Bytes: 5 * spec.MiB}, want: 2},
		{name: "rounds up 4M+1M", size: spec.LVSize{Bytes: 9 * spec.MiB}, want: 3},
		{name: "50%VG rounds down", size: spec.LVSize{Extents: "50%VG"}, total: 2559, free: 2559, want: 1279},
		{name: "33%VG", size: spec.LVSize{Extents: "33%VG"}, total: 100, free: 100, want: 33},
		{name: "%VG ignores free", size: spec.LVSize{Extents: "10%VG"}, total: 100, free: 20, want: 10},
		{name: "50%FREE rounds down", size: spec.LVSize{Extents: "50%FREE"}, total: 100, free: 51, want: 25},
		{name: "100%FREE", size: spec.LVSize{Extents: "100%FREE"}, total: 100, free: 37, want: 37},
		{name: "1%FREE is zero", size: spec.LVSize{Extents: "1%FREE"}, total: 100, free: 50, wantErr: true},
		{name: "100%FREE of nothing", size: spec.LVSize{Extents: "100%FREE"}, total: 100, free: 0, wantErr: true},
		{name: "bad form", size: spec.LVSize{Extents: "10%PVS"}, total: 100, free: 100, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ExtentsFor(tt.size, es, tt.total, tt.free)
			if (err != nil) != tt.wantErr || got != tt.want {
				t.Errorf("got %d, %v; want %d, error %v", got, err, tt.want, tt.wantErr)
			}
		})
	}
}

func TestSizeForms(t *testing.T) {
	// 64 MiB PV: 1 MiB of metadata + 15 extents of 4 MiB (and 3 MiB left over).
	pvSize := int64(64 * spec.MiB)
	tests := []struct {
		name string
		lvs  []spec.LV
		want map[string]int64 // extents
		err  string
	}{
		{"bytes", []spec.LV{{Name: "a", Size: "10M"}}, map[string]int64{"a": 3}, ""},
		{"percent vg", []spec.LV{{Name: "a", Size: "50%VG"}}, map[string]int64{"a": 7}, ""},
		{"percent free sequential", []spec.LV{{Name: "a", Size: "50%FREE"}, {Name: "b", Size: "50%FREE"}, {Name: "c"}},
			map[string]int64{"a": 7, "b": 4, "c": 4}, ""},
		{"empty takes rest", []spec.LV{{Name: "a", Size: "8M"}, {Name: "b"}}, map[string]int64{"a": 2, "b": 13}, ""},
		{"grow", []spec.LV{{Name: "a", Size: "8M", Grow: true}, {Name: "b", Size: "4M"}}, map[string]int64{"a": 14, "b": 1}, ""},
		{"vg percent after others", []spec.LV{{Name: "a", Size: "8M"}, {Name: "b", Size: "100%VG"}}, nil, "insufficient free space"},
		{"too big", []spec.LV{{Name: "a", Size: "100M"}}, nil, "insufficient free space"},
		{"raid", []spec.LV{{Name: "a", Size: "8M", Raid: &spec.Raid{Level: "raid1"}}}, nil, "raid LVs (raid1) are not supported"},
		{"reserved", []spec.LV{{Name: "a_tdata", Size: "8M"}}, nil, "reserved"},
		{"duplicate", []spec.LV{{Name: "a", Size: "4M"}, {Name: "a", Size: "4M"}}, nil, "duplicate"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v, err := Layout(vgSpec(tt.lvs...), []Device{{W: newSparse(), Size: pvSize}}, Options{Time: fixedTime})
			if tt.err != "" {
				if err == nil || !strings.Contains(err.Error(), tt.err) {
					t.Fatalf("err = %v, want %q", err, tt.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			for name, ext := range tt.want {
				if got := v.LV(name).Extents; got != ext {
					t.Errorf("%s: %d extents, want %d", name, got, ext)
				}
			}
		})
	}
}

// TestOnMD puts a volume group on an md array and checks that LV data reaches
// both mirrors.
func TestOnMD(t *testing.T) {
	mirrors := []*sparseDev{newSparse(), newSparse()}
	size := int64(64 * spec.MiB)
	array, err := md.Create(spec.MD{Name: "md0", Level: 1, Devices: []int{1, 2}},
		[]md.Device{{RW: mirrors[0], Size: size}, {RW: mirrors[1], Size: size}}, md.Options{Seed: u64(1)})
	if err != nil {
		t.Fatal(err)
	}
	vg := spec.VG{Name: "lab", MDs: []string{"md0"}, LVs: []spec.LV{{Name: "a", Size: "8M"}}}
	v, err := Create(vg, []Device{{W: array, Size: array.Size()}}, Options{Time: fixedTime, Seed: u64(1)})
	if err != nil {
		t.Fatal(err)
	}
	lv := v.LV("a")
	want := []byte("on both mirrors")
	if _, err := lv.WriterAt().WriteAt(want, 0); err != nil {
		t.Fatal(err)
	}
	for i, d := range mirrors {
		got := d.read(md.DataStart+lv.Segments[0].PVOffset, int64(len(want)))
		if !bytes.Equal(got, want) {
			t.Errorf("mirror %d = %q, want %q", i, got, want)
		}
	}
}

func TestSmallPV(t *testing.T) {
	_, err := Layout(vgSpec(spec.LV{Name: "a", Size: "4M"}), []Device{{W: newSparse(), Size: 4 * spec.MiB}}, Options{})
	if err == nil || !strings.Contains(err.Error(), "needs at least") {
		t.Errorf("err = %v", err)
	}
}

// TestSpanningPVs puts two PVs of 6 extents each in one VG, with an LV that
// cannot fit on either alone.
func TestSpanningPVs(t *testing.T) {
	pv := int64(spec.MiB + 6*DefaultExtentSize)
	vg := spec.VG{Name: "lab", PVs: []int{1, 2}, LVs: []spec.LV{
		{Name: "small", Size: "16M"},     // 4 extents: PV0 (first with room)
		{Name: "span", Size: "28M"},      // 7 extents: 2 left on PV0, 5 on PV1
		{Name: "rest", Size: "100%FREE"}, // the last extent
	}}
	var devs []*sparseDev
	var pvs []Device
	for range 2 {
		d := newSparse()
		devs = append(devs, d)
		pvs = append(pvs, Device{W: d, Size: pv})
	}
	v, err := Create(vg, pvs, Options{Time: fixedTime, Seed: u64(1)})
	if err != nil {
		t.Fatal(err)
	}
	es := int64(DefaultExtentSize)
	span := v.LV("span")
	if len(span.Segments) != 2 {
		t.Fatalf("span has %d segments: %+v", len(span.Segments), span.Segments)
	}
	s0, s1 := span.Segments[0], span.Segments[1]
	if s0.PV != v.PVs[0] || s0.PVOffset != DataStart+4*es || s0.Length != 2*es || s0.LVOffset != 0 {
		t.Errorf("segment 0 = %+v", s0)
	}
	if s1.PV != v.PVs[1] || s1.PVOffset != DataStart || s1.Length != 5*es || s1.LVOffset != 2*es {
		t.Errorf("segment 1 = %+v", s1)
	}
	if r := v.LV("rest"); r.Extents != 1 || r.Segments[0].PV != v.PVs[1] || r.Segments[0].PVOffset != DataStart+5*es {
		t.Errorf("rest = %+v", r)
	}

	// Both PVs carry identical, valid metadata.
	for i, d := range devs {
		hdr, text := readMDA(t, d, DataStart-mdaStart)
		if !bytes.Equal(text, v.Text()) {
			t.Errorf("pv%d text differs from the VG's", i)
		}
		if hdr.Start != mdaStart {
			t.Errorf("pv%d mda start %d", i, hdr.Start)
		}
		pvh := readLabel(t, d)
		if string(pvh.PV.UUID[:]) != v.PVs[i].UUID {
			t.Errorf("pv%d uuid %q != %q", i, pvh.PV.UUID[:], v.PVs[i].UUID)
		}
		if !strings.Contains(string(text), fmt.Sprintf("id = %q", FormatUUID(string(pvh.PV.UUID[:])))) {
			t.Errorf("pv%d uuid not in text", i)
		}
	}
	txt := string(v.Text())
	for _, want := range []string{"segment_count = 2", `"pv0", 4`, `"pv1", 0`, "start_extent = 2", "pe_count = 6"} {
		if !strings.Contains(txt, want) {
			t.Errorf("text lacks %q", want)
		}
	}

	// Writing through the LV lands at the exposed offsets.
	w := span.WriterAt()
	if n, err := w.WriteAt([]byte("AAAABBBB"), 2*es-4); err != nil || n != 8 {
		t.Fatalf("WriteAt = %d, %v", n, err)
	}
	if got := devs[0].read(DataStart+6*es-4, 4); string(got) != "AAAA" {
		t.Errorf("end of PV0 segment = %q", got)
	}
	if got := devs[1].read(DataStart, 4); string(got) != "BBBB" {
		t.Errorf("start of PV1 segment = %q", got)
	}
	if _, err := w.WriteAt([]byte("xx"), span.Size-1); err == nil {
		t.Error("write past the end of the LV succeeded")
	}
}

func TestGrowMergesSegments(t *testing.T) {
	v, _ := mustCreate(t, vgSpec(spec.LV{Name: "a", Size: "8M", Grow: true}), []int64{64 * spec.MiB}, Options{Seed: u64(3)})
	a := v.LV("a")
	if a.Extents != 15 || len(a.Segments) != 1 {
		t.Errorf("extents %d, segments %+v", a.Extents, a.Segments)
	}
}

func TestReproducible(t *testing.T) {
	build := func(seed uint64) []byte {
		v, devs := mustCreate(t, vgSpec(spec.LV{Name: "a", Size: "8M"}, spec.LV{Name: "b"}), []int64{64 * spec.MiB}, Options{Seed: u64(seed)})
		return append(devs[0].read(0, DataStart), v.Text()...)
	}
	if !bytes.Equal(build(5), build(5)) {
		t.Error("same seed, different output")
	}
	if bytes.Equal(build(5), build(6)) {
		t.Error("different seeds, same output")
	}
}

func TestMetadataWraps(t *testing.T) {
	d := newSparse()
	vg := vgSpec(spec.LV{Name: "a", Size: "8M"})
	vg.PVs = []int{1}
	v, err := Layout(vg, []Device{{W: d, Size: 64 * spec.MiB}}, Options{Time: fixedTime, Seed: u64(1)})
	if err != nil {
		t.Fatal(err)
	}
	// Put the text so that its last 100 bytes wrap around.
	v.opt.textOffset = DataStart - mdaStart - int64(len(v.text)) + 100
	if err := v.Write(); err != nil {
		t.Fatal(err)
	}
	hdr, text := readMDA(t, d, DataStart-mdaStart)
	if hdr.RawLocns[0].Offset+hdr.RawLocns[0].Size <= hdr.Size {
		t.Fatal("test text did not wrap")
	}
	if !bytes.Equal(text, v.text) {
		t.Error("wrapped text does not read back")
	}
}

// ---- readers that verify what the lvmlearn readers do not ----

func readLabel(t *testing.T, r interface {
	ReadAt([]byte, int64) (int, error)
}) labelSectorContents {
	t.Helper()
	b := make([]byte, SectorSize)
	if _, err := r.ReadAt(b, SectorSize); err != nil {
		t.Fatal(err)
	}
	c, err := parseLabelSector(b)
	if err != nil {
		t.Fatal(err)
	}
	if c.PV.DataAreas[1] != (diskLocn{}) || c.PV.MetadataArea[1] != (diskLocn{}) {
		t.Error("data/metadata area lists are not terminated")
	}
	if c.Ext.Version != 2 || c.Ext.Flags != 1 || c.Ext.Bootloaders[0] != (diskLocn{}) {
		t.Errorf("bad pv header extension %+v", c.Ext)
	}
	return c
}

func readMDA(t *testing.T, r interface {
	ReadAt([]byte, int64) (int, error)
}, size int64) (mdaHeader, []byte) {
	t.Helper()
	b := make([]byte, mdaHeaderLen)
	if _, err := r.ReadAt(b, mdaStart); err != nil {
		t.Fatal(err)
	}
	h, err := parseMDAHeader(b)
	if err != nil {
		t.Fatal(err)
	}
	if h.Size != uint64(size) {
		t.Fatalf("mda size %d, want %d", h.Size, size)
	}
	loc := h.RawLocns[0]
	if h.RawLocns[1] != (rawLocn{}) {
		t.Error("precommit location is not empty")
	}
	text := make([]byte, loc.Size)
	first := min(loc.Size, h.Size-loc.Offset)
	r.ReadAt(text[:first], int64(h.Start+loc.Offset))
	r.ReadAt(text[first:], int64(h.Start+mdaHeaderLen))
	if got := checksum(text); got != loc.Checksum {
		t.Fatalf("text crc %#x, want %#x", got, loc.Checksum)
	}
	if text[len(text)-1] != 0 {
		t.Error("text is not NUL-terminated")
	}
	return h, text
}

// ---- comparison with a real LVM 2.03.31 image ----

func refImage(t *testing.T) *os.File {
	t.Helper()
	path := os.Getenv("LVM_REF_IMG")
	if path == "" {
		home, _ := os.UserHomeDir()
		path = filepath.Join(home, "dev/go/lvmlearn/disk.img")
	}
	f, err := os.Open(path)
	if err != nil {
		t.Skipf("reference image not available: %v", err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}

// refVG recreates, with Create, what LVM 2.03.31 made in disk.img: VG "lab"
// on one 10 GiB PV, LVs "a" and "b" of 100 MiB each.
func refVG(t *testing.T, textOffset int64) (*VG, *sparseDev) {
	t.Helper()
	// Local time of the machine that made the image: UTC+8.
	loc := time.FixedZone("", 8*3600)
	d := newSparse()
	opt := Options{
		Pin: Pin{
			VG:  "BIL08DoiGJ9pskWZ7w7xDggrCf3mZDU2",
			PVs: []string{"3btF2SocubkPJFYutKdljte6yCfL0dwP"},
			LVs: map[string]string{"a": "p5x0PDh6utOz8krWWd1agnW9KT7ZXN81", "b": "ZDtKohBiiSVpP8twzrywPcoCAAt1rKJb"},
			LVTimes: map[string]time.Time{
				"a": time.Unix(1797160249, 0).In(loc),
				"b": time.Unix(1797160252, 0).In(loc),
			},
		},
		Time:        time.Unix(1797160252, 0).In(loc),
		Host:        "lima-default",
		HostInfo:    "Linux lima-default 6.17.0-41-generic #41-Ubuntu SMP PREEMPT_DYNAMIC Sat Jun 20 17:41:03 UTC 2026 aarch64",
		Generator:   "LVM2 version 2.03.31(2) (2025-02-27)",
		Description: "Write from lvcreate -n b -L 100M lab.",
		Seqno:       3,
		textOffset:  textOffset,
	}
	vg := spec.VG{Name: "lab", PVs: []int{1}, LVs: []spec.LV{{Name: "a", Size: "100M"}, {Name: "b", Size: "100M"}}}
	v, err := Create(vg, []Device{{W: d, Size: 10 << 30, Hint: "/dev/loop0"}}, opt)
	if err != nil {
		t.Fatal(err)
	}
	return v, d
}

func TestMatchesLVMText(t *testing.T) {
	ref := refImage(t)
	v, _ := refVG(t, 0)
	// Read the reference text through its own header.
	hdr, want := readMDA(t, ref, DataStart-mdaStart)
	if !bytes.Equal(v.text, want) {
		i := 0
		for i < len(want) && i < len(v.text) && want[i] == v.text[i] {
			i++
		}
		t.Fatalf("text differs from LVM's at byte %d (lens %d, %d):\nours: %q\nLVM:  %q", i, len(v.text), len(want), tail(v.text, i), tail(want, i))
	}
	if hdr.RawLocns[0].Checksum != checksum(v.text) {
		t.Errorf("crc %#x vs reference %#x", checksum(v.text), hdr.RawLocns[0].Checksum)
	}
	// Extents the way LVM placed them.
	if a, b := v.LV("a"), v.LV("b"); a.Segments[0].PVOffset != DataStart || b.Segments[0].PVOffset != DataStart+25*DefaultExtentSize {
		t.Errorf("lv placement %+v %+v", a.Segments, b.Segments)
	}
}

func tail(b []byte, i int) []byte { return b[i:min(len(b), i+80)] }

// diffRanges lists the byte ranges in which a and b differ.
func diffRanges(a, b []byte) [][2]int {
	var out [][2]int
	for i := 0; i < len(a); {
		if a[i] == b[i] {
			i++
			continue
		}
		j := i
		for j < len(a) && a[j] != b[j] {
			j++
		}
		out = append(out, [2]int{i, j})
		i = j
	}
	return out
}

// TestMatchesLVMImage compares the first MiB of disk.img with ours. Writing
// the text where LVM's third commit left it, every difference must be an
// older copy of the metadata that LVM did not erase. Writing it at the
// default place instead, only the location in the header (and so its CRC)
// and the text's own position differ.
func TestMatchesLVMImage(t *testing.T) {
	ref := refImage(t)
	want := make([]byte, DataStart)
	if _, err := ref.ReadAt(want, 0); err != nil {
		t.Fatal(err)
	}

	t.Run("text at LVM's offset", func(t *testing.T) {
		_, d := refVG(t, 3072)
		got := d.read(0, DataStart)
		diffs := diffRanges(got, want)
		// The reference keeps the text of commits 1 and 2 (seqno 1 at 512,
		// seqno 2 at 1536) which LVM never overwrites. Only bytes in
		// [4096+512, 4096+3072) may differ, and nothing else.
		for _, r := range diffs {
			if r[0] < mdaStart+512 || r[1] > mdaStart+3072 {
				t.Errorf("unexplained difference at [%d,%d)", r[0], r[1])
			}
		}
		if len(diffs) == 0 {
			t.Error("expected the stale metadata copies to differ")
		}
		// Those bytes must be ours-zero against two earlier texts.
		for _, r := range diffs {
			if !allZero(got[r[0]:r[1]]) {
				t.Errorf("we wrote something at [%d,%d)", r[0], r[1])
			}
		}
		// Stale copies: the reference text there parses as the seqno-1 and seqno-2 versions.
		stale := want[mdaStart+512 : mdaStart+3072]
		if !bytes.Contains(stale, []byte("seqno = 1\n")) || !bytes.Contains(stale, []byte("seqno = 2\n")) {
			t.Error("reference does not hold seqno 1 and 2 copies where expected")
		}
		t.Logf("differing ranges (all stale copies in the reference): %v", diffs)
	})

	t.Run("text at the default offset", func(t *testing.T) {
		_, d := refVG(t, 0)
		got := d.read(0, DataStart)
		// Expected: the mda header's raw_locn offset (bytes 40..47) and its
		// checksum (0..3) because the offset differs; the text at 512 instead
		// of 3072; the reference's stale copies where we wrote text.
		var unexplained [][2]int
		for _, r := range diffRanges(got, want) {
			h := mdaStart
			switch {
			case r[0] >= h && r[1] <= h+4: // header crc
			case r[0] >= h+40 && r[1] <= h+48: // raw_locn[0].offset
			case r[0] >= h+512 && r[1] <= h+3072+1355: // text, either copy
			default:
				unexplained = append(unexplained, r)
			}
		}
		if len(unexplained) > 0 {
			t.Errorf("unexplained differences: %v", unexplained)
		}
	})
}

func allZero(b []byte) bool { return !slices.ContainsFunc(b, func(c byte) bool { return c != 0 }) }

// ---- pvck, which parses what we wrote with LVM's own code ----

func pvck(t *testing.T) string {
	t.Helper()
	p, err := exec.LookPath("pvck")
	if err != nil {
		p = "/usr/sbin/pvck"
		if _, err := os.Stat(p); err != nil {
			t.Skip("pvck not installed")
		}
	}
	return p
}

// writeFileDev creates a sparse file image holding the VG and returns its path.
func writeFileDev(t *testing.T, v *VG, d *sparseDev, size int64) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "pv.img")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := f.Truncate(size); err != nil {
		t.Fatal(err)
	}
	for _, off := range d.order {
		if _, err := f.WriteAt(d.chunks[off], off); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

func run(t *testing.T, args ...string) (string, int) {
	t.Helper()
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Env = append(os.Environ(), "LVM_SYSTEM_DIR="+t.TempDir())
	out, err := cmd.CombinedOutput()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return string(out), code
}

func TestPvck(t *testing.T) {
	bin := pvck(t)
	size := int64(64 * spec.MiB)
	v, devs := mustCreate(t, vgSpec(spec.LV{Name: "a", Size: "8M"}, spec.LV{Name: "b"}), []int64{size}, Options{Seed: u64(9)})
	path := writeFileDev(t, v, devs[0], size)

	out, code := run(t, bin, "--dump", "headers", path)
	if code != 0 {
		t.Fatalf("pvck --dump headers exit %d:\n%s", code, out)
	}
	for _, want := range []string{
		"pv_header.pv_uuid " + v.PVs[0].UUID,
		fmt.Sprintf("pv_header.device_size %d", size),
		"pv_header.disk_locn[0].offset 1048576",
		"pv_header.disk_locn[2].offset 4096",
		"pv_header.disk_locn[2].size 1044480",
		"mda_header_1.version 1",
		"mda_header_1.raw_locn[0].offset 512",
		"# vgname lab seqno 1",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("pvck headers output lacks %q", want)
		}
	}
	// pvck reports checksum problems as "bad" in its dump; none expected.
	if m := regexp.MustCompile(`(?i)bad|invalid|mismatch|incorrect`).FindString(out); m != "" {
		t.Errorf("pvck complains (%q):\n%s", m, out)
	}

	out, code = run(t, bin, "--dump", "metadata", path)
	if code != 0 {
		t.Fatalf("pvck --dump metadata exit %d:\n%s", code, out)
	}
	if !strings.Contains(out, "lab {") || !strings.Contains(out, `"pv0", 2`) {
		t.Errorf("pvck metadata dump looks wrong:\n%s", out)
	}
}

// TestPvckChecksums corrupts each checksum in turn. pvck (2.03.31) exits 5 on
// every one of them, in both dump modes, not just on the label CRC.
func TestPvckChecksums(t *testing.T) {
	bin := pvck(t)
	size := int64(64 * spec.MiB)
	v, devs := mustCreate(t, vgSpec(spec.LV{Name: "a", Size: "8M"}), []int64{size}, Options{Seed: u64(9)})
	base := writeFileDev(t, v, devs[0], size)
	data, err := os.ReadFile(base)
	if err != nil {
		t.Fatal(err)
	}
	textOff := mdaStart + mdaHeaderLen
	cases := []struct {
		name string
		at   int
	}{
		{"label crc", 512 + 16},
		{"mda header crc", mdaStart},
		{"text crc (in header)", mdaStart + 56},
		{"text byte", textOff + 10},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			bad := bytes.Clone(data)
			bad[c.at] ^= 0xff
			path := filepath.Join(t.TempDir(), "bad.img")
			if err := os.WriteFile(path, bad, 0o644); err != nil {
				t.Fatal(err)
			}
			for _, mode := range []string{"headers", "metadata"} {
				out, code := run(t, bin, "--dump", mode, path)
				t.Logf("%s / --dump %s: exit %d: %s", c.name, mode, code, firstLines(out, 3))
				if code != 5 {
					t.Errorf("%s: pvck --dump %s exit %d, want 5", c.name, mode, code)
				}
			}
		})
	}
}

func firstLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = lines[:n]
	}
	return strings.Join(lines, " | ")
}

// TestLVMConfigParses feeds the text to LVM's own config parser, which shares
// the grammar of the VG text format and rejects syntax errors. It checks
// syntax, not meaning (pvck and vgchange do that).
func TestLVMConfigParses(t *testing.T) {
	bin, err := exec.LookPath("lvm")
	if err != nil {
		if _, err := os.Stat("/usr/sbin/lvm"); err != nil {
			t.Skip("lvm not installed")
		}
		bin = "/usr/sbin/lvm"
	}
	pv := int64(spec.MiB + 6*DefaultExtentSize)
	vg := spec.VG{Name: "lab", PVs: []int{1, 2}, LVs: []spec.LV{{Name: "small", Size: "16M"}, {Name: "span", Size: "28M"}}}
	v, err := Layout(vg, []Device{{W: newSparse(), Size: pv, Hint: "/dev/x"}, {W: newSparse(), Size: pv}}, Options{Time: fixedTime, Seed: u64(1)})
	if err != nil {
		t.Fatal(err)
	}
	text := strings.TrimRight(string(v.text), "\x00")
	for path, want := range map[string]string{
		"lab/logical_volumes/span/segment_count":     "segment_count=2",
		"lab/logical_volumes/span/segment2/stripes":  `stripes=["pv1",0]`,
		"lab/physical_volumes/pv1/pe_count":          "pe_count=6",
		"lab/logical_volumes/small/segment1/stripes": `stripes=["pv0",0]`,
	} {
		out, code := run(t, bin, "lvmconfig", "--config", text, path)
		if code != 0 || !strings.Contains(out, want) {
			t.Errorf("lvmconfig %s: exit %d, output %q, want %q", path, code, out, want)
		}
	}
}
