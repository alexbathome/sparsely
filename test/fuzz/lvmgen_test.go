package fuzz_test

import (
	"fmt"

	"github.com/alexbathome/sparsely/pkg/sparsely/spec"
)

// vgCase is a generated volume group: a spec, the sizes of its PVs and the
// extent size.
type vgCase struct {
	vg     spec.VG
	pvs    []int64
	extent int64
}

func (c vgCase) String() string {
	s := fmt.Sprintf("extent %d, pvs %v, lvs", c.extent, c.pvs)
	for _, lv := range c.vg.LVs {
		s += fmt.Sprintf(" %s:%q", lv.Name, lv.Size)
		if lv.Grow {
			s += "(grow)"
		}
		if r := lv.Raid; r != nil {
			s += fmt.Sprintf("(%s stripes=%d mirrors=%d)", r.Level, r.Stripes, r.Mirrors)
		}
	}
	return s
}

// lvmLimits bound a generated case.
type lvmLimits struct {
	minExtentShift, maxExtentShift int // extent size is 1<<shift bytes
	maxPVs, maxLVs, maxExtents     int // maxExtents is per PV
	// minRaidShift keeps raid LVs out of VGs with smaller extents; zero
	// means no raid LVs at all. See FuzzRaidSmallExtents.
	minRaidShift int
	minPV        int64 // smallest PV size in bytes; zero means no minimum
}

// stripeShift is log2 of lvcreate's default 64 KiB raid stripe.
const stripeShift = 16

var defaultLimits = lvmLimits{minExtentShift: 10, maxExtentShift: 26, maxPVs: 5, maxLVs: 8, maxExtents: 64, minRaidShift: stripeShift}

// genRaid returns a raid type that npv physical volumes can hold, or nil.
func genRaid(s *source, npv int) *spec.Raid {
	r := spec.Raid{Level: pick(s, []string{"raid0", "raid1", "raid5", "raid6", "raid10"})}
	switch r.Level {
	case "raid1":
		r.Mirrors = s.intn(3)
	case "raid10":
		r.Stripes = s.intn(3)
		if r.Stripes == 1 {
			r.Stripes = 0
		}
	default:
		r.Stripes = s.intn(npv + 1)
	}
	if _, _, err := r.Resolve(npv); err != nil {
		return nil
	}
	return &r
}

// genVG builds a volume group that spec.Validate accepts. It need not fit:
// cases that ask for too much space exercise the error paths.
func genVG(s *source, lim lvmLimits) vgCase {
	c := vgCase{
		vg:     spec.VG{Name: "vg"},
		extent: 1 << s.between(lim.minExtentShift, lim.maxExtentShift),
	}
	var total int64
	for i := range s.between(1, lim.maxPVs) {
		extents := int64(s.between(1, lim.maxExtents))
		extents = max(extents, (lim.minPV-spec.MiB+c.extent-1)/c.extent)
		// The slack is what does not fill an extent, including part sectors.
		slack := int64(s.intn(int(min(c.extent, 1<<20))))
		c.pvs = append(c.pvs, spec.MiB+extents*c.extent+slack)
		c.vg.PVs = append(c.vg.PVs, i+1)
		total += extents * c.extent
	}
	n := s.between(1, lim.maxLVs)
	grew := false
	for i := range n {
		lv := spec.LV{Name: fmt.Sprintf("lv%d", i)}
		switch s.intn(4) {
		case 0: // absolute, around this LV's fair share of the VG
			lv.Size = fmt.Sprintf("%dM", 1+s.intn(int(total/int64(n)/spec.MiB)+2))
		case 1:
			lv.Size = fmt.Sprintf("%d%%VG", s.between(1, min(100, 100/n+1)))
		case 2:
			lv.Size = fmt.Sprintf("%d%%FREE", s.between(1, 100))
		case 3:
			if i != n-1 {
				lv.Size = "1M"
			}
		}
		if lim.minRaidShift > 0 && c.extent >= 1<<lim.minRaidShift && s.intn(3) == 2 {
			lv.Raid = genRaid(s, len(c.pvs))
		}
		c.vg.LVs = append(c.vg.LVs, lv)
	}
	// Growing is only valid when no LV claims free space.
	claimsFree := false
	for _, lv := range c.vg.LVs {
		z, err := spec.ParseLVSize(lv.Size)
		claimsFree = claimsFree || err != nil || z.Free()
	}
	for i := range c.vg.LVs {
		if !claimsFree && !grew && c.vg.LVs[i].Raid == nil && s.bool() {
			c.vg.LVs[i].Grow, grew = true, true
		}
	}
	return c
}

// spec returns the whole disk spec that declares c.
func (c vgCase) spec() spec.Spec {
	sp := spec.Spec{LVM: []spec.VG{c.vg}}
	disk := int64(2 * spec.MiB)
	for _, size := range c.pvs {
		mib := (size + spec.MiB - 1) / spec.MiB
		disk += mib * spec.MiB
		sp.Partitions = append(sp.Partitions, spec.Partition{Size: fmt.Sprintf("%dM", mib), Type: spec.TypeLVM})
	}
	sp.Size = fmt.Sprintf("%dM", disk/spec.MiB)
	return sp
}
