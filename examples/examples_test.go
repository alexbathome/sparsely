// Package examples_test checks that the example specs stay valid and that the
// sizes quoted in their READMEs are what the offline writers produce.
package examples_test

import (
	"bytes"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alexbathome/sparsely/pkg/offline/lvm"
	"github.com/alexbathome/sparsely/pkg/offline/md"
	"github.com/alexbathome/sparsely/pkg/sparsely/spec"
)

func TestExamples(t *testing.T) {
	// Sizes are in MiB, keyed by "md/<array>" or "<vg>/<lv>".
	tests := []struct {
		dir  string
		want map[string]int64
	}{
		{dir: "01-partitions-gpt"},
		{dir: "02-partitions-dos-swap"},
		{dir: "03-lvm-basic", want: map[string]int64{"vg0/root": 2048, "vg0/var": 1532, "vg0/home": 2560}},
		{dir: "04-lvm-multiple-pvs", want: map[string]int64{"vgdata/db": 3072, "vgdata/logs": 1016, "vgscratch/scratch": 1020}},
		{dir: "05-lvm-grow", want: map[string]int64{"vg0/root": 3584, "vg0/var": 1024, "vg0/home": 1532}},
		{dir: "06-md-raid1", want: map[string]int64{"md/root": 1023}},
		{dir: "07-md-levels", want: map[string]int64{
			"md/stripe": 1022, "md/parity4": 1022, "md/parity5": 1022, "md/parity6": 1022, "md/mirrorstripe": 1022,
		}},
		{dir: "08-lvm-on-md", want: map[string]int64{
			"md/mirror": 1023, "md/parity": 2046,
			"vgsys/root": 1020, "vgdata/data": 1532, "vgdata/backup": 512,
		}},
		{dir: "09-lvm-raid-lvs", want: map[string]int64{
			"vg0/mirrored": 256, "vg0/striped": 512, "vg0/parity": 516, "vg0/both": 512,
		}},
		{dir: "10-ubuntu-efi"},
		{dir: "11-ubuntu-lvm-on-raid", want: map[string]int64{"md/system": 4607, "vg0/root": 4096, "vg0/data": 508}},
	}

	covered := map[string]bool{}
	for _, tt := range tests {
		covered[tt.dir] = true
		t.Run(tt.dir, func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join(tt.dir, "spec.yaml"))
			if err != nil {
				t.Fatal(err)
			}
			s, err := spec.Parse(bytes.NewReader(raw))
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			readme, err := os.ReadFile(filepath.Join(tt.dir, "README.md"))
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(readme), "```yaml\n"+string(raw)+"```") {
				t.Error("README.md does not include spec.yaml verbatim")
			}

			got, err := build(t, s)
			if err != nil {
				t.Fatalf("build: %v", err)
			}
			if !maps.Equal(got, tt.want) {
				t.Errorf("sizes in MiB: got %v, want %v", got, tt.want)
			}
		})
	}

	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.IsDir() && !covered[e.Name()] {
			t.Errorf("example %s has no test case", e.Name())
		}
	}
}

// build writes the md arrays and volume groups of s into temporary sparse
// files and returns their sizes in MiB. Partition tables and filesystems are
// not written.
func build(t *testing.T, s spec.Spec) (map[string]int64, error) {
	t.Helper()
	dir := t.TempDir()
	partition := func(n int) (*os.File, int64) {
		t.Helper()
		size := s.Partitions[n-1].Bytes()
		f, err := os.Create(filepath.Join(dir, fmt.Sprintf("p%d.img", n)))
		if err != nil {
			t.Fatal(err)
		}
		// The test only reads what it wrote, so a close error is harmless.
		t.Cleanup(func() { _ = f.Close() })
		if err := f.Truncate(size); err != nil {
			t.Fatal(err)
		}
		return f, size
	}

	sizes := map[string]int64{}
	arrays := map[string]*md.Array{}
	for _, cfg := range s.MD {
		var members []md.Device
		for _, n := range cfg.Devices {
			f, size := partition(n)
			members = append(members, md.Device{RW: f, Size: size})
		}
		a, err := md.Create(cfg, members, md.Options{})
		if err != nil {
			return nil, err
		}
		arrays[cfg.Name] = a
		sizes["md/"+cfg.Name] = a.Size() / spec.MiB
	}
	for _, vg := range s.LVM {
		var pvs []lvm.Device
		for _, n := range vg.PVs {
			f, size := partition(n)
			pvs = append(pvs, lvm.Device{W: f, Size: size})
		}
		for _, name := range vg.MDs {
			pvs = append(pvs, lvm.Device{W: arrays[name], Size: arrays[name].Size(), StripeWidth: arrays[name].StripeWidth()})
		}
		v, err := lvm.Create(vg, pvs, lvm.Options{})
		if err != nil {
			return nil, err
		}
		for _, lv := range v.LVs {
			sizes[vg.Name+"/"+lv.Name] = lv.Size / spec.MiB
		}
	}
	if len(sizes) == 0 {
		return nil, nil
	}
	return sizes, nil
}
