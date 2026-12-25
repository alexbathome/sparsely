package volume

import (
	"os"
	"syscall"
)

// Flags of fallocate(2), which package syscall does not define.
const (
	fallocKeepSize  = 0x1
	fallocPunchHole = 0x2
)

// punchHole makes n bytes of d at off read as zeros without occupying space.
// It reports whether it could: d may not be a file, or not support holes.
func punchHole(d Storage, off, n int64) bool {
	f, ok := d.(*os.File)
	if !ok {
		return false
	}
	return syscall.Fallocate(int(f.Fd()), fallocKeepSize|fallocPunchHole, off, n) == nil
}
