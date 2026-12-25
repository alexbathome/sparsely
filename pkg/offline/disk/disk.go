// Package disk writes GPT and DOS (MBR) partition tables straight into a disk
// image, laid out as sfdisk would, with no privileges.
package disk

import (
	crand "crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"hash/crc32"
	"io"
	"math"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/alexbathome/sparsely/pkg/sparsely/spec"
)

const (
	sectorSize = 512
	// alignment is where the first partition starts and what a partition
	// taking the rest of the disk is aligned to, in sectors (1 MiB).
	alignment = spec.MiB / sectorSize

	gptEntries    = 128
	gptEntryLen   = 128
	gptArrayLen   = gptEntries * gptEntryLen / sectorSize // sectors
	gptHeaderLen  = 92
	gptRevision   = 0x00010000
	mbrProtective = 0xee
	mbrActive     = 0x80
	mbrEntries    = 446
	mbrSignature  = 440
)

var gptTypes = map[string]string{
	spec.TypeLinux: "0FC63DAF-8483-4772-8E79-3D69D8477DE4",
	spec.TypeEFI:   "C12A7328-F81F-11D2-BA4B-00A0C93EC93B",
	spec.TypeLVM:   "E6D6D379-F507-44C2-A23C-238F2A3DF928",
	spec.TypeSwap:  "0657FD6D-A4AB-43C4-84E5-0933C84B4F4F",
	spec.TypeRAID:  "A19D880F-05FC-4D3B-A006-743F0F84911E",
	spec.TypeBIOS:  "21686148-6449-6E6F-744E-656564454649",
}

var dosTypes = map[string]byte{
	spec.TypeLinux: 0x83,
	spec.TypeEFI:   0xef,
	spec.TypeLVM:   0x8e,
	spec.TypeSwap:  0x82,
	spec.TypeRAID:  0xfd,
}

// Extent is where a partition lies on the disk, in bytes.
type Extent struct {
	Start, Size int64
}

// Options tune Write. The zero value is valid.
type Options struct {
	// Random is where identifiers that the spec leaves out come from. Nil
	// means crypto/rand.
	Random io.Reader
}

// Write puts the partition table of s on w, which is a disk of s.Size bytes,
// and returns where each partition of s lies. The spec must be valid. With no
// partitions, nothing is written.
func Write(w io.WriterAt, s spec.Spec, opt Options) ([]Extent, error) {
	if opt.Random == nil {
		opt.Random = crand.Reader
	}
	if len(s.Partitions) == 0 {
		return nil, nil
	}
	total := s.DiskBytes() / sectorSize
	gpt := s.Table != spec.TableDOS
	end := total // the first sector no partition may use
	if gpt {
		end = total - gptArrayLen - 1
	}

	var extents []Extent
	next := int64(alignment)
	for i, p := range s.Partitions {
		sectors := p.Bytes() / sectorSize
		if sectors == 0 {
			sectors = end/alignment*alignment - next
		}
		if sectors <= 0 || next+sectors > end {
			return nil, fmt.Errorf("disk: partition %d does not fit", i+1)
		}
		extents = append(extents, Extent{Start: next * sectorSize, Size: sectors * sectorSize})
		next += sectors
	}

	if gpt {
		return extents, writeGPT(w, total, s, extents, opt.Random)
	}
	return extents, writeDOS(w, total, s, extents, opt.Random)
}

func writeAt(w io.WriterAt, b []byte, sector int64) error {
	if _, err := w.WriteAt(b, sector*sectorSize); err != nil {
		return fmt.Errorf("disk: write sector %d: %w", sector, err)
	}
	return nil
}

// mbrEntry fills one 16-byte partition record.
func mbrEntry(b []byte, kind byte, first, sectors int64) {
	// Cylinder/head/sector addresses assume 255 heads of 63 sectors, and
	// saturate where they cannot express the position.
	chs := func(dst []byte, lba int64) {
		c, h, s := lba/(255*63), lba/63%255, lba%63+1
		if c > 1023 {
			c, h, s = 1023, 254, 63
		}
		dst[0], dst[1], dst[2] = byte(h), byte(s|c>>8<<6), byte(c)
	}
	chs(b[1:4], first)
	b[4] = kind
	chs(b[5:8], first+sectors-1)
	binary.LittleEndian.PutUint32(b[8:], uint32(first))
	binary.LittleEndian.PutUint32(b[12:], uint32(sectors))
}

func writeDOS(w io.WriterAt, total int64, s spec.Spec, extents []Extent, random io.Reader) error {
	if total > math.MaxUint32 {
		return fmt.Errorf("disk: a dos table cannot describe a disk of %d sectors", total)
	}
	mbr := make([]byte, sectorSize)
	if s.UUID != "" {
		id, err := strconv.ParseUint(s.UUID, 16, 32)
		if err != nil {
			return fmt.Errorf("disk: id: %w", err)
		}
		binary.LittleEndian.PutUint32(mbr[mbrSignature:], uint32(id))
	} else if _, err := io.ReadFull(random, mbr[mbrSignature:mbrSignature+4]); err != nil {
		return fmt.Errorf("disk: id: %w", err)
	}
	for i, p := range s.Partitions {
		mbrEntry(mbr[mbrEntries+16*i:], dosTypes[p.Type], extents[i].Start/sectorSize, extents[i].Size/sectorSize)
		if p.Active {
			mbr[mbrEntries+16*i] = mbrActive
		}
	}
	mbr[510], mbr[511] = 0x55, 0xaa
	return writeAt(w, mbr, 0)
}

// gptHeader is the on-disk GPT header (UEFI specification, table 5.5).
type gptHeader struct {
	Signature   [8]byte
	Revision    uint32
	Size        uint32
	CRC         uint32
	Reserved    uint32
	MyLBA       uint64
	AltLBA      uint64
	FirstUsable uint64
	LastUsable  uint64
	DiskGUID    [16]byte
	EntriesLBA  uint64
	NumEntries  uint32
	EntrySize   uint32
	EntriesCRC  uint32
}

type gptEntry struct {
	Type       [16]byte
	ID         [16]byte
	FirstLBA   uint64
	LastLBA    uint64
	Attributes uint64
	Name       [72]byte
}

// encodeGUID converts a textual GUID to its on-disk form, in which the first
// three groups are little-endian.
func encodeGUID(s string) ([16]byte, error) {
	var g [16]byte
	b, err := hex.DecodeString(strings.ReplaceAll(s, "-", ""))
	if err != nil || len(b) != len(g) {
		return g, fmt.Errorf("disk: bad guid %q", s)
	}
	copy(g[:], b)
	g[0], g[1], g[2], g[3] = b[3], b[2], b[1], b[0]
	g[4], g[5], g[6], g[7] = b[5], b[4], b[7], b[6]
	return g, nil
}

// randomGUID returns a version 4 GUID in on-disk form.
func randomGUID(random io.Reader) ([16]byte, error) {
	var g [16]byte
	if _, err := io.ReadFull(random, g[:]); err != nil {
		return g, fmt.Errorf("disk: guid: %w", err)
	}
	g[7] = g[7]&0x0f | 0x40
	g[8] = g[8]&0x3f | 0x80
	return g, nil
}

// guid returns id in on-disk form, or a random GUID if it is empty.
func guid(id string, random io.Reader) ([16]byte, error) {
	if id == "" {
		return randomGUID(random)
	}
	return encodeGUID(id)
}

// formatGUID is the inverse of encodeGUID, in lower case as Linux prints it.
func formatGUID(g [16]byte) string {
	return fmt.Sprintf("%08x-%04x-%04x-%x-%x", binary.LittleEndian.Uint32(g[0:]),
		binary.LittleEndian.Uint16(g[4:]), binary.LittleEndian.Uint16(g[6:]), g[8:10], g[10:])
}

func writeGPT(w io.WriterAt, total int64, s spec.Spec, extents []Extent, random io.Reader) error {
	entries := make([]byte, gptArrayLen*sectorSize)
	for i, p := range s.Partitions {
		kind, err := encodeGUID(gptTypes[p.Type])
		if err != nil {
			return err
		}
		id, err := guid(p.UUID, random)
		if err != nil {
			return err
		}
		e := gptEntry{
			Type: kind, ID: id,
			FirstLBA: uint64(extents[i].Start / sectorSize),
			LastLBA:  uint64((extents[i].Start+extents[i].Size)/sectorSize - 1),
		}
		for j, u := range utf16.Encode([]rune(p.Name)) {
			binary.LittleEndian.PutUint16(e.Name[2*j:], u)
		}
		if _, err := binary.Encode(entries[i*gptEntryLen:], binary.LittleEndian, e); err != nil {
			return fmt.Errorf("disk: encode entry: %w", err)
		}
	}
	diskID, err := guid(s.UUID, random)
	if err != nil {
		return err
	}

	last := total - 1
	header := func(my, alt, entriesLBA int64) ([]byte, error) {
		h := gptHeader{
			Revision: gptRevision, Size: gptHeaderLen,
			MyLBA: uint64(my), AltLBA: uint64(alt),
			FirstUsable: alignment, LastUsable: uint64(last - gptArrayLen - 1),
			DiskGUID: diskID, EntriesLBA: uint64(entriesLBA),
			NumEntries: gptEntries, EntrySize: gptEntryLen,
			EntriesCRC: crc32.ChecksumIEEE(entries),
		}
		copy(h.Signature[:], "EFI PART")
		b := make([]byte, sectorSize)
		if _, err := binary.Encode(b, binary.LittleEndian, h); err != nil {
			return nil, fmt.Errorf("disk: encode header: %w", err)
		}
		binary.LittleEndian.PutUint32(b[16:], crc32.ChecksumIEEE(b[:gptHeaderLen]))
		return b, nil
	}

	// A protective MBR stops DOS-only tools treating the disk as empty.
	mbr := make([]byte, sectorSize)
	mbrEntry(mbr[mbrEntries:], mbrProtective, 1, min(last, math.MaxUint32))
	mbr[510], mbr[511] = 0x55, 0xaa

	primary, err := header(1, last, 2)
	if err != nil {
		return err
	}
	backup, err := header(last, 1, last-gptArrayLen)
	if err != nil {
		return err
	}
	for _, part := range []struct {
		data   []byte
		sector int64
	}{{mbr, 0}, {primary, 1}, {entries, 2}, {entries, last - gptArrayLen}, {backup, last}} {
		if err := writeAt(w, part.data, part.sector); err != nil {
			return err
		}
	}
	return nil
}
