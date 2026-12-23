package disk

import (
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
)

// ErrNoTable means a disk has no partition table that Read understands.
var ErrNoTable = errors.New("disk: no partition table")

// Partition is one used entry of a partition table.
type Partition struct {
	Number int // 1-based slot in the table
	Extent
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
	add := func(n int, first, sectors uint64) error {
		limit := uint64(size / sectorSize)
		if first == 0 || first >= limit || sectors == 0 || sectors > limit-first {
			return fmt.Errorf("disk: partition %d lies outside the disk", n)
		}
		out = append(out, Partition{n, Extent{Start: int64(first) * sectorSize, Size: int64(sectors) * sectorSize}})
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
			if err := add(i+1, uint64(binary.LittleEndian.Uint32(e[8:])), uint64(binary.LittleEndian.Uint32(e[12:]))); err != nil {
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
		if err := add(i+1, e.FirstLBA, e.LastLBA-e.FirstLBA+1); err != nil {
			return nil, err
		}
	}
	return out, nil
}
