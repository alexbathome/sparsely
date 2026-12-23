package lvm

import (
	"encoding/binary"
	"fmt"
	"hash/crc32"
)

// On-disk constants of the LVM2 label, PV header and metadata area header.
const (
	// SectorSize is the unit of every LVM2 on-disk offset in the label area.
	SectorSize = 512

	labelSector  = 1
	labelOffset  = 32   // PV header offset inside the label sector (sizeof label_header)
	mdaStart     = 4096 // first metadata area: after the 4 label sectors
	mdaHeaderLen = 512  // the header sector; text starts after it
	mdaVersion   = 1    // FMTT_VERSION
	zeroLen      = 2048 // pvcreate wipes the first 4 sectors
	crcInit      = 0xf597a6cf
	labelMagic   = "LABELONE"         // LABEL_ID
	labelType    = "LVM2 001"         // LVM2_LABEL
	mdaMagic     = " LVM2 x[5A%r0N*>" // FMTT_MAGIC

	pvExtUsed = 0x1 // PV_EXT_USED, in pv_header_extension.flags
	pvExtVer  = 2   // PV_HEADER_EXTENSION_VSN
)

// All structures below are stored little-endian and packed, which is what
// encoding/binary produces for fixed-size fields, so they are marshalled with
// binary.Append and parsed with binary.Decode. Each is described with the C
// definition of LVM2 it mirrors (lib/label/label.h and
// lib/format_text/layout.h, as of LVM2 2.03).

// labelHeader is the header of a label, which sits at the start of one of the
// first four sectors of a PV (LVM writes it to sector 1).
//
//	struct label_header {
//		int8_t id[8];		/* LABELONE */
//		uint64_t sector_xl;	/* Sector number of this label */
//		uint32_t crc_xl;	/* From next field to end of sector */
//		uint32_t offset_xl;	/* Offset from start of struct to contents */
//		int8_t type[8];		/* LVM2 001 */
//	} __attribute__ ((packed));
type labelHeader struct {
	ID     [8]byte
	Sector uint64
	CRC    uint32
	Offset uint32
	Type   [8]byte
}

// diskLocn is an area of the PV: a byte offset and a size in bytes. Lists of
// them end with an all-zero entry.
//
//	struct disk_locn {
//		uint64_t offset;	/* Offset in bytes to start sector */
//		uint64_t size;		/* Bytes */
//	} __attribute__ ((packed));
type diskLocn struct {
	Offset uint64
	Size   uint64
}

// pvHeader follows the label header, Offset bytes into the label sector. In C
// it ends in a flexible array holding two zero-terminated lists, data areas
// then metadata areas; here both lists have room for one area plus the
// terminator, which is all this writer produces.
//
//	struct pv_header {
//		int8_t pv_uuid[ID_LEN];
//		uint64_t device_size_xl;	/* Bytes */
//		struct disk_locn disk_areas_xl[0];	/* Two lists */
//	} __attribute__ ((packed));
type pvHeader struct {
	UUID         [uuidLen]byte
	DeviceSize   uint64
	DataAreas    [2]diskLocn // one area (size 0: to the end of the device), then the terminator
	MetadataArea [2]diskLocn // one area, then the terminator
}

// pvHeaderExtension follows the two area lists of the PV header.
//
//	struct pv_header_extension {
//		uint32_t version;
//		uint32_t flags;
//		struct disk_locn bootloader_areas_xl[0];	/* zero-terminated */
//	} __attribute__ ((packed));
type pvHeaderExtension struct {
	Version     uint32
	Flags       uint32
	Bootloaders [1]diskLocn // no bootloader area: just the terminator
}

// labelSectorContents is everything in the label sector, in order. The rest
// of the sector is zero.
type labelSectorContents struct {
	Label labelHeader
	PV    pvHeader
	Ext   pvHeaderExtension
}

// rawLocn locates one copy of the VG text inside a metadata area. Offset is
// relative to the start of the area.
//
//	struct raw_locn {
//		uint64_t offset;	/* Offset in bytes to start sector */
//		uint64_t size;		/* Bytes */
//		uint32_t checksum;
//		uint32_t flags;		/* RAW_LOCN_IGNORED = 0x1 */
//	} __attribute__ ((packed));
type rawLocn struct {
	Offset   uint64
	Size     uint64
	Checksum uint32
	Flags    uint32
}

// mdaHeader is the first sector of a metadata area. In C raw_locns is a
// zero-terminated list whose first entry is the committed text and whose
// second is the precommit copy while a write is in flight; here it is the
// committed entry and the terminator, which LVM reads as an empty precommit.
//
//	struct mda_header {
//		uint32_t checksum_xl;	/* Checksum of rest of mda_header */
//		int8_t magic[16];	/* To aid scans for metadata */
//		uint32_t version;
//		uint64_t start;		/* Absolute start byte of mda_header */
//		uint64_t size;		/* Size of metadata area */
//		struct raw_locn raw_locns[0];	/* NULL-terminated list */
//	} __attribute__ ((packed));
type mdaHeader struct {
	Checksum uint32
	Magic    [16]byte
	Version  uint32
	Start    uint64
	Size     uint64
	RawLocns [2]rawLocn
}

// checksum is LVM's calc_crc: CRC-32 with a non-standard initial value and no
// final inversion. Go's crc32.Update inverts on the way in and out, so both
// ends are compensated.
func checksum(b []byte) uint32 {
	return ^crc32.Update(^uint32(crcInit), crc32.IEEETable, b)
}

// marshalSector marshals v and pads it with zeros to n bytes.
func marshalSector(v any, n int) []byte {
	b, err := binary.Append(make([]byte, 0, n), binary.LittleEndian, v)
	if err != nil {
		panic(err) // v is a fixed-size struct of this package
	}
	if len(b) > n {
		panic(fmt.Sprintf("lvm: %T is %d bytes, more than %d", v, len(b), n))
	}
	return append(b, make([]byte, n-len(b))...)
}

// labelSectorBytes builds sector 1: the label header followed by the PV
// header and its extension. dataStart is the byte offset of the data area
// (pe_start); the metadata area is [mdaStart, mdaStart+mdaSize).
func labelSectorBytes(uuid string, devSize, dataStart, mdaSize uint64) []byte {
	c := labelSectorContents{
		Label: labelHeader{Sector: labelSector, Offset: labelOffset},
		PV: pvHeader{
			DeviceSize:   devSize,
			DataAreas:    [2]diskLocn{{Offset: dataStart}},
			MetadataArea: [2]diskLocn{{Offset: mdaStart, Size: mdaSize}},
		},
		Ext: pvHeaderExtension{Version: pvExtVer, Flags: pvExtUsed},
	}
	copy(c.Label.ID[:], labelMagic)
	copy(c.Label.Type[:], labelType)
	copy(c.PV.UUID[:], uuid)

	b := marshalSector(&c, SectorSize)
	// The CRC covers the sector from the offset field to its end, and is
	// itself stored at bytes 16..19 of the label header.
	binary.LittleEndian.PutUint32(b[16:], checksum(b[20:]))
	return b
}

// parseLabelSector is the inverse of labelSectorBytes. It checks the magic,
// the sector number and the CRC.
func parseLabelSector(b []byte) (labelSectorContents, error) {
	var c labelSectorContents
	if len(b) != SectorSize {
		return c, fmt.Errorf("label sector is %d bytes, want %d", len(b), SectorSize)
	}
	if _, err := binary.Decode(b, binary.LittleEndian, &c); err != nil {
		return c, err
	}
	switch {
	case string(c.Label.ID[:]) != labelMagic:
		return c, fmt.Errorf("label id is %q", c.Label.ID[:])
	case c.Label.Sector != labelSector:
		return c, fmt.Errorf("label says sector %d", c.Label.Sector)
	case string(c.Label.Type[:]) != labelType:
		return c, fmt.Errorf("label type is %q", c.Label.Type[:])
	case c.Label.Offset != labelOffset:
		return c, fmt.Errorf("pv header offset is %d, want %d", c.Label.Offset, labelOffset)
	}
	if want := checksum(b[20:]); c.Label.CRC != want {
		return c, fmt.Errorf("label crc %#x, want %#x", c.Label.CRC, want)
	}
	return c, nil
}

// mdaHeaderBytes builds the header sector of a metadata area at byte offset
// start on the PV. current is the committed text copy.
func mdaHeaderBytes(start, size uint64, current rawLocn) []byte {
	h := mdaHeader{Version: mdaVersion, Start: start, Size: size, RawLocns: [2]rawLocn{current}}
	copy(h.Magic[:], mdaMagic)
	b := marshalSector(&h, mdaHeaderLen)
	binary.LittleEndian.PutUint32(b, checksum(b[4:]))
	return b
}

// parseMDAHeader is the inverse of mdaHeaderBytes. It checks the magic,
// version and CRC.
func parseMDAHeader(b []byte) (mdaHeader, error) {
	var h mdaHeader
	if len(b) != mdaHeaderLen {
		return h, fmt.Errorf("mda header is %d bytes, want %d", len(b), mdaHeaderLen)
	}
	if _, err := binary.Decode(b, binary.LittleEndian, &h); err != nil {
		return h, err
	}
	switch {
	case string(h.Magic[:]) != mdaMagic:
		return h, fmt.Errorf("mda magic is %q", h.Magic[:])
	case h.Version != mdaVersion:
		return h, fmt.Errorf("mda version %d", h.Version)
	}
	if want := checksum(b[4:]); h.Checksum != want {
		return h, fmt.Errorf("mda header crc %#x, want %#x", h.Checksum, want)
	}
	return h, nil
}
