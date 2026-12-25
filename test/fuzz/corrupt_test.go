package fuzz_test

import (
	"bytes"
	"hash/crc32"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alexbathome/sparsely/pkg/offline/build"
	"github.com/alexbathome/sparsely/pkg/offline/volume"
	"github.com/alexbathome/sparsely/pkg/sparsely/spec"
)

// corruptSpec has a table, an array, and a volume group with a linear and a
// raid LV, one PV being the array.
const corruptSpec = `
size: 96M
partitions:
  - {size: 4M, type: linux}
  - {size: 16M, type: raid}
  - {size: 16M, type: raid}
  - {size: 24M, type: lvm}
  - {size: 24M, type: lvm}
md:
  - {name: m, level: 1, devices: [2, 3]}
lvm:
  - name: vg
    pvs: [4, 5]
    md_pvs: [m]
    lvs:
      - {name: mirror, size: 8M, raid: {level: raid1}}
      - {name: rest}
`

// Where the metadata of corruptSpec is on the disk. A PV on an array starts
// at the data of its members.
var (
	corruptMembers = []int64{5 * spec.MiB, 21 * spec.MiB}
	corruptPVs     = []int64{6 * spec.MiB, 22 * spec.MiB, 37 * spec.MiB, 61 * spec.MiB}
)

// buildSpec builds sp into a new file and returns its path.
func buildSpec(tb testing.TB, sp spec.Spec) string {
	tb.Helper()
	f, err := os.Create(filepath.Join(tb.TempDir(), "disk.img"))
	if err != nil {
		tb.Fatal(err)
	}
	if err := build.Image(f, sp); err != nil {
		tb.Fatal(err)
	}
	if err := f.Close(); err != nil {
		tb.Fatal(err)
	}
	return f.Name()
}

// loadImage reads a built image into memory.
func loadImage(tb testing.TB, path string) *memDev {
	tb.Helper()
	f, err := os.Open(path)
	if err != nil {
		tb.Fatal(err)
	}
	defer func() { _ = f.Close() }() // only read
	fi, err := f.Stat()
	if err != nil {
		tb.Fatal(err)
	}
	d := newMemDev(fi.Size())
	buf := make([]byte, pageSize)
	for off := int64(0); off < d.size; off += pageSize {
		if _, err := f.ReadAt(buf, off); err != nil && err != io.EOF {
			tb.Fatal(err)
		}
		if bytes.Equal(buf, make([]byte, pageSize)) {
			continue
		}
		if _, err := d.WriteAt(buf, off); err != nil {
			tb.Fatal(err)
		}
	}
	return d
}

func (d *memDev) clone() *memDev {
	c := &memDev{size: d.size, pages: maps.Clone(d.pages)}
	for k, p := range c.pages {
		page := *p
		c.pages[k] = &page
	}
	return c
}

// repairChecksums makes the checksums of damaged metadata right again, so that
// the damage reaches the code behind the checksum tests. Metadata too damaged
// to find is left alone.
func repairChecksums(t *testing.T, d *memDev) {
	t.Helper()
	put := func(off int64, v uint32) {
		t.Helper()
		if _, err := d.WriteAt(le.AppendUint32(nil, v), off); err != nil {
			t.Fatal(err)
		}
	}
	// The GPT: the entries' checksum is in the header, which has its own.
	header := d.bytes(t, 512, 512)
	entries, count := int64(le.Uint64(header[72:])), int64(le.Uint32(header[80:]))
	if entries > 0 && entries < d.size/512 && count <= 1024 && entries*512+count*128 <= d.size {
		put(512+88, crc32.ChecksumIEEE(d.bytes(t, entries*512, count*128)))
	}
	put(512+16, 0)
	if n := int64(le.Uint32(header[12:])); n >= 92 && n <= 512 {
		put(512+16, crc32.ChecksumIEEE(d.bytes(t, 512, n)))
	}
	for _, m := range corruptMembers {
		sb := d.bytes(t, m+4096, 4096)
		n := 256 + 2*int64(le.Uint32(sb[220:]))
		if n > int64(len(sb)) {
			continue
		}
		le.PutUint32(sb[216:], 0)
		var sum uint64
		b := sb[:n]
		for ; len(b) >= 4; b = b[4:] {
			sum += uint64(le.Uint32(b))
		}
		if len(b) == 2 {
			sum += uint64(le.Uint16(b))
		}
		put(m+4096+216, uint32(sum)+uint32(sum>>32))
	}
	for _, pv := range corruptPVs {
		put(pv+512+16, lvmCRC(d.bytes(t, pv+512+20, 512-20)))
		area := d.bytes(t, pv+4096, 512)
		off, size := int64(le.Uint64(area[40:])), int64(le.Uint64(area[48:]))
		if off >= 512 && size >= 0 && off < spec.MiB && size < spec.MiB-off {
			put(pv+4096+56, lvmCRC(d.bytes(t, pv+4096+off, size)))
		}
		put(pv+4096, lvmCRC(d.bytes(t, pv+4096+4, 512-4)))
	}
}

// damage applies up to 8 changes picked by s to the metadata of d.
func damage(t *testing.T, d *memDev, s *source) {
	t.Helper()
	write := func(off int64, b []byte) {
		t.Helper()
		if _, err := d.WriteAt(b, off); err != nil {
			t.Fatal(err)
		}
	}
	// Words and numbers that mean something in LVM's metadata.
	tokens := []string{"0", "9", "-1", "99999999999", "striped", "raid1", "raid0", "raid6", "raid10", "{", "}", "[", "]", "\"", "pv0", "pv9",
		"rest", "mirror", "mirror_rimage_0", "mirror_rmeta_1", "extent_count", "stripes", "segment1", "="}
	for range s.between(1, 8) {
		switch s.intn(4) {
		case 0: // the partition table
			write(int64(s.intn(4096)), []byte{s.byte()})
		case 1: // an md superblock
			write(pick(s, corruptMembers)+4096+int64(s.intn(512)), []byte{s.byte()})
		case 2: // an LVM label or metadata header
			write(pick(s, corruptPVs)+pick(s, []int64{512, 4096})+int64(s.intn(256)), []byte{s.byte()})
		case 3: // the same edit to the text on every PV: one word for another
			from, to, nth := pick(s, tokens), pick(s, tokens), s.intn(8)
			for _, pv := range corruptPVs {
				start := pv + 4096 + 512
				text := d.bytes(t, start, 16<<10)
				i := -1
				for range nth + 1 {
					j := bytes.Index(text[i+1:], []byte(from))
					if j < 0 {
						break
					}
					i += 1 + j
				}
				if i < 0 {
					continue
				}
				if s := to + strings.Repeat(" ", max(0, len(from)-len(to))); i+len(s) <= len(text) {
					write(start+int64(i), []byte(s))
				}
			}
		}
	}
}

// FuzzFindDamaged reads images whose metadata is damaged. An error is fine; a
// panic is not, nor is a volume that reaches outside the disk.
func FuzzFindDamaged(f *testing.F) {
	sp, err := spec.Parse(strings.NewReader(corruptSpec))
	if err != nil {
		f.Fatal(err)
	}
	intact := loadImage(f, buildSpec(f, sp))
	if vols, err := volume.Find(intact, intact.size); err != nil || len(vols) != 8 {
		f.Fatalf("Find on the intact image: got %d volumes, %v; want 8", len(vols), err)
	}
	for _, data := range randomInputs(300) {
		f.Add(data, true)
		f.Add(data, false)
	}
	f.Fuzz(func(t *testing.T, data []byte, repair bool) {
		d := intact.clone()
		damage(t, d, &source{data})
		if repair {
			repairChecksums(t, d)
		}
		vols, err := volume.Find(d, d.size)
		if err != nil {
			return
		}
		for _, v := range vols {
			if v.Size <= 0 || v.Size > d.size {
				t.Errorf("%s is %d bytes on a disk of %d", v.Name, v.Size, d.size)
				continue
			}
			b := make([]byte, min(v.Size, 4096))
			for _, off := range []int64{0, v.Size - int64(len(b))} {
				if _, err := v.ReadAt(b, off); err != nil {
					t.Errorf("read %s at %d: %v", v.Name, off, err)
				}
			}
		}
	})
}
