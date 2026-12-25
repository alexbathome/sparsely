//go:build unix

package write

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// sysBlock is where Linux describes block devices.
const sysBlock = "/sys/block"

// claim locks the image until f is closed and checks that nothing else is
// known to use it. Two writers at once would leave mirrors and parity wrong,
// and the kernel would not notice changes under a device it has attached.
//
// It cannot see every user: a virtual machine, for one, leaves no such trace.
func claim(f *os.File, sys string) error {
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return fmt.Errorf("%s is being written by another process", f.Name())
		}
		return fmt.Errorf("lock %s: %w", f.Name(), err)
	}
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	loops, err := filepath.Glob(filepath.Join(sys, "loop*", "loop", "backing_file"))
	if err != nil {
		return err
	}
	for _, l := range loops {
		// A device can be detached while we look, and its file can be out of
		// our reach: then it is not one we can tell to be the image.
		name, err := os.ReadFile(l)
		if err != nil {
			continue
		}
		backing, err := os.Stat(strings.TrimSuffix(string(name), "\n"))
		if err != nil || !os.SameFile(fi, backing) {
			continue
		}
		dev := filepath.Base(filepath.Dir(filepath.Dir(l)))
		return fmt.Errorf("%s is attached to /dev/%s; detach it first (losetup --detach /dev/%s)", f.Name(), dev, dev)
	}
	return nil
}
