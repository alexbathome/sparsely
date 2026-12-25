// Package volume finds the places in a disk image that can hold data (the
// partitions, md arrays and logical volumes) by reading what is on the disk,
// and copies data into them.
package volume

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/alexbathome/sparsely/pkg/offline/disk"
	"github.com/alexbathome/sparsely/pkg/offline/lvm"
	"github.com/alexbathome/sparsely/pkg/offline/md"
)

// Storage is the random access an image and its volumes offer.
type Storage interface {
	io.ReaderAt
	io.WriterAt
}

// Volume is one place data can go.
type Volume struct {
	// Name is "p<N>" for a partition, "md/<array>" for an md array and
	// "<vg>/<lv>" for a logical volume.
	Name string
	Size int64
	// Holds says what is built on the volume, making it unwritable: writing
	// there would destroy that. It is empty for a writable volume.
	Holds string

	data Storage
}

// Find returns the volumes of the disk image d, which is size bytes long.
func Find(d Storage, size int64) ([]Volume, error) {
	parts, err := disk.Read(d, size)
	if err != nil {
		return nil, err
	}
	var vols []Volume
	var pvs []lvm.Found
	// examinePV notes v as a PV if it is one.
	examinePV := func(v *Volume) (bool, error) {
		f, err := lvm.Examine(v.data)
		if errors.Is(err, lvm.ErrNoLabel) {
			return false, nil
		}
		if err != nil {
			return false, fmt.Errorf("%s: %w", v.Name, err)
		}
		pvs = append(pvs, f)
		v.Holds = "an LVM physical volume"
		return true, nil
	}

	arrays := map[[16]byte][]md.OpenMember{}
	var order [][16]byte
	for _, p := range parts {
		v := Volume{Name: "p" + strconv.Itoa(p.Number), Size: p.Size, data: window{d, p.Start, p.Size}}
		isPV, err := examinePV(&v)
		if err != nil {
			return nil, err
		}
		if !isPV {
			m, err := md.Examine(v.data)
			switch {
			case errors.Is(err, md.ErrNoSuperblock):
			case err != nil:
				return nil, fmt.Errorf("%s: %w", v.Name, err)
			default:
				v.Holds = "a member of md/" + m.Name
				if arrays[m.SetUUID] == nil {
					order = append(order, m.SetUUID)
				}
				arrays[m.SetUUID] = append(arrays[m.SetUUID], md.OpenMember{Member: m, RW: v.data})
			}
		}
		vols = append(vols, v)
	}

	for _, id := range order {
		a, err := md.Open(arrays[id])
		if err != nil {
			return nil, err
		}
		v := Volume{Name: "md/" + arrays[id][0].Name, Size: a.Size(), data: a}
		if _, err := examinePV(&v); err != nil {
			return nil, err
		}
		vols = append(vols, v)
	}

	vgs, err := lvm.Open(pvs)
	if err != nil {
		return nil, err
	}
	for _, vg := range vgs {
		lvs := slices.Clone(vg.LVs)
		slices.SortStableFunc(lvs, func(a, b *lvm.LV) int { return cmp.Compare(a.Name, b.Name) })
		for _, lv := range lvs {
			data, err := lv.Storage()
			if err != nil {
				return nil, err
			}
			vols = append(vols, Volume{Name: vg.Name + "/" + lv.Name, Size: lv.Size, data: data})
		}
	}
	return vols, nil
}

// Lookup returns the writable volume called name.
func Lookup(vols []Volume, name string) (Volume, error) {
	var found []Volume
	var names []string
	for _, v := range vols {
		if v.Name == name {
			found = append(found, v)
		}
		if v.Holds == "" {
			names = append(names, v.Name)
		}
	}
	switch {
	case len(found) == 0:
		return Volume{}, fmt.Errorf("no volume %q; this image has %s", name, strings.Join(names, ", "))
	case len(found) > 1:
		return Volume{}, fmt.Errorf("volume name %q is ambiguous", name)
	case found[0].Holds != "":
		return Volume{}, fmt.Errorf("%s is %s; writing to it would destroy that", name, found[0].Holds)
	}
	return found[0], nil
}

// ReadAt implements io.ReaderAt on the volume.
func (v Volume) ReadAt(p []byte, off int64) (int, error) { return v.data.ReadAt(p, off) }

const (
	copySize  = 1 << 20
	blockSize = 4096
)

// Fill copies src to the start of the volume and returns the number of bytes
// copied. Blocks of the image that already match are not written, which keeps
// it sparse. It fails if src is longer than the volume, after filling it.
func (v Volume) Fill(src io.Reader) (int64, error) {
	if v.Holds != "" {
		return 0, fmt.Errorf("%s is %s; writing to it would destroy that", v.Name, v.Holds)
	}
	buf := make([]byte, copySize)
	var done int64
	for {
		n, err := io.ReadFull(src, buf)
		if int64(n) > v.Size-done {
			return done, fmt.Errorf("source is larger than %s (%d bytes)", v.Name, v.Size)
		}
		if n > 0 {
			if _, err := v.data.WriteAt(buf[:n], done); err != nil {
				return done, fmt.Errorf("write %s: %w", v.Name, err)
			}
			done += int64(n)
		}
		switch {
		case errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF):
			return done, nil
		case err != nil:
			return done, fmt.Errorf("read source: %w", err)
		}
	}
}

// window is a part of a disk, addressed from its own start.
type window struct {
	d           Storage
	start, size int64
}

var errOutside = errors.New("volume: access outside the partition")

func (w window) inside(n int, off int64) bool {
	return off >= 0 && off <= w.size && int64(n) <= w.size-off
}

func (w window) ReadAt(p []byte, off int64) (int, error) {
	if !w.inside(len(p), off) {
		return 0, errOutside
	}
	return w.d.ReadAt(p, w.start+off)
}

// WriteAt writes only the blocks that differ from what the disk holds. The
// comparison belongs here, below md and LVM, where each copy of the data and
// each parity block is seen by itself.
func (w window) WriteAt(p []byte, off int64) (int, error) {
	if !w.inside(len(p), off) {
		return 0, errOutside
	}
	off += w.start
	old := make([]byte, len(p))
	if n, err := w.d.ReadAt(old, off); n < len(old) {
		return 0, fmt.Errorf("read back: %w", err)
	}
	for done := 0; done < len(p); {
		pos := off + int64(done)
		// Blocks are aligned on the disk, so that holes in it stay whole.
		end := min(done+int(blockSize-pos%blockSize), len(p))
		if !bytes.Equal(p[done:end], old[done:end]) {
			if n, err := w.d.WriteAt(p[done:end], pos); err != nil {
				return done + n, err
			}
		}
		done = end
	}
	return len(p), nil
}
