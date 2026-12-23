package fuzz_test

import (
	"fmt"
	"slices"
	"testing"

	"github.com/alexbathome/sparsely/pkg/offline/md"
	"github.com/alexbathome/sparsely/pkg/sparsely/spec"
)

var mdMinDevs = map[int]int{0: 2, 1: 2, 4: 3, 5: 3, 6: 4, 10: 2}

// mdCase is a generated md array.
type mdCase struct {
	level int
	chunk int64
	sizes []int64 // member sizes in bytes
}

func (c mdCase) String() string {
	return fmt.Sprintf("raid%d chunk %d members %v", c.level, c.chunk, c.sizes)
}

func (c mdCase) config(name string) spec.MD {
	cfg := spec.MD{Name: name, Level: c.level}
	for i := range c.sizes {
		cfg.Devices = append(cfg.Devices, i+1)
	}
	return cfg
}

// genMD builds an array whose members hold a few chunks each, not necessarily
// the same number.
func genMD(s *source) mdCase {
	c := mdCase{level: pick(s, []int{0, 1, 4, 5, 6, 10}), chunk: 4096 << s.intn(5)}
	chunks := s.between(1, 8)
	for range s.between(mdMinDevs[c.level], mdMinDevs[c.level]+4) {
		size := md.DataStart + int64(chunks+s.intn(3))*c.chunk + int64(s.intn(int(c.chunk)))
		c.sizes = append(c.sizes, size)
	}
	return c
}

// memberSectors is the data area md.Create gives each member of c, in sectors.
func (c mdCase) memberSectors() int64 {
	unit := c.chunk
	if c.level == 1 {
		unit = 4096
	}
	return (slices.Min(c.sizes) - md.DataStart) / unit * unit / 512
}

// skipTinyMembers skips an array the kernel will not load: it wants at least 10
// sectors of data on every member.
func skipTinyMembers(t *testing.T, c mdCase) {
	t.Helper()
	if c.memberSectors() < 10 {
		t.Skip("known gap: md.Create accepts members with under 10 sectors of data, which the kernel refuses")
	}
}

// seedMD adds the smallest case and n random ones.
func seedMD(f *testing.F, n int) {
	f.Add([]byte{}, uint64(1))
	for i, data := range randomInputs(n) {
		f.Add(data, uint64(i))
	}
}
