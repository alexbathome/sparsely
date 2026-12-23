package fuzz_test

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/alexbathome/sparsely/pkg/offline/build"
	"github.com/alexbathome/sparsely/pkg/sparsely/spec"
)

// diskCase is a generated spec that uses partitions, md and LVM together.
type diskCase struct {
	spec spec.Spec
}

// genImage builds a spec with up to two md arrays and two volume groups. Sizes
// keep every PV and raid LV clear of the known gaps.
func genImage(s *source, prefix string) diskCase {
	sp := spec.Spec{Table: pick(s, []string{spec.TableGPT, spec.TableDOS})}
	most := 12
	if sp.Table == spec.TableDOS {
		most = 4
	}
	used := 2
	add := func(mib int, kind string) int {
		used += mib
		sp.Partitions = append(sp.Partitions, spec.Partition{Size: fmt.Sprintf("%dM", mib), Type: kind})
		return len(sp.Partitions)
	}
	lvs := func(pvs int) []spec.LV {
		out := []spec.LV{}
		for i := range s.intn(2) {
			lv := spec.LV{Name: fmt.Sprintf("a%d", i), Size: "8M"}
			if s.bool() {
				lv.Raid = genRaid(s, pvs)
			}
			out = append(out, lv)
		}
		return append(out, spec.LV{Name: "rest"})
	}

	var arrays []string
	for i := range s.intn(3) {
		level := pick(s, []int{0, 1, 4, 5, 6, 10})
		n := mdMinDevs[level] + s.intn(2)
		if len(sp.Partitions)+n > most {
			break
		}
		a := spec.MD{Name: fmt.Sprintf("%s%d", prefix, i), Level: level}
		mib := s.between(12, 24)
		for range n {
			a.Devices = append(a.Devices, add(mib, spec.TypeRAID))
		}
		sp.MD = append(sp.MD, a)
		arrays = append(arrays, a.Name)
	}
	for i := range s.between(1, 2) {
		vg := spec.VG{Name: fmt.Sprintf("%svg%d", prefix, i)}
		if len(arrays) > 0 && s.bool() {
			vg.MDs = []string{arrays[0]}
			arrays = arrays[1:]
		}
		for range s.intn(4) {
			if len(sp.Partitions) == most {
				break
			}
			vg.PVs = append(vg.PVs, add(s.between(24, 64), spec.TypeLVM))
		}
		if len(vg.PVs)+len(vg.MDs) == 0 {
			continue
		}
		vg.LVs = lvs(len(vg.PVs) + len(vg.MDs))
		sp.LVM = append(sp.LVM, vg)
	}
	// Plain partitions in what is left of the table, the last taking the rest.
	for range s.intn(3) {
		if len(sp.Partitions) < most {
			add(s.between(1, 8), pick(s, []string{spec.TypeLinux, spec.TypeEFI, spec.TypeSwap}))
		}
	}
	if len(sp.Partitions) == 0 {
		add(8, spec.TypeLinux)
	}
	if len(sp.Partitions) < most && s.bool() {
		sp.Partitions = append(sp.Partitions, spec.Partition{Type: spec.TypeLinux})
		used += 4
	}
	sp.Size = fmt.Sprintf("%dM", used)
	return diskCase{sp}
}

// buildImage builds c into a new file and returns its path. It skips cases the
// writers document as unsupported or too full.
func buildImage(t *testing.T, c diskCase) string {
	t.Helper()
	if err := c.spec.Validate(); err != nil {
		t.Fatalf("generator made an invalid spec: %v\n%+v", err, c.spec)
	}
	path := filepath.Join(t.TempDir(), "disk.img")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	// Old content must not survive: parity and mirrors rely on zeros.
	if _, err := f.WriteString(strings.Repeat("stale", 1000)); err != nil {
		t.Fatal(err)
	}
	if err := build.Image(f, c.spec, build.Options{SkipFilesystems: true}); err != nil {
		if rejected(err) {
			t.Skipf("does not fit: %v", err)
		}
		t.Fatalf("Image: %v\n%+v", err, c.spec)
	}
	return path
}

// extract copies [start, start+size) of the file at path into a new sparse
// file, as the partition would appear on its own.
func extract(t *testing.T, path string, start, size int64) string {
	t.Helper()
	src, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	out := filepath.Join(t.TempDir(), "part.img")
	dst := sparseFile(t, out, size)
	defer dst.Close()
	buf := make([]byte, 64<<10)
	zero := make([]byte, len(buf))
	for off := int64(0); off < size; off += int64(len(buf)) {
		b := buf[:min(int64(len(buf)), size-off)]
		if _, err := src.ReadAt(b, start+off); err != nil && err != io.EOF {
			t.Fatal(err)
		}
		if string(b) == string(zero[:len(b)]) {
			continue
		}
		if _, err := dst.WriteAt(b, off); err != nil {
			t.Fatal(err)
		}
	}
	return out
}

// FuzzBuildImage builds whole images and has each format's own tool read its
// part: sfdisk the table, mdadm every member, pvck every partition PV.
func FuzzBuildImage(f *testing.F) {
	sfdisk, mdadm, pvck := tool(f, "sfdisk"), tool(f, "mdadm"), tool(f, "pvck")
	for _, data := range randomInputs(20) {
		f.Add(data)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		c := genImage(&source{data}, "t")
		path := buildImage(t, c)
		st, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if st.Size() != c.spec.DiskBytes() {
			t.Errorf("image is %d bytes, want %d", st.Size(), c.spec.DiskBytes())
		}
		// Metadata only: a handful of MiB per partition at the very most.
		used := st.Sys().(*syscall.Stat_t).Blocks * 512
		if limit := int64(len(c.spec.Partitions)+1) * 2 * spec.MiB; used > limit {
			t.Errorf("image occupies %d bytes, want at most %d", used, limit)
		}

		parts := readTable(t, sfdisk, path).PartitionTable.Partitions
		if len(parts) != len(c.spec.Partitions) {
			t.Fatalf("got %d partitions, want %d", len(parts), len(c.spec.Partitions))
		}
		part := func(n int) string { return extract(t, path, parts[n-1].Start*512, parts[n-1].Size*512) }
		for _, a := range c.spec.MD {
			for i, n := range a.Devices {
				got := examineFields(command(t, mdadm, "--examine", part(n)))
				if got["Raid Level"] != fmt.Sprintf("raid%d", a.Level) || !strings.HasSuffix(got["Checksum"], "- correct") ||
					!strings.HasPrefix(got["Device Role"], fmt.Sprintf("Active device %d", i)) {
					t.Errorf("md %s member %d: level %q, role %q, checksum %q", a.Name, i, got["Raid Level"], got["Device Role"], got["Checksum"])
				}
			}
		}
		for _, vg := range c.spec.LVM {
			for _, n := range vg.PVs {
				if out := lvmTool(t, pvck, "--dump", "metadata", part(n)); !strings.Contains(out, vg.Name+" {") {
					t.Errorf("partition %d: pvck does not find vg %s:\n%s", n, vg.Name, out)
				}
			}
		}
	})
}
