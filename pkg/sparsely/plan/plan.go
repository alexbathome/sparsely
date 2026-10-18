// Package plan turns a validated spec into the exact commands that produce it.
package plan

import (
	"fmt"
	"strings"

	"github.com/alexbathome/sparsely/pkg/sparsely/spec"
)

// Step is one command to run. Wait lists device nodes that the command
// creates and that must exist before the next step starts (partition and LV
// nodes appear asynchronously).
type Step struct {
	Args  []string
	Stdin string
	Wait  []string
}

func (s Step) String() string { return strings.Join(s.Args, " ") }

// PartitionDevice is the device node of the 1-based partition n on loopDev.
func PartitionDevice(loopDev string, n int) string { return fmt.Sprintf("%sp%d", loopDev, n) }

// Build returns the ordered steps that create sp on loopDev. sp must be valid.
func Build(sp spec.Spec, loopDev string) []Step {
	var steps []Step

	if len(sp.Partitions) > 0 {
		table := sp.Table
		if table == "" {
			table = spec.TableGPT
		}
		var script strings.Builder
		fmt.Fprintf(&script, "label: %s\n", table)
		var nodes []string
		for i, p := range sp.Partitions {
			size := ""
			if b := p.Bytes(); b > 0 {
				size = fmt.Sprint(b / 512)
			}
			fmt.Fprintf(&script, ",%s,%s\n", size, sfdiskType(table, p.Type))
			nodes = append(nodes, PartitionDevice(loopDev, i+1))
		}
		steps = append(steps, Step{Args: []string{"sfdisk", "--quiet", loopDev}, Stdin: script.String(), Wait: nodes})
	}

	for i, p := range sp.Partitions {
		dev := PartitionDevice(loopDev, i+1)
		switch {
		case p.Type == spec.TypeSwap:
			args := []string{"mkswap", "-q"}
			if p.Label != "" {
				args = append(args, "-L", p.Label)
			}
			steps = append(steps, Step{Args: append(args, dev)})
		case p.FS != "":
			steps = append(steps, Step{Args: mkfs(p.FS, p.Label, dev)})
		}
	}

	for _, md := range sp.MD {
		dev := MDDevice(md.Name)
		args := []string{"mdadm", "--create", dev, "--run", "--assume-clean", "--bitmap=none",
			"--metadata=1.2", "--name=" + md.Name, fmt.Sprintf("--level=%d", md.Level),
			fmt.Sprintf("--raid-devices=%d", len(md.Devices))}
		for _, n := range md.Devices {
			args = append(args, PartitionDevice(loopDev, n))
		}
		steps = append(steps, Step{Args: args, Wait: []string{dev}})
		if md.FS != "" {
			steps = append(steps, Step{Args: mkfs(md.FS, md.Label, dev)})
		}
	}

	for _, vg := range sp.LVM {
		var pvs []string
		for _, n := range vg.PVs {
			pvs = append(pvs, PartitionDevice(loopDev, n))
		}
		for _, name := range vg.MDs {
			pvs = append(pvs, MDDevice(name))
		}
		steps = append(steps, Step{Args: append([]string{"pvcreate", "--yes"}, pvs...)})
		steps = append(steps, Step{Args: append([]string{"vgcreate", vg.Name}, pvs...)})

		// Create every LV, then grow, then format, so a grown LV is formatted
		// at its final size.
		for _, lv := range vg.LVs {
			steps = append(steps, Step{Args: lvcreate(vg, lv, len(pvs)), Wait: []string{lvDevice(vg, lv)}})
		}
		for _, lv := range vg.LVs {
			if lv.Grow {
				steps = append(steps, Step{Args: []string{"lvextend", "--extents", "+100%FREE", vg.Name + "/" + lv.Name}})
			}
		}
		for _, lv := range vg.LVs {
			if lv.FS != "" {
				steps = append(steps, Step{Args: mkfs(lv.FS, lv.Label, lvDevice(vg, lv))})
			}
		}
	}
	return steps
}

// MDDevice is the stable device path of the md array called name.
func MDDevice(name string) string { return "/dev/md/" + name }

func lvDevice(vg spec.VG, lv spec.LV) string { return "/dev/" + vg.Name + "/" + lv.Name }

func lvcreate(vg spec.VG, lv spec.LV, pvs int) []string {
	args := []string{"lvcreate", "--yes", "--name", lv.Name}
	sz, _ := spec.ParseLVSize(lv.Size)
	if sz.Extents != "" {
		args = append(args, "--extents", sz.Extents)
	} else {
		args = append(args, "--size", fmt.Sprintf("%dm", sz.Bytes/spec.MiB))
	}
	if lv.Raid != nil {
		stripes, mirrors, _ := lv.Raid.Resolve(pvs)
		args = append(args, "--type", lv.Raid.Level)
		if stripes > 0 {
			args = append(args, "--stripes", fmt.Sprint(stripes))
		}
		if mirrors > 0 {
			args = append(args, "--mirrors", fmt.Sprint(mirrors))
		}
		if lv.Raid.Level != "raid0" {
			// Nothing has been written, so skip the initial sync.
			args = append(args, "--nosync")
		}
	}
	return append(args, vg.Name)
}

func sfdiskType(table, t string) string {
	if table == spec.TableDOS {
		return map[string]string{spec.TypeLinux: "83", spec.TypeEFI: "ef", spec.TypeLVM: "8e", spec.TypeSwap: "82", spec.TypeRAID: "fd"}[t]
	}
	return map[string]string{spec.TypeLinux: "L", spec.TypeEFI: "U", spec.TypeLVM: "V", spec.TypeSwap: "S", spec.TypeRAID: "R"}[t]
}

func mkfs(fs, label, dev string) []string {
	args := []string{"mkfs." + fs}
	switch fs {
	case "ext4", "xfs", "btrfs":
		args = append(args, "-q")
		if fs == "ext4" {
			// The image starts as zeros. Zeroing the journal and inode tables
			// through the loop device would allocate them in the backing file.
			args = append(args, "-E", "lazy_itable_init=1,lazy_journal_init=1")
		}
		if label != "" {
			args = append(args, "-L", label)
		}
	case "vfat":
		if label != "" {
			args = append(args, "-n", label)
		}
	}
	return append(args, dev)
}
