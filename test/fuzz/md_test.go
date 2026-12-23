package fuzz_test

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/alexbathome/sparsely/pkg/offline/md"
)

// newArray creates the array of c on in-memory members.
func newArray(t *testing.T, c mdCase, seed uint64) (*md.Array, []*memDev) {
	t.Helper()
	var mems []*memDev
	var devs []md.Device
	for _, size := range c.sizes {
		d := newMemDev(size)
		mems = append(mems, d)
		devs = append(devs, md.Device{RW: d, Size: size})
	}
	a, err := md.Create(c.config("test"), devs, md.Options{ChunkSize: c.chunk, Seed: &seed, Time: fixedTime})
	if err != nil {
		t.Fatalf("Create (%v): %v", c, err)
	}
	return a, mems
}

// scribble applies writes chosen by s to the array and returns what the whole
// array should read as.
func scribble(t *testing.T, a *md.Array, c mdCase, s *source, seed uint64) []byte {
	t.Helper()
	want := make([]byte, a.Size())
	r := rand.New(rand.NewPCG(seed, 0))
	for range 16 {
		off := int64(s.intn(int(a.Size())))
		if s.bool() { // straddle a chunk boundary
			off = max(0, off/c.chunk*c.chunk-int64(s.intn(16)))
		}
		p := make([]byte, min(int64(1+s.intn(3*int(c.chunk))), a.Size()-off))
		switch s.intn(3) {
		case 0: // zeros, possibly over earlier data
		case 1: // the same byte, so that parity cancels
			for i := range p {
				p[i] = 0xa5
			}
		default:
			for i := range p {
				p[i] = byte(r.Uint32())
			}
		}
		if n, err := a.WriteAt(p, off); n != len(p) || err != nil {
			t.Fatalf("WriteAt(%d bytes, %d): got %d, %v (%v)", len(p), off, n, err, c)
		}
		copy(want[off:], p)
	}
	return want
}

// gfMul multiplies in the RAID 6 field, GF(2^8) mod 0x11d.
func gfMul(a, b byte) byte {
	var p byte
	for range 8 {
		if b&1 != 0 {
			p ^= a
		}
		carry := a & 0x80
		a <<= 1
		if carry != 0 {
			a ^= 0x1d
		}
		b >>= 1
	}
	return p
}

// FuzzMDReadWrite checks an array reads back what was written and that its
// redundancy agrees with the data.
func FuzzMDReadWrite(f *testing.F) {
	seedMD(f, 150)
	f.Fuzz(func(t *testing.T, data []byte, seed uint64) {
		s := &source{data}
		c := genMD(s)
		a, mems := newArray(t, c, seed)
		n := len(mems)

		// Capacity, from the smallest member.
		smallest := slices.Min(c.sizes)
		unit := c.chunk
		if c.level == 1 {
			unit = 4096
		}
		perDev := (smallest - md.DataStart) / unit * unit
		size := map[int]int64{
			0: perDev * int64(n), 1: perDev, 4: perDev * int64(n-1), 5: perDev * int64(n-1),
			6: perDev * int64(n-2), 10: perDev / c.chunk * int64(n) / 2 * c.chunk,
		}[c.level]
		if a.Size() != size {
			t.Fatalf("Size (%v): got %d, want %d", c, a.Size(), size)
		}

		want := scribble(t, a, c, s, seed)
		got := make([]byte, a.Size())
		if _, err := a.ReadAt(got, 0); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("array does not read back what was written (%v)", c)
		}
		if _, err := a.WriteAt([]byte{1, 2}, a.Size()-1); err == nil {
			t.Error("write past the end succeeded")
		}

		members := make([][]byte, n)
		for i, m := range mems {
			members[i] = m.bytes(t, md.DataStart, perDev)
		}
		checkRedundancy(t, c.level, false, c.chunk, members, want)
	})
}

// stripeLayout says which members hold parity and data in one stripe of a
// parity array. p and q are -1 when absent; exp is the power of the generator
// that each data chunk has in Q.
func stripeLayout(level int, zeroRestart bool, n, row int) (p, q int, data, exp []int) {
	p, q = n-1, -1 // RAID 4
	first := 0
	switch {
	case level == 5:
		p = n - 1 - row%n
		first = p + 1
	case level == 6 && !zeroRestart: // left-symmetric
		p = n - 1 - row%n
		q = (p + 1) % n
		first = p + 2
	case level == 6: // ddf-zero-restart, which LVM uses
		p = row % n
		q = (p + 1) % n
		for m := range n {
			if m != p && m != q {
				data, exp = append(data, m), append(exp, m)
			}
		}
		return p, q, data, exp
	}
	nData := n - 1
	if q >= 0 {
		nData = n - 2
	}
	for d := range nData {
		data, exp = append(data, (first+d)%n), append(exp, d)
	}
	return p, q, data, exp
}

// checkParity walks the stripes of a parity array and checks where the data is
// and that both parities cover it.
func checkParity(t *testing.T, level int, zeroRestart bool, chunk int64, members [][]byte, want []byte) {
	t.Helper()
	n := len(members)
	for row := range int(int64(len(members[0])) / chunk) {
		p, q, data, exp := stripeLayout(level, zeroRestart, n, row)
		off := int64(row) * chunk
		wantP, wantQ := make([]byte, chunk), make([]byte, chunk)
		for d, m := range data {
			b := want[(int64(row*len(data)+d))*chunk:][:chunk]
			if !bytes.Equal(members[m][off:off+chunk], b) {
				t.Fatalf("row %d data %d is not on member %d", row, d, m)
			}
			g := byte(1)
			for range exp[d] {
				g = gfMul(g, 2)
			}
			for i, x := range b {
				wantP[i] ^= x
				wantQ[i] ^= gfMul(x, g)
			}
		}
		if !bytes.Equal(members[p][off:off+chunk], wantP) {
			t.Fatalf("row %d: wrong P parity", row)
		}
		if q >= 0 && !bytes.Equal(members[q][off:off+chunk], wantQ) {
			t.Fatalf("row %d: wrong Q parity", row)
		}
	}
}

// checkRedundancy checks that the members of an array hold want as the level
// lays it out, including every copy and parity block.
func checkRedundancy(t *testing.T, level int, zeroRestart bool, chunk int64, members [][]byte, want []byte) {
	t.Helper()
	n := int64(len(members))
	switch level {
	case 0:
		for k := range int64(len(want)) / chunk {
			off := k / n * chunk
			if !bytes.Equal(members[k%n][off:off+chunk], want[k*chunk:(k+1)*chunk]) {
				t.Fatalf("chunk %d is not on member %d", k, k%n)
			}
		}
	case 1:
		for i, m := range members {
			if !bytes.Equal(m, want) {
				t.Fatalf("mirror %d differs from the array", i)
			}
		}
	case 10: // near=2: chunk k of the array is at grid cells 2k and 2k+1
		for k := range int64(len(want)) / chunk {
			for copyNo := range int64(2) {
				cell := 2*k + copyNo
				m, off := cell%n, cell/n*chunk
				if !bytes.Equal(members[m][off:off+chunk], want[k*chunk:(k+1)*chunk]) {
					t.Fatalf("copy %d of chunk %d on member %d is wrong", copyNo, k, m)
				}
			}
		}
	default:
		checkParity(t, level, zeroRestart, chunk, members, want)
	}
}

// FuzzMDSparse checks that writing zeros to a fresh array writes nothing, the
// invariant that keeps images sparse.
func FuzzMDSparse(f *testing.F) {
	seedMD(f, 100)
	f.Fuzz(func(t *testing.T, data []byte, seed uint64) {
		s := &source{data}
		c := genMD(s)
		a, mems := newArray(t, c, seed)
		var before []int
		for _, m := range mems {
			before = append(before, len(m.pages))
		}
		off := int64(s.intn(int(a.Size())))
		p := make([]byte, min(int64(1+s.intn(8*int(c.chunk))), a.Size()-off))
		if _, err := a.WriteAt(p, off); err != nil {
			t.Fatal(err)
		}
		for i, m := range mems {
			if len(m.pages) != before[i] {
				t.Errorf("member %d gained %d pages from a write of zeros (%v)", i, len(m.pages)-before[i], c)
			}
		}
	})
}

// FuzzMDTinyMembers looks for arrays too small for the kernel to load.
func FuzzMDTinyMembers(f *testing.F) {
	f.Add([]byte{}, uint64(1))
	f.Add([]byte{3, 0, 0, 1}, uint64(2))
	f.Fuzz(func(t *testing.T, data []byte, seed uint64) {
		c := genMD(&source{data})
		newArray(t, c, seed)
		skipTinyMembers(t, c)
	})
}

// FuzzMDExamine has mdadm read every member's superblock.
func FuzzMDExamine(f *testing.F) {
	bin := tool(f, "mdadm")
	seedMD(f, 40)
	f.Fuzz(func(t *testing.T, data []byte, seed uint64) {
		c := genMD(&source{data})
		_, mems := newArray(t, c, seed)
		dir := t.TempDir()
		for i, m := range mems {
			out := command(t, bin, "--examine", m.file(t, dir, fmt.Sprintf("d%d.img", i)))
			got := examineFields(out)
			want := map[string]string{
				"Raid Level":   fmt.Sprintf("raid%d", c.level),
				"Raid Devices": fmt.Sprint(len(mems)),
				"Data Offset":  "2048 sectors",
				"Super Offset": "8 sectors",
			}
			if c.level != 1 {
				want["Chunk Size"] = fmt.Sprintf("%dK", c.chunk/1024)
			}
			for k, v := range want {
				if got[k] != v {
					t.Errorf("member %d %s: got %q, want %q (%v)", i, k, got[k], v, c)
				}
			}
			if !strings.HasPrefix(got["Device Role"], fmt.Sprintf("Active device %d", i)) || !strings.HasSuffix(got["Checksum"], "- correct") {
				t.Errorf("member %d: role %q, checksum %q (%v)", i, got["Device Role"], got["Checksum"], c)
			}
		}
	})
}

// examineFields splits the "Key : value" lines of mdadm --examine.
func examineFields(out string) map[string]string {
	m := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		if k, v, ok := strings.Cut(line, " : "); ok {
			m[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	return m
}
