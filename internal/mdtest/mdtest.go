//go:build unix

// Package mdtest helps tests that bring up md arrays on the host's kernel.
package mdtest

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// FreeArray returns an md device path that is unused, and reserves it until
// the test ends. Left to pick one, mdadm can choose a stopped device that the
// kernel has not yet removed.
//
// "go test ./..." runs packages at the same time, each in its own process, so
// that a number is unused is not enough: another test may be about to take
// it. A lock file per number settles who does.
func FreeArray(t testing.TB) string {
	t.Helper()
	for n := 200; n < 512; n++ {
		release, err := reserve(filepath.Join(os.TempDir(), fmt.Sprintf("sparsely-test-md%d.lock", n)))
		if err != nil {
			t.Fatalf("reserve md%d: %v", n, err)
		}
		if release == nil {
			continue // another test has it
		}
		if _, err := os.Stat(fmt.Sprintf("/sys/block/md%d", n)); errors.Is(err, fs.ErrNotExist) {
			// Callers stop the array in a later Cleanup, which runs earlier.
			t.Cleanup(release)
			return fmt.Sprintf("/dev/md%d", n)
		}
		release()
	}
	t.Fatal("no free md device number")
	return ""
}

// reserve locks the file at path and returns the function that unlocks it, or
// nil if the lock is taken. The file stays: removing it would let two tests
// lock different files of the same name. The kernel drops the lock of a test
// that is killed.
func reserve(path string) (release func(), err error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close() // nothing was written
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, nil
		}
		return nil, fmt.Errorf("lock %s: %w", path, err)
	}
	return func() { _ = f.Close() }, nil // closing unlocks; nothing was written
}
