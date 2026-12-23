package fuzz_test

import (
	"fmt"
	"testing"

	"github.com/alexbathome/sparsely/pkg/sparsely/spec"
)

// TestGeneratorsReachEveryShape guards against targets that pass because their
// generator never produces the interesting cases.
func TestGeneratorsReachEveryShape(t *testing.T) {
	seen := map[string]bool{}
	for i, data := range randomInputs(300) {
		for _, lim := range []lvmLimits{defaultLimits, raidLimits} {
			c := genVG(&source{data}, lim)
			if err := c.spec().Validate(); err != nil {
				t.Fatalf("input %d: invalid spec: %v (%v)", i, err, c)
			}
			v, _ := layout(t, c, uint64(i))
			if v == nil {
				seen["refused"] = true
				continue
			}
			for j, lv := range v.LVs {
				s := c.vg.LVs[j]
				switch {
				case s.Raid != nil:
					seen[s.Raid.Level] = true
				case s.Grow:
					seen["grow"] = true
				case len(lv.Segments) > 1:
					seen["spanning"] = true
				}
				z, err := spec.ParseLVSize(s.Size)
				if err != nil {
					t.Fatal(err)
				}
				if z.Extents == "" {
					seen["bytes"] = true
				} else {
					seen[z.Extents[len(z.Extents)-2:]] = true // "VG" or "EE"
				}
			}
		}
		c := genMD(&source{data})
		seen[fmt.Sprintf("md%d", c.level)] = true
		if sp := genDisk(&source{data}); sp.Validate() == nil {
			seen["disk "+sp.Table] = true
		}
	}
	for _, want := range []string{
		"refused", "grow", "spanning", "bytes", "VG", "EE",
		"raid0", "raid1", "raid5", "raid6", "raid10",
		"md0", "md1", "md4", "md5", "md6", "md10",
		"disk gpt", "disk dos", "disk ",
	} {
		if !seen[want] {
			t.Errorf("no generated case covers %q", want)
		}
	}
}
