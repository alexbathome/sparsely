package fuzz_test

import (
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

// FuzzPvck has LVM's own on-disk parser read every PV. pvck needs no
// privileges because it reads plain files.
func FuzzPvck(f *testing.F) {
	bin := tool(f, "pvck")
	seedLVM(f, 40)
	complaint := regexp.MustCompile(`(?i)\b(bad|invalid|mismatch|incorrect)\b`)
	f.Fuzz(func(t *testing.T, data []byte, seed uint64) {
		c := genVG(&source{data}, defaultLimits)
		v, devs := layout(t, c, seed)
		if v == nil {
			return
		}
		dir := t.TempDir()
		for i, d := range devs {
			path := d.file(t, dir, fmt.Sprintf("pv%d.img", i))
			headers := lvmTool(t, bin, "--dump", "headers", path)
			if m := complaint.FindString(headers); m != "" {
				t.Errorf("pvck says %q:\n%s", m, headers)
			}
			for _, want := range []string{
				"pv_header.pv_uuid " + v.PVs[i].UUID,
				fmt.Sprintf("pv_header.device_size %d\n", c.pvs[i]/512*512),
			} {
				if !strings.Contains(headers, want) {
					t.Errorf("pvck output lacks %q:\n%s", want, headers)
				}
			}
			if meta := lvmTool(t, bin, "--dump", "metadata", path); !strings.Contains(meta, v.Name+" {") {
				t.Errorf("pvck metadata dump lacks the vg:\n%s", meta)
			}
		}
	})
}

// FuzzLVMConfig feeds the VG text to LVM's config parser and checks it reads
// the same values we meant.
func FuzzLVMConfig(f *testing.F) {
	bin := tool(f, "lvm")
	seedLVM(f, 100)
	f.Fuzz(func(t *testing.T, data []byte, seed uint64) {
		c := genVG(&source{data}, defaultLimits)
		v, _ := layout(t, c, seed)
		if v == nil {
			return
		}
		text := strings.TrimRight(string(v.Text()), "\x00")
		lvmTool(t, bin, "lvmconfig", "--config", text, v.Name+"/seqno")
		lv := v.LVs[len(v.LVs)-1]
		if len(lv.Segments) == 0 {
			return // raid LVs have a different shape; the parse above covers them
		}
		base := v.Name + "/logical_volumes/" + lv.Name
		for path, want := range map[string]string{
			base + "/segment_count":                   fmt.Sprintf("segment_count=%d", len(lv.Segments)),
			base + "/segment1/extent_count":           fmt.Sprintf("extent_count=%d", lv.Segments[0].Length/c.extent),
			v.Name + "/extent_size":                   fmt.Sprintf("extent_size=%d", c.extent/512),
			v.Name + "/physical_volumes/pv0/pe_count": fmt.Sprintf("pe_count=%d", v.PVs[0].Extents),
		} {
			if out := lvmTool(t, bin, "lvmconfig", "--config", text, path); !strings.Contains(out, want) {
				t.Errorf("lvmconfig %s: got %q, want %q", path, out, want)
			}
		}
	})
}

// lvmTool runs an LVM program isolated from the host's LVM configuration.
func lvmTool(t *testing.T, args ...string) string {
	t.Helper()
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Env = append(os.Environ(), "LVM_SYSTEM_DIR="+t.TempDir())
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %s: %v\n%s", args[0], args[1], err, out)
	}
	return string(out)
}
