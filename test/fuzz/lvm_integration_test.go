//go:build integration

package fuzz_test

import (
	"bytes"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/alexbathome/sparsely/pkg/offline/lvm"
	"github.com/alexbathome/sparsely/pkg/sparsely/spec"
)

func init() {
	// The fuzzing engine's pipes are inherited by LVM, which warns about each.
	if err := os.Setenv("LVM_SUPPRESS_FD_WARNINGS", "1"); err != nil {
		panic(err)
	}
}

// kernelLimits keeps volumes small. Extents start at 128 KiB so that raid LVs
// are possible, and PVs at 2 MiB, LVM's pv_min_size. What lies below both is a
// known gap with its own targets.
var kernelLimits = lvmLimits{minExtentShift: 17, maxExtentShift: 22, maxPVs: 5, maxLVs: 4, maxExtents: 24, minRaidShift: stripeShift, minPV: 2 * spec.MiB}

// lvmHost is a set of loop devices and an LVM that sees nothing else.
type lvmHost struct {
	bin    string
	loops  []string
	config string
}

// newLVMHost attaches the files at paths and deactivates vg when the test ends.
func newLVMHost(t *testing.T, vg string, paths []string) lvmHost {
	t.Helper()
	h := lvmHost{bin: tool(t, "lvm")}
	var accept strings.Builder
	for _, p := range paths {
		loop := attach(t, p)
		h.loops = append(h.loops, loop)
		fmt.Fprintf(&accept, `"a|^%s$|", `, loop)
	}
	h.config = fmt.Sprintf(`devices { use_devicesfile = 0 filter = [ %[1]s"r|.*|" ] global_filter = [ %[1]s"r|.*|" ] } backup { backup = 0 archive = 0 }`, accept.String())
	settle(t)
	t.Cleanup(func() {
		// Fails harmlessly if the VG was never created.
		if out, err := h.try("vgchange", "-an", vg); err != nil && !strings.Contains(out, "not found") {
			t.Errorf("vgchange -an %s: %v\n%s", vg, err, out)
		}
	})
	return h
}

func (h lvmHost) try(name string, args ...string) (string, error) {
	return try(append([]string{h.bin, name, "--config", h.config}, args...)...)
}

func (h lvmHost) run(t *testing.T, name string, args ...string) string {
	t.Helper()
	out, err := h.try(name, args...)
	if err != nil {
		t.Fatalf("lvm %s %s: %v\n%s", name, strings.Join(args, " "), err, out)
	}
	return out
}

// report returns the rows of an lvs, vgs or pvs report.
func (h lvmHost) report(t *testing.T, name, fields, what string) [][]string {
	t.Helper()
	out := h.run(t, name, "--quiet", "--noheadings", "--units", "b", "--nosuffix", "--separator", "|", "-o", fields, what)
	var rows [][]string
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		// Warnings share the output; report rows have every separator.
		if strings.Count(line, "|") == strings.Count(fields, ",") && !strings.HasPrefix(line, "WARNING") {
			rows = append(rows, strings.Split(line, "|"))
		}
	}
	return rows
}

// placement returns, for each LV, the PV arguments that make lvcreate put it
// where Layout did. The two allocators are allowed to differ, but where one LV
// sits changes what the next can use. A raid LV is restricted to the same PVs.
// A linear LV is given the same extents. A percentage in one piece gets a
// spare extent, so that lvcreate can still choose a larger size and be caught
// doing it.
func (h lvmHost) placement(t *testing.T, c vgCase, v *lvm.VG) map[string][]string {
	t.Helper()
	var total int64
	for _, pv := range v.PVs {
		total += pv.Extents
	}
	got := readLayout(t, v)
	free := total
	out := map[string][]string{}
	for _, lv := range c.vg.LVs {
		if lv.Raid != nil {
			text := got.lvs[lv.Name]
			for _, name := range text.images {
				out[lv.Name] = append(out[lv.Name], h.loops[got.pvOf(t, name)])
			}
			for _, name := range append(append([]string{}, text.images...), text.meta...) {
				free -= got.lvs[name].extents
			}
			continue
		}
		z, err := spec.ParseLVSize(lv.Size)
		if err != nil {
			t.Fatal(err)
		}
		n, err := lvm.ExtentsFor(z, c.extent, total, free)
		if err != nil {
			t.Fatal(err)
		}
		free -= n
		for _, s := range got.lvs[lv.Name].segs {
			k := min(n, s.count)
			if k <= 0 {
				continue
			}
			n -= k
			last := s.first + k - 1
			if z.Extents != "" && n == 0 && len(out[lv.Name]) == 0 && last+1 < v.PVs[s.pv].Extents {
				last++
			}
			out[lv.Name] = append(out[lv.Name], fmt.Sprintf("%s:%d-%d", h.loops[s.pv], s.first, last))
		}
	}
	return out
}

// lvcreate makes c's volume group with real LVM, the way the spec describes it,
// with LVs placed as in place. It returns the first failure.
func (h lvmHost) lvcreate(c vgCase, place map[string][]string) error {
	step := func(name string, args ...string) error {
		out, err := h.try(name, args...)
		if err != nil {
			return fmt.Errorf("lvm %s %s: %w: %s", name, strings.Join(args, " "), err, out)
		}
		return nil
	}
	if err := step("pvcreate", append([]string{"-y"}, h.loops...)...); err != nil {
		return err
	}
	extent := strconv.FormatInt(c.extent/1024, 10) + "k"
	if err := step("vgcreate", append([]string{"-y", "-s", extent, c.vg.Name}, h.loops...)...); err != nil {
		return err
	}
	grow := ""
	for _, lv := range c.vg.LVs {
		args := []string{"-y", "-Wn", "-n", lv.Name}
		z, err := spec.ParseLVSize(lv.Size)
		if err != nil {
			return err
		}
		if z.Extents != "" {
			args = append(args, "-l", z.Extents)
		} else {
			args = append(args, "-L", strconv.FormatInt(z.Bytes, 10)+"b")
		}
		if lv.Raid == nil {
			// Inactive, so no device-mapper device is needed.
			args = append(args, "-an", "-Zn")
		} else {
			stripes, mirrors, err := lv.Raid.Resolve(len(h.loops))
			if err != nil {
				return err
			}
			args = append(args, "--type", lv.Raid.Level)
			switch lv.Raid.Level {
			case "raid0", "raid5", "raid6":
				args = append(args, "-i", strconv.Itoa(stripes), "-I", "64k")
			case "raid1":
				args = append(args, "-m", strconv.Itoa(mirrors))
			case "raid10":
				args = append(args, "-i", strconv.Itoa(stripes), "-m", strconv.Itoa(mirrors), "-I", "64k")
			}
		}
		args = append(append(args, c.vg.Name), place[lv.Name]...)
		if err := step("lvcreate", args...); err != nil {
			return err
		}
		if lv.Grow {
			grow = c.vg.Name + "/" + lv.Name
		}
	}
	if grow != "" {
		out, err := h.try("vgs", "--noheadings", "-o", "vg_free_count", c.vg.Name)
		if err != nil {
			return fmt.Errorf("lvm vgs: %w: %s", err, out)
		}
		if f := strings.Fields(out); len(f) > 0 && f[len(f)-1] != "0" {
			return step("lvextend", "-y", "-l", "+100%FREE", grow)
		}
	}
	return nil
}

// skipSmallRaid skips a case with a raid LV under the region size, which the
// kernel will not load (FuzzRaidRegionSize).
func skipSmallRaid(t *testing.T, c vgCase, v *lvm.VG) {
	t.Helper()
	for i, lv := range v.LVs {
		if r := c.vg.LVs[i].Raid; r != nil && r.Level != "raid0" && lv.Size < raidRegion {
			t.Skip("known gap: a raid LV smaller than the 2 MiB region size does not activate")
		}
	}
}

// mirrorUnderOneExtent reports whether c has a raid1 or raid10 LV whose
// percentage of the VG is fewer extents than it has copies.
func mirrorUnderOneExtent(c vgCase) bool {
	var total int64
	for _, size := range c.pvs {
		total += (size - spec.MiB) / c.extent
	}
	for _, lv := range c.vg.LVs {
		if lv.Raid == nil || (lv.Raid.Level != "raid1" && lv.Raid.Level != "raid10") {
			continue
		}
		z, err := spec.ParseLVSize(lv.Size)
		if err != nil || z.Extents == "" {
			continue
		}
		_, mirrors, err := lv.Raid.Resolve(len(c.pvs))
		if n, err2 := lvm.ExtentsFor(z, c.extent, total, total); err == nil && err2 == nil && n < int64(mirrors+1) {
			return true
		}
	}
	return false
}

// pvImages creates the empty sparse files of c's PVs.
func pvImages(t *testing.T, c vgCase) []string {
	t.Helper()
	dir := t.TempDir()
	var paths []string
	for i, size := range c.pvs {
		p := filepath.Join(dir, fmt.Sprintf("pv%d.img", i))
		if err := sparseFile(t, p, size).Close(); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, p)
	}
	return paths
}

// FuzzLVCreateParity builds the same spec with lvcreate and with Layout. Both
// must accept or both refuse it, with the same PV extent counts, LV sizes and
// free space. Where the extents sit may differ.
func FuzzLVCreateParity(f *testing.F) {
	requireRoot(f)
	seedLVM(f, 40)
	f.Fuzz(func(t *testing.T, data []byte, seed uint64) {
		c := genVG(&source{data}, kernelLimits)
		c.vg.Name = uniqueName()
		if err := c.spec().Validate(); err != nil {
			t.Fatalf("invalid spec: %v (%v)", err, c)
		}

		var pvs []lvm.Device
		for _, size := range c.pvs {
			pvs = append(pvs, lvm.Device{W: newMemDev(size), Size: size})
		}
		v, ourErr := lvm.Layout(c.vg, pvs, lvm.Options{ExtentSize: c.extent, Seed: &seed, Time: fixedTime})
		if ourErr != nil {
			if strings.Contains(ourErr.Error(), "raid10 supports only 1 mirror") {
				t.Skip("documented limitation")
			}
			if !rejected(ourErr) {
				t.Fatalf("Layout (%v): %v", c, ourErr)
			}
		}

		h := newLVMHost(t, c.vg.Name, pvImages(t, c))
		var place map[string][]string
		if ourErr == nil {
			skipSmallRaid(t, c, v)
			place = h.placement(t, c, v)
		}
		lvmErr := h.lvcreate(c, place)
		if ourErr != nil && lvmErr == nil && mirrorUnderOneExtent(c) {
			t.Skip("known gap: a mirrored raid percentage that comes to less than one extent per image is refused, where lvcreate rounds up")
		}
		if (ourErr == nil) != (lvmErr == nil) {
			t.Fatalf("disagreement on %v\nsparsely: %v\nlvm: %v", c, ourErr, lvmErr)
		}
		if ourErr != nil {
			return
		}

		for i, pv := range v.PVs {
			rows := h.report(t, "pvs", "pe_start,pv_pe_count", h.loops[i])
			if len(rows) != 1 || rows[0][0] != fmt.Sprint(pv.Start) || rows[0][1] != fmt.Sprint(pv.Extents) {
				t.Errorf("pv%d: lvm %v, sparsely start %d and %d extents (%v)", i, rows, pv.Start, pv.Extents, c)
			}
		}
		sizes := map[string]string{}
		for _, row := range h.report(t, "lvs", "lv_name,lv_size", c.vg.Name) {
			sizes[row[0]] = row[1]
		}
		for _, lv := range v.LVs {
			if sizes[lv.Name] != fmt.Sprint(lv.Size) {
				t.Errorf("%s: lvm %s bytes, sparsely %d (%v)", lv.Name, sizes[lv.Name], lv.Size, c)
			}
		}
		// Free space covers what raid images and metadata took.
		var free int64
		for _, pv := range v.PVs {
			free += pv.Extents
		}
		for _, lv := range readLayout(t, v).lvs {
			for _, s := range lv.segs {
				free -= s.count
			}
		}
		rows := h.report(t, "vgs", "vg_free_count", c.vg.Name)
		if len(rows) != 1 || rows[0][0] != fmt.Sprint(free) {
			t.Errorf("free extents: lvm %v, sparsely %d (%v)", rows, free, c)
		}
	})
}

// FuzzLVMActivates writes a VG and data into its LVs offline, then has LVM and
// the kernel activate it: they must read the same bytes, find raid arrays in
// sync, and be able to change the metadata.
func FuzzLVMActivates(f *testing.F) {
	requireRoot(f)
	seedLVM(f, 30)
	f.Fuzz(func(t *testing.T, data []byte, seed uint64) {
		c := genVG(&source{data}, kernelLimits)
		c.vg.Name = uniqueName()
		paths := pvImages(t, c)
		var pvs []lvm.Device
		for i, p := range paths {
			file, err := os.OpenFile(p, os.O_RDWR, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer file.Close()
			pvs = append(pvs, lvm.Device{W: file, Size: c.pvs[i]})
		}
		v, err := lvm.Create(c.vg, pvs, lvm.Options{ExtentSize: c.extent, Seed: &seed})
		if err != nil {
			if rejected(err) {
				return
			}
			t.Fatalf("Create (%v): %v", c, err)
		}
		skipSmallRaid(t, c, v)
		r := rand.NewChaCha8([32]byte{byte(seed)})
		want := map[string][]byte{}
		for _, lv := range v.LVs {
			b := make([]byte, lv.Size)
			// The start, the end and across the middle.
			n := min(lv.Size/3, 200_000)
			for _, off := range []int64{0, lv.Size/2 - n/2, lv.Size - n} {
				// Read never fails.
				_, _ = r.Read(b[off : off+n])
				if _, err := lv.WriterAt().WriteAt(b[off:off+n], off); err != nil {
					t.Fatalf("%s: %v (%v)", lv.Name, err, c)
				}
			}
			want[lv.Name] = b
		}

		h := newLVMHost(t, v.Name, paths)
		h.run(t, "vgck", v.Name)
		h.run(t, "vgchange", "-ay", v.Name)
		settle(t)
		for i, lv := range v.LVs {
			dev, err := os.Open("/dev/" + v.Name + "/" + lv.Name)
			if err != nil {
				t.Fatal(err)
			}
			got, err := io.ReadAll(dev)
			if cerr := dev.Close(); cerr != nil {
				t.Fatal(cerr)
			}
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, want[lv.Name]) {
				t.Errorf("%s: kernel reads %d bytes that differ from the %d written (%v)", lv.Name, len(got), len(want[lv.Name]), c)
			}
			if r := c.vg.LVs[i].Raid; r != nil && r.Level != "raid0" {
				h.scrub(t, v.Name+"/"+lv.Name)
			}
		}
		// LVM must be able to commit on top of our metadata.
		h.run(t, "vgchange", "--addtag", "fuzz", v.Name)
		h.run(t, "vgck", v.Name)
	})
}

// scrub has the kernel check every copy and parity block of a raid LV.
func (h lvmHost) scrub(t *testing.T, lv string) {
	t.Helper()
	field := func(name string) string {
		rows := h.report(t, "lvs", name, lv)
		if len(rows) != 1 {
			t.Fatalf("lvs %s: %v", name, rows)
		}
		return rows[0][0]
	}
	if got := field("sync_percent"); got != "100.00" {
		t.Errorf("%s: sync_percent = %s on activation", lv, got)
	}
	h.run(t, "lvchange", "--syncaction", "check", lv)
	for deadline := time.Now().Add(time.Minute); field("raid_sync_action") != "idle"; {
		if time.Now().After(deadline) {
			t.Fatalf("%s: check did not finish", lv)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if got := field("raid_mismatch_count"); got != "0" {
		t.Errorf("%s: %s mismatched sectors", lv, got)
	}
}
