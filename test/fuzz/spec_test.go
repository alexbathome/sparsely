package fuzz_test

import (
	"math/big"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/alexbathome/sparsely/pkg/sparsely/spec"
)

// sizeOracle is the documented size syntax, computed without overflow.
func sizeOracle(s string) (*big.Int, bool) {
	m := regexp.MustCompile(`^([0-9]+)([KMGT]?)(?:i?B)?$`).FindStringSubmatch(s)
	if m == nil {
		return nil, false
	}
	n, ok := new(big.Int).SetString(m[1], 10)
	if !ok {
		return nil, false
	}
	n.Lsh(n, map[string]uint{"": 0, "K": 10, "M": 20, "G": 30, "T": 40}[m[2]])
	return n, n.Cmp(big.NewInt(spec.MaxDiskSize)) <= 0
}

func FuzzParseSize(f *testing.F) {
	for _, s := range []string{"0", "1M", "512MiB", "1T", "1024G", "1025G", "9223372036854775807K", "1b", "-1M", "1 M", "01G", "1MB", "1iB"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		got, err := spec.ParseSize(s)
		want, ok := sizeOracle(s)
		if (err == nil) != ok {
			t.Fatalf("ParseSize(%q): got %d, %v; want accepted = %v", s, got, err, ok)
		}
		if ok && got != want.Int64() {
			t.Errorf("ParseSize(%q): got %d, want %v", s, got, want)
		}
	})
}

func FuzzParseLVSize(f *testing.F) {
	for _, s := range []string{"", "100M", "1G", "1025K", "1024K", "0M", "1%VG", "100%FREE", "0%VG", "101%FREE", "50%PVS", "+1G"} {
		f.Add(s)
	}
	pct := regexp.MustCompile(`^([1-9][0-9]?|100)%(FREE|VG)$`)
	f.Fuzz(func(t *testing.T, s string) {
		got, err := spec.ParseLVSize(s)
		n, sized := sizeOracle(s)
		var want spec.LVSize
		ok := true
		switch {
		case s == "":
			want.Extents = "100%FREE"
		case pct.MatchString(s):
			want.Extents = s
		case sized && n.Sign() > 0 && n.Int64()%spec.MiB == 0:
			want.Bytes = n.Int64()
		default:
			ok = false
		}
		if (err == nil) != ok {
			t.Fatalf("ParseLVSize(%q): got %+v, %v; want accepted = %v", s, got, err, ok)
		}
		if got != want {
			t.Errorf("ParseLVSize(%q): got %+v, want %+v", s, got, want)
		}
	})
}

// FuzzParse checks that no input panics the parser and that an accepted spec
// survives a trip back through YAML unchanged.
func FuzzParse(f *testing.F) {
	for _, s := range []string{
		"size: 1G",
		"size: 1G\ntable: dos\npartitions:\n  - {size: 100M, type: efi, fs: vfat, label: EFI}\n  - {type: linux}\n",
		"size: 1G\npartitions:\n  - {size: 100M, type: raid}\n  - {size: 100M, type: raid}\nmd:\n  - {name: m, level: 1, devices: [1, 2]}\nlvm:\n  - {name: v, md_pvs: [m], lvs: [{name: a}]}\n",
		"size: 1G\npartitions: [{type: lvm}]\nlvm: [{name: v, pvs: [1], lvs: [{name: a, size: 8M, grow: true}]}]\n",
		"size: &a 1G\ntable: *a\n",
		"size: 1G\nunknown: true\n",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, in string) {
		s, err := spec.Parse(strings.NewReader(in))
		if err != nil {
			return
		}
		if err := s.Validate(); err != nil {
			t.Fatalf("Parse accepted what Validate rejects: %v", err)
		}
		if n := s.DiskBytes(); n <= 0 || n > spec.MaxDiskSize {
			t.Errorf("DiskBytes: got %d", n)
		}
		out, err := yaml.Marshal(s)
		if err != nil {
			t.Fatalf("Marshal: %v", err)
		}
		again, err := spec.Parse(strings.NewReader(string(out)))
		if err != nil {
			t.Fatalf("Parse of marshalled spec: %v\n%s", err, out)
		}
		// Empty and absent lists are the same spec.
		out2, err := yaml.Marshal(again)
		if err != nil {
			t.Fatalf("Marshal: %v", err)
		}
		if !reflect.DeepEqual(out, out2) {
			t.Errorf("round trip changed the spec:\ngot:\n%s\nwant:\n%s", out2, out)
		}
	})
}

// FuzzRaidResolve checks that whatever Resolve accepts fits on the PVs.
func FuzzRaidResolve(f *testing.F) {
	for _, level := range []string{"raid0", "raid1", "raid5", "raid6", "raid10", "raid4", ""} {
		f.Add(level, 0, 0, 4)
		f.Add(level, 3, 1, 6)
	}
	f.Fuzz(func(t *testing.T, level string, stripes, mirrors, pvs int) {
		// Beyond these the arithmetic is meaningless; a spec cannot list them.
		if stripes < -1000 || stripes > 1000 || mirrors < -1000 || mirrors > 1000 || pvs < 0 || pvs > 1000 {
			return
		}
		s, m, err := spec.Raid{Level: level, Stripes: stripes, Mirrors: mirrors}.Resolve(pvs)
		if err != nil {
			return
		}
		need := map[string]int{"raid0": s, "raid1": m + 1, "raid5": s + 1, "raid6": s + 2, "raid10": s * (m + 1)}[level]
		if need < 2 || need > pvs || s < 0 || m < 0 {
			t.Errorf("Resolve(%s, %d, %d) on %d pvs: got stripes %d mirrors %d needing %d pvs", level, stripes, mirrors, pvs, s, m, need)
		}
	})
}
