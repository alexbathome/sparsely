// Package build turns a spec into a disk image: the partition table, md arrays
// and LVM volume groups, written straight into one sparse file.
package build

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/alexbathome/sparsely/pkg/offline/disk"
	"github.com/alexbathome/sparsely/pkg/offline/lvm"
	"github.com/alexbathome/sparsely/pkg/offline/md"
	"github.com/alexbathome/sparsely/pkg/sparsely/spec"
)

// Options tune Image. The zero value is valid.
type Options struct {
	// SkipFilesystems builds the layout of a spec that asks for filesystems or
	// swap, leaving those volumes empty. Without it such a spec is an error.
	SkipFilesystems bool
}

// Filesystems lists the volumes of s that ask for a filesystem or swap area,
// neither of which can be written yet.
func Filesystems(s spec.Spec) []string {
	var out []string
	add := func(where, fs string) {
		if fs != "" {
			out = append(out, where+" ("+fs+")")
		}
	}
	for i, p := range s.Partitions {
		where := fmt.Sprintf("partition %d", i+1)
		if p.Type == spec.TypeSwap {
			add(where, "swap")
		}
		add(where, p.FS)
	}
	for _, a := range s.MD {
		add("md "+a.Name, a.FS)
	}
	for _, vg := range s.LVM {
		for _, lv := range vg.LVs {
			add(vg.Name+"/"+lv.Name, lv.FS)
		}
	}
	return out
}

// Image builds s into f, replacing its contents. The result is the disk,
// s.Size bytes long. f is left in an undefined state if Image fails.
func Image(f *os.File, s spec.Spec, opt Options) error {
	if err := s.Validate(); err != nil {
		return err
	}
	if fs := Filesystems(s); len(fs) > 0 && !opt.SkipFilesystems {
		return fmt.Errorf("build cannot make filesystems or swap; skip them and fill them with `sparsely write`: %s", strings.Join(fs, ", "))
	}
	// Emptying first makes the whole disk read as zeros, which the md and
	// LVM writers rely on for parity and mirrors.
	if err := f.Truncate(0); err != nil {
		return err
	}
	if err := f.Truncate(s.DiskBytes()); err != nil {
		return err
	}

	extents, err := disk.Write(f, s)
	if err != nil {
		return err
	}
	// partition returns the 1-based partition n.
	partition := func(n int) section {
		e := extents[n-1]
		return section{f: f, start: e.Start, size: e.Size}
	}

	arrays := map[string]*md.Array{}
	for _, cfg := range s.MD {
		var members []md.Device
		for _, n := range cfg.Devices {
			p := partition(n)
			members = append(members, md.Device{RW: p, Size: p.size})
		}
		a, err := md.Create(cfg, members, md.Options{})
		if err != nil {
			return err
		}
		arrays[cfg.Name] = a
	}
	for _, vg := range s.LVM {
		var pvs []lvm.Device
		for _, n := range vg.PVs {
			p := partition(n)
			pvs = append(pvs, lvm.Device{W: p, Size: p.size})
		}
		for _, name := range vg.MDs {
			pvs = append(pvs, lvm.Device{W: arrays[name], Size: arrays[name].Size()})
		}
		if _, err := lvm.Create(vg, pvs, lvm.Options{}); err != nil {
			return err
		}
	}
	return nil
}

// section is a partition of the image file, addressed from its own start.
type section struct {
	f           *os.File
	start, size int64
}

var errOutside = errors.New("build: access outside the partition")

func (s section) inside(n int, off int64) bool {
	return off >= 0 && off <= s.size && int64(n) <= s.size-off
}

// ReadAt implements io.ReaderAt.
func (s section) ReadAt(p []byte, off int64) (int, error) {
	if !s.inside(len(p), off) {
		return 0, errOutside
	}
	return s.f.ReadAt(p, s.start+off)
}

// WriteAt implements io.WriterAt.
func (s section) WriteAt(p []byte, off int64) (int, error) {
	if !s.inside(len(p), off) {
		return 0, errOutside
	}
	return s.f.WriteAt(p, s.start+off)
}

var _ interface {
	io.ReaderAt
	io.WriterAt
} = section{}
