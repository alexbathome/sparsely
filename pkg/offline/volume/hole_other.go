//go:build !linux

package volume

// punchHole reports that it cannot make holes, so zeros are written instead.
func punchHole(Storage, int64, int64) bool { return false }
