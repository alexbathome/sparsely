package lvm

import (
	"cmp"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/alexbathome/sparsely/pkg/offline/md"
)

// ErrNoLabel means a device is not an LVM physical volume.
var ErrNoLabel = errors.New("lvm: no physical volume label")

// Storage is the random access a physical volume needs.
type Storage interface {
	io.ReaderAt
	io.WriterAt
}

// Found is a physical volume read from a device.
type Found struct {
	rw   Storage
	uuid string // without hyphens
	text []byte // the committed VG metadata
}

// Examine reads the label and metadata of a physical volume.
func Examine(rw Storage) (Found, error) {
	sector := make([]byte, SectorSize)
	if _, err := rw.ReadAt(sector, labelSector*SectorSize); err != nil {
		if errors.Is(err, io.EOF) {
			return Found{}, ErrNoLabel
		}
		return Found{}, fmt.Errorf("lvm: read label: %w", err)
	}
	if string(sector[:len(labelMagic)]) != labelMagic {
		return Found{}, ErrNoLabel
	}
	label, err := parseLabelSector(sector)
	if err != nil {
		return Found{}, fmt.Errorf("lvm: %w", err)
	}
	area := label.PV.MetadataArea[0]
	b := make([]byte, mdaHeaderLen)
	if _, err := rw.ReadAt(b, int64(area.Offset)); err != nil {
		return Found{}, fmt.Errorf("lvm: read metadata header: %w", err)
	}
	h, err := parseMDAHeader(b)
	if err != nil {
		return Found{}, fmt.Errorf("lvm: %w", err)
	}
	loc := h.RawLocns[0]
	if h.Size > 128<<20 || loc.Offset < mdaHeaderLen || loc.Offset >= h.Size || loc.Size > h.Size-mdaHeaderLen {
		return Found{}, errors.New("lvm: bad metadata location")
	}
	// The text area is circular.
	text := make([]byte, loc.Size)
	first := min(loc.Size, h.Size-loc.Offset)
	if _, err := rw.ReadAt(text[:first], int64(area.Offset+loc.Offset)); err != nil {
		return Found{}, fmt.Errorf("lvm: read metadata: %w", err)
	}
	if first < loc.Size {
		if _, err := rw.ReadAt(text[first:], int64(area.Offset)+mdaHeaderLen); err != nil {
			return Found{}, fmt.Errorf("lvm: read metadata: %w", err)
		}
	}
	if checksum(text) != loc.Checksum {
		return Found{}, errors.New("lvm: metadata checksum mismatch")
	}
	return Found{rw: rw, uuid: string(label.PV.UUID[:]), text: text}, nil
}

// Open returns the volume groups made of the physical volumes. Every PV of
// each group must be there. Where the PVs of a group disagree, the metadata
// with the highest sequence number is used. Linear and raid LVs are supported;
// a group with any other kind is an error. The LVs of the result can be read
// and written; the groups themselves cannot be rewritten.
func Open(found []Found) ([]*VG, error) {
	byUUID := map[string]Found{}
	for _, f := range found {
		if _, ok := byUUID[f.uuid]; ok {
			return nil, fmt.Errorf("lvm: two physical volumes share the uuid %s", FormatUUID(f.uuid))
		}
		byUUID[f.uuid] = f
	}
	// Each PV carries its own copy of the metadata. One that missed an update
	// describes an older layout, so the highest sequence number wins, as in LVM.
	type candidate struct {
		name string
		body *section
	}
	newest := map[string]candidate{}
	var order []string
	for _, f := range found {
		root, err := parseConfig(f.text)
		if err != nil {
			return nil, err
		}
		for _, name := range root.names {
			s, ok := root.values[name].(*section)
			if !ok {
				continue
			}
			id := s.str("id")
			best, ok := newest[id]
			if !ok {
				order = append(order, id)
			}
			if !ok || s.num("seqno") > best.body.num("seqno") {
				newest[id] = candidate{name, s}
			}
		}
	}
	var out []*VG
	for _, id := range order {
		c := newest[id]
		vg, err := openVG(c.name, c.body, byUUID)
		if err != nil {
			return nil, fmt.Errorf("lvm %s: %w", c.name, err)
		}
		out = append(out, vg)
	}
	return out, nil
}

func openVG(name string, s *section, byUUID map[string]Found) (*VG, error) {
	vg := &VG{Name: name, ExtentSize: s.num("extent_size") * SectorSize}
	if vg.ExtentSize <= 0 {
		return nil, errors.New("bad extent size")
	}
	pvs := map[string]*PV{}
	phys := s.section("physical_volumes")
	for _, n := range phys.names {
		p := phys.section(n)
		uuid := strings.ReplaceAll(p.str("id"), "-", "")
		f, ok := byUUID[uuid]
		if !ok {
			return nil, fmt.Errorf("physical volume %s is missing", p.str("id"))
		}
		pv := &PV{Name: n, UUID: uuid, Device: Device{W: f.rw}, Start: p.num("pe_start") * SectorSize, Extents: p.num("pe_count")}
		pvs[n] = pv
		vg.PVs = append(vg.PVs, pv)
	}

	lvs := s.section("logical_volumes")
	all := map[string]*LV{}
	// Linear LVs first: raid LVs are built from them.
	var raids []string
	for _, n := range lvs.names {
		l := lvs.section(n)
		lv := &LV{Name: n, vg: vg}
		all[n] = lv
		var segments []*section
		for i := int64(1); i <= l.num("segment_count"); i++ {
			segments = append(segments, l.section(fmt.Sprintf("segment%d", i)))
		}
		if len(segments) == 1 && strings.HasPrefix(segments[0].str("type"), "raid") {
			raids = append(raids, n)
			continue
		}
		slices.SortFunc(segments, func(a, b *section) int { return cmp.Compare(a.num("start_extent"), b.num("start_extent")) })
		for _, seg := range segments {
			stripes := seg.list("stripes")
			if seg.str("type") != "striped" || seg.num("stripe_count") != 1 || len(stripes) != 2 {
				return nil, fmt.Errorf("lv %s: only linear and raid volumes are supported", n)
			}
			pvName, _ := stripes[0].(string)
			start, _ := stripes[1].(int64)
			pv := pvs[pvName]
			count := seg.num("extent_count")
			if pv == nil || start < 0 || count <= 0 || start+count > pv.Extents || seg.num("start_extent") != lv.Extents {
				return nil, fmt.Errorf("lv %s: bad segment", n)
			}
			lv.Segments = append(lv.Segments, Segment{PV: pv, PVOffset: pv.Start + start*vg.ExtentSize, LVOffset: lv.Size, Length: count * vg.ExtentSize, firstExtent: start})
			lv.Extents += count
			lv.Size += count * vg.ExtentSize
		}
	}

	hidden := map[string]bool{}
	for _, n := range raids {
		seg := lvs.section(n).section("segment1")
		lv := all[n]
		kind := seg.str("type")
		if _, ok := raidTypes[kind]; !ok {
			return nil, fmt.Errorf("lv %s: unsupported type %q", n, kind)
		}
		lv.Extents = seg.num("extent_count")
		lv.Size = lv.Extents * vg.ExtentSize
		lv.raid = &raid{kind: kind, stripeSize: seg.num("stripe_size") * SectorSize}
		key := "raids" // pairs of metadata and image
		step := 2
		if kind == "raid0" {
			key, step = "raid0_lvs", 1
		}
		names := seg.list(key)
		if len(names) == 0 || len(names)%step != 0 {
			return nil, fmt.Errorf("lv %s: %d sub volumes do not make a %s volume", n, len(names), kind)
		}
		for i, v := range names {
			sub, _ := v.(string)
			part := all[sub]
			if part == nil || part.raid != nil || len(part.Segments) == 0 {
				return nil, fmt.Errorf("lv %s: missing sub volume %q", n, sub)
			}
			hidden[sub] = true
			if i%step == step-1 {
				lv.raid.images = append(lv.raid.images, part)
			} else {
				lv.raid.meta = append(lv.raid.meta, part)
			}
		}
		a, err := lv.array()
		if err != nil {
			return nil, fmt.Errorf("lv %s: %w", n, err)
		}
		if a.Size() != lv.Size {
			return nil, fmt.Errorf("lv %s: %d bytes of images do not make a %d-byte volume", n, a.Size(), lv.Size)
		}
		if err := lv.checkInSync(); err != nil {
			return nil, fmt.Errorf("lv %s: %w", n, err)
		}
	}
	for _, n := range lvs.names {
		if !hidden[n] {
			vg.LVs = append(vg.LVs, all[n])
		}
	}
	return vg, nil
}

// checkInSync rejects a raid LV the kernel left mid-resync or with a failed
// image, which writes could not keep consistent.
func (lv *LV) checkInSync() error {
	for _, m := range lv.raid.meta {
		b := make([]byte, SectorSize)
		if _, err := (linear{m}).ReadAt(b, 0); err != nil {
			return err
		}
		var sb dmRaidSuperblock
		if _, err := binary.Decode(b, binary.LittleEndian, &sb); err != nil {
			return fmt.Errorf("decode raid superblock: %w", err)
		}
		if sb.Magic != dmRaidMagic || sb.FailedDevices != 0 || sb.ArrayResyncOffset != noRecoveryLeft || sb.DiskRecoveryOffset != noRecoveryLeft {
			return errors.New("raid volume is not in sync")
		}
	}
	return nil
}

// Storage returns random access to the contents of the LV, keeping the mirrors
// and parity of a raid LV up to date.
func (lv *LV) Storage() (md.Storage, error) {
	if lv.raid == nil {
		return linear{lv}, nil
	}
	return lv.array()
}
