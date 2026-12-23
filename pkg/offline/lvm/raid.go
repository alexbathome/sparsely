package lvm

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"

	"github.com/alexbathome/sparsely/pkg/offline/md"
	"github.com/alexbathome/sparsely/pkg/sparsely/spec"
)

const (
	// raidStripeSize and raidRegionSize are lvcreate's defaults.
	raidStripeSize = 64 << 10
	raidRegionSize = 2 * spec.MiB

	dmRaidMagic    = 0x64526d44 // "DmRd"
	dmRaidV190     = 0x1        // FEATURE_FLAG_SUPPORTS_V190
	bitmapOffset   = 4096       // of the write-intent bitmap, in an rmeta volume
	bitmapMagic    = 0x6d746962 // "bitm"
	bitmapVersion  = 4
	bitmapSBLen    = 256
	daemonSleep    = 5 // seconds
	noRecoveryLeft = ^uint64(0)
)

// raidType is how one RAID level of the spec maps to LVM and the kernel.
type raidType struct {
	level  int
	layout uint32 // md layout number
}

var raidTypes = map[string]raidType{
	"raid0":  {level: 0},
	"raid1":  {level: 1},
	"raid5":  {level: 5, layout: 2},      // left-symmetric
	"raid6":  {level: 6, layout: 8},      // zero restart
	"raid10": {level: 10, layout: 0x102}, // near, 2 copies
}

// raid is the RAID part of an LV. Its data lives in the hidden image LVs.
type raid struct {
	kind       string
	stripeSize int64
	stripes    int // data stripes
	copies     int // copies of the data
	images     []*LV
	meta       []*LV // empty for raid0
}

// raidShape works out the number of data stripes, data copies and images.
func raidShape(r spec.Raid, pvs int) (stripes, copies, images int, err error) {
	s, mirrors, err := r.Resolve(pvs)
	if err != nil {
		return 0, 0, 0, err
	}
	switch r.Level {
	case "raid0":
		return s, 1, s, nil
	case "raid1":
		return 1, mirrors + 1, mirrors + 1, nil
	case "raid5":
		return s, 1, s + 1, nil
	case "raid6":
		return s, 1, s + 2, nil
	case "raid10":
		if mirrors != 1 {
			return 0, 0, 0, fmt.Errorf("raid10 supports only 1 mirror offline, not %d", mirrors)
		}
		return s, 2, s * 2, nil
	}
	return 0, 0, 0, fmt.Errorf("unsupported raid level %q", r.Level)
}

// allocateRaid lays out a RAID LV and returns how many extents it used.
//
// Each image goes, after its metadata extent, on its own PV: the ones with the
// most free space. Sizes follow lvcreate: the logical size is rounded up to a
// whole stripe; a percentage counts physical extents for mirrored levels and
// logical ones otherwise, and is cut down to what fits.
func (v *VG) allocateRaid(lv *LV, r spec.Raid, sz spec.LVSize, total, free int64, newID func(name string) (string, error)) (int64, error) {
	stripes, copies, n, err := raidShape(r, len(v.PVs))
	if err != nil {
		return 0, err
	}
	meta := int64(1)
	if r.Level == "raid0" {
		meta = 0
	}
	pvs := slices.Clone(v.PVs)
	slices.SortStableFunc(pvs, func(a, b *PV) int {
		return int((b.Extents - b.freeFrom) - (a.Extents - a.freeFrom))
	})
	pvs = pvs[:n]
	fits := pvs[n-1].Extents - pvs[n-1].freeFrom - meta

	var logical int64
	if sz.Extents == "" {
		logical = (sz.Bytes + v.ExtentSize - 1) / v.ExtentSize
	} else {
		if logical, err = ExtentsFor(sz, v.ExtentSize, total, free); err != nil {
			return 0, err
		}
		logical /= int64(copies)
	}
	perImage := (logical + int64(stripes) - 1) / int64(stripes)
	if sz.Extents != "" {
		perImage = min(perImage, fits)
	}
	if perImage <= 0 || perImage > fits {
		return 0, fmt.Errorf("volume group has insufficient free space: %d images of %d extents (plus %d of metadata) are needed on separate PVs", n, max(perImage, 1), meta)
	}

	lv.raid = &raid{kind: r.Level, stripes: stripes, copies: copies, stripeSize: raidStripeSize}
	lv.Extents = perImage * int64(stripes)
	lv.Size = lv.Extents * v.ExtentSize
	sub := func(pv *PV, suffix string, i int, extents int64) (*LV, error) {
		name := lv.Name + suffix + strconv.Itoa(i)
		id, err := newID(name)
		if err != nil {
			return nil, err
		}
		s := &LV{Name: name, UUID: id, Created: lv.Created, vg: v}
		s.addSegment(pv, pv.freeFrom, extents)
		pv.freeFrom += extents
		return s, nil
	}
	for i, pv := range pvs {
		if meta > 0 {
			m, err := sub(pv, "_rmeta_", i, meta)
			if err != nil {
				return 0, err
			}
			lv.raid.meta = append(lv.raid.meta, m)
		}
		img, err := sub(pv, "_rimage_", i, perImage)
		if err != nil {
			return 0, err
		}
		lv.raid.images = append(lv.raid.images, img)
	}
	return int64(n) * (perImage + meta), nil
}

// array returns the data view of a RAID LV.
func (lv *LV) array() (*md.Array, error) {
	members := make([]md.Storage, len(lv.raid.images))
	for i, img := range lv.raid.images {
		members[i] = linear{img}
	}
	t := raidTypes[lv.raid.kind]
	return md.Assemble(md.Geometry{
		Level:       t.level,
		ChunkSize:   lv.raid.stripeSize,
		MemberSize:  lv.raid.images[0].Size,
		ZeroRestart: t.level == 6,
	}, members)
}

// linear reads and writes a linear LV through its segments.
type linear struct{ lv *LV }

func (l linear) WriteAt(p []byte, off int64) (int, error) { return lvWriter(l).WriteAt(p, off) }

func (l linear) ReadAt(p []byte, off int64) (int, error) {
	done := 0
	for _, s := range l.lv.Segments {
		pos := off + int64(done)
		if done == len(p) || pos < s.LVOffset || pos >= s.LVOffset+s.Length {
			continue
		}
		r, ok := s.PV.Device.W.(io.ReaderAt)
		if !ok {
			return done, errors.New("lvm: raid LVs need devices that can be read")
		}
		chunk := p[done:min(int64(len(p)), int64(done)+s.LVOffset+s.Length-pos)]
		n, err := r.ReadAt(chunk, s.PVOffset+pos-s.LVOffset)
		done += n
		if n < len(chunk) {
			return done, fmt.Errorf("lvm: read %s: %w", l.lv.Name, err)
		}
	}
	if done < len(p) {
		return done, io.EOF
	}
	return done, nil
}

// dmRaidSuperblock mirrors struct dm_raid_superblock (drivers/md/dm-raid.c),
// which starts every rmeta volume.
type dmRaidSuperblock struct {
	Magic              uint32
	CompatFeatures     uint32
	NumDevices         uint32
	ArrayPosition      uint32
	Events             uint64
	FailedDevices      uint64
	DiskRecoveryOffset uint64
	ArrayResyncOffset  uint64
	Level              uint32
	Layout             uint32
	StripeSectors      uint32
	Flags              uint32
	ReshapePosition    uint64
	NewLevel           uint32
	NewLayout          uint32
	NewStripeSectors   uint32
	DeltaDisks         uint32
	ArraySectors       uint64
	DataOffset         uint64
	NewDataOffset      uint64
	Sectors            uint64
	ExtendedFailed     [3]uint64
	IncompatFeatures   uint32
}

// bitmapSuperblock mirrors the start of bitmap_super_t (drivers/md/md-bitmap.h).
type bitmapSuperblock struct {
	Magic         uint32
	Version       uint32
	UUID          [16]byte
	Events        uint64
	EventsCleared uint64
	SyncSize      uint64 // sectors covered
	State         uint32
	ChunkSize     uint32 // bytes per bit
	DaemonSleep   uint32
	WriteBehind   uint32
}

// writeRaidMetadata writes the rmeta volumes of a RAID LV, describing an array
// that is in sync. That is true of images that are still all zeros, and stays
// true for writes made through WriterAt.
func (lv *LV) writeRaidMetadata() error {
	r := lv.raid
	if len(r.meta) == 0 {
		return nil
	}
	t := raidTypes[r.kind]
	stripe := uint32(raidStripeSize / SectorSize)
	if r.kind == "raid1" {
		stripe = 0
	}
	arraySectors := uint64(lv.Size / SectorSize)
	imageSectors := uint64(r.images[0].Size / SectorSize)
	syncSize := imageSectors
	if t.level == 1 || t.level == 10 {
		syncSize = arraySectors
	}

	bits := int((syncSize*SectorSize + raidRegionSize - 1) / raidRegionSize)
	bitmapLen := (bitmapSBLen + (bits+7)/8 + SectorSize - 1) / SectorSize * SectorSize
	bm := make([]byte, bitmapLen)
	if _, err := binary.Encode(bm, binary.LittleEndian, bitmapSuperblock{
		Magic: bitmapMagic, Version: bitmapVersion, Events: 1, EventsCleared: 1,
		SyncSize: syncSize, ChunkSize: raidRegionSize, DaemonSleep: daemonSleep,
	}); err != nil {
		return fmt.Errorf("lvm: encode bitmap: %w", err)
	}
	// Bits of regions in use are clear (in sync); the unused rest are set.
	for i := bits; i < (bitmapLen-bitmapSBLen)*8; i++ {
		bm[bitmapSBLen+i/8] |= 1 << (i % 8)
	}

	for i, m := range r.meta {
		block := make([]byte, bitmapOffset)
		if _, err := binary.Encode(block, binary.LittleEndian, dmRaidSuperblock{
			Magic: dmRaidMagic, CompatFeatures: dmRaidV190,
			NumDevices: uint32(len(r.images)), ArrayPosition: uint32(i), Events: 1,
			DiskRecoveryOffset: noRecoveryLeft, ArrayResyncOffset: noRecoveryLeft,
			Level: uint32(t.level), Layout: t.layout, StripeSectors: stripe,
			ReshapePosition: noRecoveryLeft,
			NewLevel:        uint32(t.level), NewLayout: t.layout, NewStripeSectors: stripe,
			ArraySectors: arraySectors, Sectors: imageSectors,
		}); err != nil {
			return fmt.Errorf("lvm: encode raid superblock: %w", err)
		}
		w := m.WriterAt()
		if _, err := w.WriteAt(block, 0); err != nil {
			return fmt.Errorf("lvm: write %s: %w", m.Name, err)
		}
		if _, err := w.WriteAt(bm, bitmapOffset); err != nil {
			return fmt.Errorf("lvm: write %s: %w", m.Name, err)
		}
	}
	return nil
}
