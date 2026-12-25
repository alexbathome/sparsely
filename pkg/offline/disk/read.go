package disk

import (
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"unicode/utf16"
)

// ErrNoTable means a disk has no partition table that Read understands.
var ErrNoTable = errors.New("disk: no partition table")

// Partition is one used entry of a partition table.
type Partition struct {
	Number int // 1-based slot in the table
	Extent
	UUID string // the PARTUUID that Linux gives it; empty if there is none
	Name string // from a GPT, the PARTLABEL
}

// Read returns the partitions of the GPT or DOS table on r, a disk of size
// bytes. It reads the primary GPT only, and no DOS extended partitions.
func Read(r io.ReaderAt, size int64) ([]Partition, error) {
	mbr := make([]byte, sectorSize)
	if _, err := r.ReadAt(mbr, 0); err != nil {
		return nil, fmt.Errorf("disk: read sector 0: %w", err)
	}
	if mbr[510] != 0x55 || mbr[511] != 0xaa {
		return nil, ErrNoTable
	}
	var out []Partition
	add := func(n int, first, sectors uint64, id, name string) error {
		limit := uint64(size / sectorSize)
		if first == 0 || first >= limit || sectors == 0 || sectors > limit-first {
			return fmt.Errorf("disk: partition %d lies outside the disk", n)
		}
		out = append(out, Partition{
			Number: n,
			Extent: Extent{Start: int64(first) * sectorSize, Size: int64(sectors) * sectorSize},
			UUID:   id,
			Name:   name,
		})
		return nil
	}
	if mbr[mbrEntries+4] != mbrProtective {
		for i := range 4 {
			e := mbr[mbrEntries+16*i:]
			switch e[4] {
			case 0:
				continue
			case 0x05, 0x0f, 0x85:
				return nil, errors.New("disk: dos extended partitions are not supported")
			}
			var id string
			if sig := binary.LittleEndian.Uint32(mbr[mbrSignature:]); sig != 0 {
				id = fmt.Sprintf("%08x-%02x", sig, i+1)
			}
			if err := add(i+1, uint64(binary.LittleEndian.Uint32(e[8:])), uint64(binary.LittleEndian.Uint32(e[12:])), id, ""); err != nil {
				return nil, err
			}
		}
		return out, nil
	}

	b := make([]byte, sectorSize)
	if _, err := r.ReadAt(b, sectorSize); err != nil {
		return nil, fmt.Errorf("disk: read gpt header: %w", err)
	}
	var h gptHeader
	if _, err := binary.Decode(b, binary.LittleEndian, &h); err != nil {
		return nil, fmt.Errorf("disk: decode gpt header: %w", err)
	}
	if string(h.Signature[:]) != "EFI PART" || h.Size < gptHeaderLen || h.Size > sectorSize {
		return nil, errors.New("disk: bad gpt header")
	}
	binary.LittleEndian.PutUint32(b[16:], 0)
	if crc32.ChecksumIEEE(b[:h.Size]) != h.CRC {
		return nil, errors.New("disk: gpt header checksum mismatch")
	}
	if h.EntrySize != gptEntryLen || h.NumEntries > 1024 || h.EntriesLBA >= uint64(size/sectorSize) {
		return nil, errors.New("disk: unsupported gpt entry array")
	}
	entries := make([]byte, int(h.NumEntries)*gptEntryLen)
	if _, err := r.ReadAt(entries, int64(h.EntriesLBA)*sectorSize); err != nil {
		return nil, fmt.Errorf("disk: read gpt entries: %w", err)
	}
	if crc32.ChecksumIEEE(entries) != h.EntriesCRC {
		return nil, errors.New("disk: gpt entries checksum mismatch")
	}
	for i := range int(h.NumEntries) {
		var e gptEntry
		if _, err := binary.Decode(entries[i*gptEntryLen:], binary.LittleEndian, &e); err != nil {
			return nil, fmt.Errorf("disk: decode gpt entry: %w", err)
		}
		if e.Type == ([16]byte{}) {
			continue
		}
		var name []uint16
		for j := 0; j < len(e.Name); j += 2 {
			u := binary.LittleEndian.Uint16(e.Name[j:])
			if u == 0 {
				break
			}
			name = append(name, u)
		}
		if err := add(i+1, e.FirstLBA, e.LastLBA-e.FirstLBA+1, formatGUID(e.ID), string(utf16.Decode(name))); err != nil {
			return nil, err
		}
	}
	return out, nil
}
