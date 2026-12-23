package md

import (
	"fmt"
	"slices"
)

// Geometry describes how data and parity are spread over members, for callers
// that keep their own metadata, as LVM raid volumes do.
type Geometry struct {
	Level      int   // 0, 1, 4, 5, 6 or 10
	ChunkSize  int64 // bytes; ignored for level 1
	MemberSize int64 // bytes of each member; a multiple of ChunkSize unless level 1
	// ZeroRestart selects the RAID 6 layout that LVM uses (md's
	// "ddf-zero-restart") instead of left-symmetric.
	ZeroRestart bool
}

// Assemble returns the array of members laid out as g, with data starting at
// offset 0 of each member. It writes nothing.
func Assemble(g Geometry, members []Storage) (*Array, error) {
	n := len(members)
	minDevs, ok := map[int]int{0: 2, 1: 2, 4: 3, 5: 3, 6: 4, 10: 2}[g.Level]
	if !ok || n < minDevs {
		return nil, fmt.Errorf("md: level %d cannot have %d members", g.Level, n)
	}
	chunk := g.ChunkSize
	if g.Level == 1 {
		chunk = g.MemberSize // every offset maps to itself
	}
	if chunk <= 0 || g.MemberSize <= 0 || g.MemberSize%chunk != 0 {
		return nil, fmt.Errorf("md: member size %d is not a multiple of chunk size %d", g.MemberSize, chunk)
	}
	a := &Array{level: g.Level, chunk: chunk, zeroRestart: g.ZeroRestart, members: slices.Clone(members)}
	switch g.Level {
	case 0:
		a.size = g.MemberSize * int64(n)
	case 1:
		a.size = g.MemberSize
	case 4, 5:
		a.size = g.MemberSize * int64(n-1)
	case 6:
		a.size = g.MemberSize * int64(n-2)
	case 10:
		a.size = g.MemberSize / chunk * int64(n) / 2 * chunk
	}
	return a, nil
}
