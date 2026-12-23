package md

import (
	"encoding/binary"
	"fmt"
)

// On-disk constants of the version 1.2 superblock (linux/raid/md_p.h).
const (
	sectorSize = 512
	sbMagic    = 0xa92b4efc
	sbMajor    = 1
	sbSector   = 8      // version 1.2 puts the superblock 4 KiB into the device
	maxDev     = 128    // entries in the role table
	roleSpare  = 0xffff // role of an unused entry
	sbLen      = 256 + 2*maxDev
	csumOffset = 216
)

// superblock mirrors struct mdp_superblock_1, including its role table. All
// fields are little-endian and packed. Sizes and offsets are in sectors.
type superblock struct {
	Magic        uint32
	MajorVersion uint32
	FeatureMap   uint32
	Pad0         uint32
	SetUUID      [16]byte
	SetName      [32]byte

	CTime           uint64
	Level           uint32
	Layout          uint32
	Size            uint64 // used size of each member
	ChunkSize       uint32
	RaidDisks       uint32
	BitmapOffset    uint32
	NewLevel        uint32
	ReshapePosition uint64
	DeltaDisks      uint32
	NewLayout       uint32
	NewChunk        uint32
	NewOffset       uint32

	DataOffset       uint64
	DataSize         uint64
	SuperOffset      uint64
	RecoveryOffset   uint64
	DevNumber        uint32
	CntCorrectedRead uint32
	DeviceUUID       [16]byte
	DevFlags         uint8
	BBLogShift       uint8
	BBLogSize        uint16
	BBLogOffset      uint32

	UTime        uint64
	Events       uint64
	ResyncOffset uint64
	Checksum     uint32
	MaxDev       uint32
	Pad3         [32]byte

	DevRoles [maxDev]uint16
}

// marshal encodes s and fills in its checksum.
func (s superblock) marshal() ([]byte, error) {
	s.Checksum = 0
	b, err := binary.Append(make([]byte, 0, sbLen), binary.LittleEndian, &s)
	if err != nil {
		return nil, fmt.Errorf("md: encode superblock: %w", err)
	}
	binary.LittleEndian.PutUint32(b[csumOffset:], checksum(b))
	return b, nil
}

// checksum is the kernel's calc_sb_1_csum: the sum of the superblock's 32-bit
// words, with the carries folded back in. b must have a zero checksum field.
func checksum(b []byte) uint32 {
	var sum uint64
	for ; len(b) >= 4; b = b[4:] {
		sum += uint64(binary.LittleEndian.Uint32(b))
	}
	if len(b) == 2 {
		sum += uint64(binary.LittleEndian.Uint16(b))
	}
	return uint32(sum) + uint32(sum>>32)
}
