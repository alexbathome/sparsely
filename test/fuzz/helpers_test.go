package fuzz_test

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// fixedTime keeps generated metadata independent of the clock, so that a
// failing input reproduces byte for byte.
var fixedTime = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

// source turns fuzz input into structured choices. Once the input runs out,
// every choice is the first one, so short inputs make small cases.
type source struct{ b []byte }

func (s *source) byte() byte {
	if len(s.b) == 0 {
		return 0
	}
	c := s.b[0]
	s.b = s.b[1:]
	return c
}

// intn returns a choice in [0, n).
func (s *source) intn(n int) int {
	if n <= 1 {
		return 0
	}
	var v uint32
	for limit := 1; limit < n; limit <<= 8 {
		v = v<<8 | uint32(s.byte())
	}
	return int(v % uint32(n))
}

// between returns a choice in [lo, hi].
func (s *source) between(lo, hi int) int { return lo + s.intn(hi-lo+1) }

func (s *source) bool() bool { return s.byte()&1 != 0 }

func pick[T any](s *source, v []T) T { return v[s.intn(len(v))] }

// randomInputs returns n fuzz inputs that are the same on every run. They give
// plain "go test" broad coverage without a corpus of files.
func randomInputs(n int) [][]byte {
	r := rand.New(rand.NewPCG(1, 2))
	out := make([][]byte, n)
	for i := range out {
		out[i] = make([]byte, 160)
		for j := range out[i] {
			out[i][j] = byte(r.Uint32())
		}
	}
	return out
}

const pageSize = 4096

// memDev is a sparse in-memory device. Unwritten bytes read as zeros.
type memDev struct {
	size  int64
	pages map[int64]*[pageSize]byte
}

func newMemDev(size int64) *memDev {
	return &memDev{size: size, pages: map[int64]*[pageSize]byte{}}
}

func (d *memDev) WriteAt(p []byte, off int64) (int, error) {
	if off < 0 || int64(len(p)) > d.size-off {
		return 0, fmt.Errorf("write of %d bytes at %d is outside the %d-byte device", len(p), off, d.size)
	}
	for done := 0; done < len(p); {
		pos := off + int64(done)
		page := d.pages[pos/pageSize]
		if page == nil {
			page = new([pageSize]byte)
			d.pages[pos/pageSize] = page
		}
		done += copy(page[pos%pageSize:], p[done:])
	}
	return len(p), nil
}

func (d *memDev) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 || int64(len(p)) > d.size-off {
		return 0, io.ErrUnexpectedEOF
	}
	for done := 0; done < len(p); {
		pos := off + int64(done)
		n := min(len(p)-done, int(pageSize-pos%pageSize))
		if page := d.pages[pos/pageSize]; page != nil {
			copy(p[done:done+n], page[pos%pageSize:])
		} else {
			clear(p[done : done+n])
		}
		done += n
	}
	return len(p), nil
}

// bytes returns [off, off+n).
func (d *memDev) bytes(t testing.TB, off, n int64) []byte {
	t.Helper()
	b := make([]byte, n)
	if _, err := d.ReadAt(b, off); err != nil {
		t.Fatalf("read %d bytes at %d: %v", n, off, err)
	}
	return b
}

// file writes the device to a sparse file and returns its path.
func (d *memDev) file(t testing.TB, dir, name string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	f := sparseFile(t, path, d.size)
	keys := make([]int64, 0, len(d.pages))
	for k := range d.pages {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		n := min(pageSize, d.size-k*pageSize)
		if _, err := f.WriteAt(d.pages[k][:n], k*pageSize); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

// sparseFile creates a file of the given size that occupies no space yet.
func sparseFile(t testing.TB, path string, size int64) *os.File {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	// Callers that need the data close f themselves; this only releases the
	// descriptor, so a second close is expected and its error ignored.
	t.Cleanup(func() { _ = f.Close() })
	if err := f.Truncate(size); err != nil {
		t.Fatal(err)
	}
	return f
}

// tool returns the path of an external program. Without it a unit test skips
// and an integration test fails. Call it from the fuzz target's f, so that
// the whole target is skipped rather than every input.
func tool(tb testing.TB, name string) string {
	tb.Helper()
	p, err := exec.LookPath(name)
	if err != nil {
		p = "/usr/sbin/" + name
		if _, err := os.Stat(p); err != nil {
			if integration {
				tb.Fatalf("%s is not installed", name)
			}
			tb.Skipf("%s is not installed", name)
		}
	}
	return p
}

// command runs args and returns what it wrote to stdout, failing the test if
// it does not succeed.
func command(t testing.TB, args ...string) string {
	t.Helper()
	out, err := try(args...)
	if err != nil {
		t.Fatalf("%s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return out
}

// try is command without the failure. On error the result also holds stderr,
// which is otherwise dropped: LVM and losetup print warnings there.
func try(args ...string) (string, error) {
	var stdout, stderr bytes.Buffer
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if err != nil {
		stdout.Write(stderr.Bytes())
	}
	return strings.TrimSpace(stdout.String()), err
}

// lvmCRC is LVM's calc_crc, reimplemented bit by bit so that the tests do not
// trust the writer's own version.
func lvmCRC(b []byte) uint32 {
	crc := uint32(0xf597a6cf)
	for _, c := range b {
		crc ^= uint32(c)
		for range 8 {
			crc = crc>>1 ^ 0xedb88320&-(crc&1)
		}
	}
	return crc
}

var le = binary.LittleEndian
