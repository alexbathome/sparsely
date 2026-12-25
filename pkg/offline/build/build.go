// Package build turns a spec into a disk image: the partition table, md arrays
// and LVM volume groups, written straight into one sparse file.
package build

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"time"

	"github.com/alexbathome/sparsely/pkg/offline/disk"
	"github.com/alexbathome/sparsely/pkg/offline/lvm"
	"github.com/alexbathome/sparsely/pkg/offline/md"
	"github.com/alexbathome/sparsely/pkg/sparsely/spec"
)

// Image builds s into f, replacing its contents. The result is the disk,
// s.Size bytes long, with every volume empty. f is left in an undefined state
// if Image fails.
func Image(f *os.File, s spec.Spec) error { return ImageWith(f, s, Options{}) }

// Options tune ImageWith. The zero value is valid.
type Options struct {
	// Seed makes every identifier that the spec leaves out reproducible. Nil
	// draws them from crypto/rand. The same spec, seed and Time give the same
	// image, so images that may meet on one machine need different seeds.
	Seed *uint64
	// Time is the creation time in the metadata. Zero means time.Now().
	Time time.Time
}

// seedFor derives the seed of one part of the image, so that no two parts get
// the same identifiers.
func (o Options) seedFor(part string) *uint64 {
	if o.Seed == nil {
		return nil
	}
	sum := sha256.Sum256(fmt.Appendf(nil, "%d %s", *o.Seed, part))
	seed := binary.LittleEndian.Uint64(sum[:])
	return &seed
}

// ImageWith is Image with options.
func ImageWith(f *os.File, s spec.Spec, opt Options) error {
	if err := s.Validate(); err != nil {
		return err
	}
	// Emptying first makes the whole disk read as zeros, which the md and
	// LVM writers rely on for parity and mirrors.
	if err := f.Truncate(0); err != nil {
		return err
	}
	if err := f.Truncate(s.DiskBytes()); err != nil {
		return err
	}

	var diskOptions disk.Options
	if seed := opt.seedFor("disk"); seed != nil {
		var key [32]byte
		binary.LittleEndian.PutUint64(key[:], *seed)
		diskOptions.Random = rand.NewChaCha8(key)
	}
	extents, err := disk.Write(f, s, diskOptions)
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
		a, err := md.Create(cfg, members, md.Options{Seed: opt.seedFor("md " + cfg.Name), Time: opt.Time})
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
			pvs = append(pvs, lvm.Device{W: arrays[name], Size: arrays[name].Size(), StripeWidth: arrays[name].StripeWidth()})
		}
		if _, err := lvm.Create(vg, pvs, lvm.Options{Seed: opt.seedFor("vg " + vg.Name), Time: opt.Time}); err != nil {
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
