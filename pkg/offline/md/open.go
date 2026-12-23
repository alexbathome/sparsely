package md

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"
)

// ErrNoSuperblock means a device is not an md member.
var ErrNoSuperblock = errors.New("md: no superblock")

// Member describes one member of an array, as its superblock tells it.
type Member struct {
	SetUUID [16]byte
	Name    string // without any "host:" prefix
	Level   int
	Role    int // position in the array

	sb superblock
}

// Examine reads the version 1.2 superblock of a device.
func Examine(r io.ReaderAt) (Member, error) {
	b := make([]byte, sbLen)
	if _, err := r.ReadAt(b, sbSector*sectorSize); err != nil {
		if errors.Is(err, io.EOF) {
			return Member{}, ErrNoSuperblock
		}
		return Member{}, fmt.Errorf("md: read superblock: %w", err)
	}
	if binary.LittleEndian.Uint32(b) != sbMagic {
		return Member{}, ErrNoSuperblock
	}
	var m Member
	if _, err := binary.Decode(b, binary.LittleEndian, &m.sb); err != nil {
		return Member{}, fmt.Errorf("md: decode superblock: %w", err)
	}
	sb := &m.sb
	if sb.MajorVersion != sbMajor || sb.MaxDev > (4096-256)/2 || sb.DevNumber >= sb.MaxDev {
		return Member{}, errors.New("md: unsupported superblock")
	}
	// The role table is as long as max_dev says, which need not be ours.
	raw := make([]byte, 256+2*int(sb.MaxDev))
	if _, err := r.ReadAt(raw, sbSector*sectorSize); err != nil {
		return Member{}, fmt.Errorf("md: read superblock: %w", err)
	}
	role := binary.LittleEndian.Uint16(raw[256+2*sb.DevNumber:])
	binary.LittleEndian.PutUint32(raw[csumOffset:], 0)
	if checksum(raw) != sb.Checksum {
		return Member{}, errors.New("md: superblock checksum mismatch")
	}
	name := strings.TrimRight(string(sb.SetName[:]), "\x00")
	if _, after, ok := strings.Cut(name, ":"); ok {
		name = after
	}
	m.SetUUID, m.Name, m.Level, m.Role = sb.SetUUID, name, int(int32(sb.Level)), int(role)
	return m, nil
}

// OpenMember pairs a superblock with the device it was read from.
type OpenMember struct {
	Member
	RW Storage
}

// Open returns the array made of members, in any order. It must be complete,
// clean and of a layout this package writes, so that writes through the result
// keep it consistent.
func Open(members []OpenMember) (*Array, error) {
	if len(members) == 0 {
		return nil, errors.New("md: no members")
	}
	first := members[0].sb
	fail := func(format string, args ...any) (*Array, error) {
		return nil, fmt.Errorf("md %s: "+format, append([]any{members[0].Name}, args...)...)
	}
	if len(members) != int(first.RaidDisks) {
		return fail("found %d of %d members", len(members), first.RaidDisks)
	}
	byRole := make([]Storage, len(members))
	for _, m := range members {
		sb := m.sb
		switch {
		case sb.SetUUID != first.SetUUID || sb.Level != first.Level || sb.Layout != first.Layout ||
			sb.ChunkSize != first.ChunkSize || sb.Size != first.Size || sb.DataOffset != first.DataOffset:
			return fail("members disagree about the array")
		case sb.Events != first.Events || sb.ResyncOffset != ^uint64(0):
			return fail("array is not clean")
		// Only a write-intent bitmap is harmless to leave alone.
		case sb.FeatureMap&^1 != 0:
			return fail("unsupported features %#x", sb.FeatureMap)
		case m.Role >= len(members) || byRole[m.Role] != nil:
			return fail("member roles are incomplete")
		}
		byRole[m.Role] = m.RW
	}
	level := int(int32(first.Level))
	wantLayout := map[int]uint32{5: layoutLeftSymmetric, 6: layoutLeftSymmetric, 10: layoutNear2}
	if first.Layout != wantLayout[level] && level != 0 {
		return fail("unsupported level %d layout %#x", level, first.Layout)
	}
	memberSize := int64(first.Size) * sectorSize
	chunk := int64(first.ChunkSize) * sectorSize
	if level == 0 {
		// RAID 0 takes its sizes from data_size; unequal ones make zones.
		for _, m := range members {
			if m.sb.DataSize != first.DataSize {
				return fail("raid 0 members of unequal size are not supported")
			}
		}
		if chunk > 0 {
			memberSize = int64(first.DataSize) * sectorSize / chunk * chunk
		}
	}
	a, err := Assemble(Geometry{Level: level, ChunkSize: chunk, MemberSize: memberSize}, byRole)
	if err != nil {
		return nil, err
	}
	a.start = int64(first.DataOffset) * sectorSize
	return a, nil
}
