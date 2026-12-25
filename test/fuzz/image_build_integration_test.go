//go:build integration

package fuzz_test

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/alexbathome/sparsely/internal/mdtest"
)

// FuzzBuiltImageComesUp partition-scans a built image and has the kernel
// assemble its arrays and activate its volume groups.
func FuzzBuiltImageComesUp(f *testing.F) {
	requireRoot(f)
	mdadm := tool(f, "mdadm")
	for _, data := range randomInputs(20) {
		f.Add(data)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		c := genImage(&source{data}, uniqueName()+"_")
		path := buildImage(t, c)

		loop := command(t, tool(t, "losetup"), "--find", "--show", "--partscan", path)
		t.Cleanup(func() { command(t, tool(t, "losetup"), "--detach", loop) })
		var parts []string
		for i := range c.spec.Partitions {
			parts = append(parts, fmt.Sprintf("%sp%d", loop, i+1))
		}
		stopHolders(t, parts)

		h := lvmHost{bin: tool(t, "lvm")}
		var accept strings.Builder
		for _, vg := range c.spec.LVM {
			for _, n := range vg.PVs {
				fmt.Fprintf(&accept, `"a|^%s$|", `, parts[n-1])
			}
		}
		arrays := map[string]string{}
		for _, a := range c.spec.MD {
			dev := mdtest.FreeArray(t)
			args := []string{mdadm, "--assemble", dev}
			for _, n := range a.Devices {
				args = append(args, parts[n-1])
			}
			command(t, args...)
			t.Cleanup(func() { command(t, mdadm, "--stop", dev) })
			arrays[a.Name] = dev
			fmt.Fprintf(&accept, `"a|^%s$|", `, dev)
			settle(t)
			if a.Level != 0 {
				if n := mismatches(t, dev); n != "0" {
					t.Errorf("md %s: %s mismatched sectors", a.Name, n)
				}
			}
		}
		h.config = fmt.Sprintf(`devices { use_devicesfile = 0 filter = [ %[1]s"r|.*|" ] global_filter = [ %[1]s"r|.*|" ] } backup { backup = 0 archive = 0 }`, accept.String())

		// Registered after the arrays and the loop, so it runs before them.
		t.Cleanup(func() {
			for _, vg := range c.spec.LVM {
				if out, err := h.try("vgchange", "-an", vg.Name); err != nil {
					t.Errorf("vgchange -an %s: %v\n%s", vg.Name, err, out)
				}
			}
		})
		for _, vg := range c.spec.LVM {
			h.run(t, "vgck", vg.Name)
			h.run(t, "vgchange", "-ay", vg.Name)
			settle(t)
			for _, lv := range vg.LVs {
				if _, err := os.Stat("/dev/" + vg.Name + "/" + lv.Name); err != nil {
					t.Errorf("%s/%s did not activate: %v", vg.Name, lv.Name, err)
				}
				if lv.Raid != nil && lv.Raid.Level != "raid0" {
					h.scrub(t, vg.Name+"/"+lv.Name)
				}
			}
		}
	})
}
