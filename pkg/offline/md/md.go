// Package md creates Linux md arrays (version 1.2 superblocks) straight in
// byte-addressable devices, with no kernel md driver and no privileges.
//
// RAID levels 0, 1, 4, 5, 6 and 10 are supported, with mdadm's default
// layouts. Arrays are created clean, without a bitmap.
package md

import (
	"bytes"
	crand "crypto/rand"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"slices"
	"time"

	"github.com/alexbathome/sparsely/pkg/sparsely/spec"
)

const (
	// DefaultChunkSize is mdadm's default chunk size.
	DefaultChunkSize = 512 << 10
	// DataStart is where the array data begins on every member.
	DataStart = 1 * spec.MiB

	layoutLeftSymmetric = 2     // RAID 5 and 6
	layoutNear2         = 0x102 // RAID 10
)

// Storage is the random access a member device needs.
type Storage interface {
	io.ReaderAt
	io.WriterAt
}

// Device is a member to be written. Its data area, from DataStart on, must
// read as zeros: that is what makes a new array's parity and mirrors correct.
type Device struct {
	RW   Storage
	Size int64 // bytes
}

// Options tune Create. The zero value is valid.
type Options struct {
	// ChunkSize is in bytes: a power of two of at least 4 KiB. Zero means
	// DefaultChunkSize. RAID 1 has no chunks and ignores it.
	ChunkSize int64
	// Seed makes the UUIDs reproducible. Nil draws them from crypto/rand.
	Seed *uint64
	// Time is the creation time. Zero means time.Now().
	Time time.Time
	// Homehost, if set, prefixes the array name as mdadm does, so that the
	// host of that name assembles it as /dev/md/<name>.
	Homehost string
}

// Array is an md array on its members. Reads and writes are addressed by array
// offset and keep mirrors and parity up to date. It is not safe for concurrent
// use.
type Array struct {
	level       int
	zeroRestart bool // RAID 6 layout; see Geometry
	chunk       int64
	start       int64 // of the data on every member
	size        int64
	members     []Storage
}

// Size is the capacity of the array in bytes.
func (a *Array) Size() int64 { return a.size }

// StripeWidth is how much data one full stripe holds, in bytes: the I/O size
// the kernel reports as optimal for the array. It is zero for RAID 1, which
// has no stripes.
func (a *Array) StripeWidth() int64 {
	n := int64(len(a.members))
	switch a.level {
	case 0:
		return a.chunk * n
	case 4, 5:
		return a.chunk * (n - 1)
	case 6:
		return a.chunk * (n - 2)
	case 10:
		// Two copies on an odd number of members only line up every two rows.
		if n%2 == 0 {
			n /= 2
		}
		return a.chunk * n
	}
	return 0
}

// Create writes the superblocks of the array described by cfg onto devs, which
// are in the order of cfg.Devices.
func Create(cfg spec.MD, devs []Device, opt Options) (*Array, error) {
	fail := func(format string, args ...any) (*Array, error) {
		return nil, fmt.Errorf("md %s: "+format, append([]any{cfg.Name}, args...)...)
	}
	minDevs, ok := map[int]int{0: 2, 1: 2, 4: 3, 5: 3, 6: 4, 10: 2}[cfg.Level]
	if !ok {
		return fail("unsupported level %d", cfg.Level)
	}
	n := len(devs)
	if n != len(cfg.Devices) || n < minDevs || n > maxDev {
		return fail("level %d with %d listed devices got %d", cfg.Level, len(cfg.Devices), n)
	}

	chunk := opt.ChunkSize
	if chunk == 0 {
		chunk = DefaultChunkSize
	}
	if chunk < 4096 || chunk&(chunk-1) != 0 {
		return fail("chunk size %d must be a power of two of at least 4 KiB", chunk)
	}

	smallest := int64(math.MaxInt64)
	for i, d := range devs {
		if d.RW == nil {
			return fail("device %d has no storage", i)
		}
		smallest = min(smallest, d.Size)
	}
	unit := chunk
	if cfg.Level == 1 {
		unit = 4096
	}
	perDev := (smallest - DataStart) / unit * unit
	if perDev <= 0 {
		return fail("devices need at least %d bytes, smallest is %d", DataStart+unit, smallest)
	}

	a := &Array{level: cfg.Level, chunk: chunk, start: DataStart}
	if cfg.Level == 1 {
		a.chunk = perDev // one chunk per device: every offset maps to itself
	}
	switch cfg.Level {
	case 0:
		a.size = perDev * int64(n)
	case 1:
		a.size = perDev
	case 4, 5:
		a.size = perDev * int64(n-1)
	case 6:
		a.size = perDev * int64(n-2)
	case 10:
		a.size = perDev / chunk * int64(n) / 2 * chunk
	}

	name := cfg.Name
	if opt.Homehost != "" {
		name = opt.Homehost + ":" + name
	}
	if len(name) > 32 {
		return fail("array name %q is longer than 32 bytes", name)
	}
	if opt.Time.IsZero() {
		opt.Time = time.Now()
	}
	random, err := randomSource(opt.Seed)
	if err != nil {
		return fail("%w", err)
	}

	sb := superblock{
		Magic:        sbMagic,
		MajorVersion: sbMajor,
		CTime:        uint64(opt.Time.Unix()),
		UTime:        uint64(opt.Time.Unix()),
		Level:        uint32(cfg.Level),
		Size:         uint64(perDev / sectorSize),
		RaidDisks:    uint32(n),
		DataOffset:   DataStart / sectorSize,
		SuperOffset:  sbSector,
		ResyncOffset: math.MaxUint64, // clean
		MaxDev:       maxDev,
	}
	switch cfg.Level {
	case 5, 6:
		sb.Layout = layoutLeftSymmetric
	case 10:
		sb.Layout = layoutNear2
	}
	if cfg.Level != 1 {
		sb.ChunkSize = uint32(chunk / sectorSize)
	}
	copy(sb.SetName[:], name)
	if _, err := io.ReadFull(random, sb.SetUUID[:]); err != nil {
		return fail("uuid: %w", err)
	}
	for i := range sb.DevRoles {
		sb.DevRoles[i] = roleSpare
		if i < n {
			sb.DevRoles[i] = uint16(i)
		}
	}

	for i, d := range devs {
		sb.DevNumber = uint32(i)
		if _, err := io.ReadFull(random, sb.DeviceUUID[:]); err != nil {
			return fail("uuid: %w", err)
		}
		// RAID 0 takes each member's size from data_size, so it must be the
		// common size; the other levels use size.
		sb.DataSize = uint64((d.Size - DataStart) / sectorSize)
		if cfg.Level == 0 {
			sb.DataSize = sb.Size
		}
		b, err := sb.marshal()
		if err != nil {
			return fail("%w", err)
		}
		// Clear everything before the data, so no stale metadata survives.
		head := make([]byte, sbSector*sectorSize+4096)
		copy(head[sbSector*sectorSize:], b)
		if _, err := d.RW.WriteAt(head, 0); err != nil {
			return fail("write superblock of device %d: %w", i, err)
		}
		a.members = append(a.members, d.RW)
	}
	return a, nil
}

func randomSource(seed *uint64) (io.Reader, error) {
	if seed == nil {
		return crand.Reader, nil
	}
	var key [32]byte
	for i := range 8 {
		key[i] = byte(*seed >> (8 * i))
	}
	return rand.NewChaCha8(key), nil
}

// location says where one chunk-bounded run of array bytes lives.
type location struct {
	data []int // members holding a copy of the data
	p, q int   // parity members, or -1
	exp  int   // power of the generator for this data chunk in Q
	off  int64 // byte offset within each member's data area
}

// locate maps an array offset to its members.
func (a *Array) locate(off int64) location {
	n := len(a.members)
	c, within := off/a.chunk, off%a.chunk
	loc := location{p: -1, q: -1}
	row := c
	switch a.level {
	case 0:
		loc.data, row = []int{int(c % int64(n))}, c/int64(n)
	case 1:
		for i := range n {
			loc.data = append(loc.data, i)
		}
	case 10: // near=2: the two copies are adjacent in a row-major grid
		first := c * 2
		loc.data = []int{int(first % int64(n)), int((first + 1) % int64(n))}
		// With an odd number of members the second copy can wrap to the
		// next row; copyOffset accounts for that.
		row = first / int64(n)
	case 4:
		row = c / int64(n-1)
		loc.data, loc.p = []int{int(c % int64(n-1))}, n-1
	case 5:
		row = c / int64(n-1)
		loc.p = n - 1 - int(row%int64(n))
		loc.data = []int{(loc.p + 1 + int(c%int64(n-1))) % n}
	case 6:
		row = c / int64(n-2)
		if a.zeroRestart {
			// P walks forwards, Q follows it, data fills the other members
			// in order, and each one's power in Q is its member number.
			loc.p = int(row % int64(n))
			loc.q = (loc.p + 1) % n
			d := int(c % int64(n-2))
			switch {
			case loc.p == n-1:
				d++
			case d >= loc.p:
				d += 2
			}
			loc.data, loc.exp = []int{d}, d
			break
		}
		loc.p = n - 1 - int(row%int64(n))
		loc.q = (loc.p + 1) % n
		loc.exp = int(c % int64(n-2))
		loc.data = []int{(loc.p + 2 + loc.exp) % n}
	}
	loc.off = row*a.chunk + within
	return loc
}

// copyOffset is the member data offset of copy i of loc. Only RAID 10 copies
// can differ: a copy that wraps past the last member is one row further down.
func (a *Array) copyOffset(loc location, i int) int64 {
	if a.level == 10 && loc.data[i] < loc.data[0] {
		return loc.off + a.chunk
	}
	return loc.off
}

// each calls fn for every chunk-bounded piece of [off, off+len(p)).
func (a *Array) each(p []byte, off int64, fn func([]byte, location) error) (int, error) {
	if off < 0 || off > a.size || int64(len(p)) > a.size-off {
		return 0, fmt.Errorf("md: %d bytes at %d are outside the %d-byte array", len(p), off, a.size)
	}
	done := 0
	for done < len(p) {
		pos := off + int64(done)
		k := int(min(int64(len(p)-done), a.chunk-pos%a.chunk))
		if err := fn(p[done:done+k], a.locate(pos)); err != nil {
			return done, err
		}
		done += k
	}
	return done, nil
}

func (a *Array) readMember(member int, p []byte, off int64) error {
	n, err := a.members[member].ReadAt(p, a.start+off)
	if n == len(p) {
		return nil
	}
	if err == nil {
		err = errors.New("short read")
	}
	return fmt.Errorf("md: read member %d: %w", member, err)
}

func (a *Array) writeMember(member int, p []byte, off int64) error {
	if _, err := a.members[member].WriteAt(p, a.start+off); err != nil {
		return fmt.Errorf("md: write member %d: %w", member, err)
	}
	return nil
}

// ReadAt implements io.ReaderAt on the array.
func (a *Array) ReadAt(p []byte, off int64) (int, error) {
	return a.each(p, off, func(b []byte, loc location) error {
		return a.readMember(loc.data[0], b, a.copyOffset(loc, 0))
	})
}

// WriteAt implements io.WriterAt on the array. Bytes that already hold the
// wanted value are not rewritten, so writing zeros keeps the image sparse.
//
// Every copy of a mirror is compared by itself: arrays made without an initial
// sync can hold copies that differ where nothing was written. Parity is
// updated rather than recomputed, as the kernel does, so parity that was wrong
// before stays wrong.
func (a *Array) WriteAt(p []byte, off int64) (int, error) {
	return a.each(p, off, func(b []byte, loc location) error {
		old := make([]byte, len(b))
		if err := a.readMember(loc.data[0], old, a.copyOffset(loc, 0)); err != nil {
			return err
		}
		have := slices.Clone(old)
		for i, m := range loc.data {
			off := a.copyOffset(loc, i)
			if i > 0 {
				if err := a.readMember(m, have, off); err != nil {
					return err
				}
			}
			if bytes.Equal(have, b) {
				continue
			}
			if err := a.writeMember(m, b, off); err != nil {
				return err
			}
		}
		if bytes.Equal(old, b) {
			return nil // parity does not change
		}
		delta := slices.Clone(old)
		for i := range delta {
			delta[i] ^= b[i]
		}
		for _, parity := range []struct{ member, exp int }{{loc.p, 0}, {loc.q, loc.exp}} {
			if parity.member < 0 {
				continue
			}
			cur := make([]byte, len(b))
			if err := a.readMember(parity.member, cur, loc.off); err != nil {
				return err
			}
			xorScaled(cur, delta, parity.exp)
			if err := a.writeMember(parity.member, cur, loc.off); err != nil {
				return err
			}
		}
		return nil
	})
}
