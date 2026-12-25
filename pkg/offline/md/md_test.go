package md

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alexbathome/sparsely/pkg/sparsely/spec"
)

const (
	testChunk   = 64 << 10
	testDevSize = DataStart + 16*testChunk
)

var arrays = []struct{ level, devs, dataDevs int }{
	{0, 2, 2}, {0, 3, 3},
	{1, 2, 1}, {1, 3, 1},
	{4, 3, 2},
	{5, 3, 2}, {5, 5, 4},
	{6, 4, 2}, {6, 6, 4},
	{10, 2, 1}, {10, 4, 2},
	{10, 3, 0}, // capacity is not a whole number of members
}

// newArray creates an array on sparse files and returns their paths too.
func newArray(t *testing.T, level, n int) (*Array, []string) {
	t.Helper()
	dir := t.TempDir()
	cfg := spec.MD{Name: "test", Level: level}
	var devs []Device
	var paths []string
	for i := range n {
		path := filepath.Join(dir, fmt.Sprintf("d%d.img", i))
		f, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := f.Close(); err != nil {
				t.Error(err)
			}
		})
		if err := f.Truncate(testDevSize); err != nil {
			t.Fatal(err)
		}
		devs = append(devs, Device{RW: f, Size: testDevSize})
		paths = append(paths, path)
		cfg.Devices = append(cfg.Devices, i+1)
	}
	seed := uint64(1)
	a, err := Create(cfg, devs, Options{ChunkSize: testChunk, Seed: &seed})
	if err != nil {
		t.Fatal(err)
	}
	return a, paths
}

// scribble writes random runs across the array, including its last byte, and
// returns what the whole array should now read as.
func scribble(t *testing.T, a *Array) []byte {
	t.Helper()
	want := make([]byte, a.Size())
	rng := rand.NewChaCha8([32]byte{7})
	r := rand.New(rng)
	for i := range 40 {
		b := make([]byte, 1+r.IntN(3*testChunk))
		if _, err := rng.Read(b); err != nil {
			t.Fatal(err)
		}
		off := r.Int64N(a.Size() - int64(len(b)))
		if i == 0 {
			off = a.Size() - int64(len(b))
		}
		if _, err := a.WriteAt(b, off); err != nil {
			t.Fatal(err)
		}
		copy(want[off:], b)
	}
	return want
}

func TestReadBackAndRedundancy(t *testing.T) {
	for _, tt := range arrays {
		t.Run(fmt.Sprintf("raid%d_%d", tt.level, tt.devs), func(t *testing.T) {
			a, paths := newArray(t, tt.level, tt.devs)
			if got, want := a.Size(), int64(tt.dataDevs*16*testChunk); tt.dataDevs > 0 && got != want {
				t.Errorf("Size() = %d, want %d", got, want)
			}
			want := scribble(t, a)
			got := make([]byte, a.Size())
			if _, err := a.ReadAt(got, 0); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, want) {
				t.Fatal("array does not read back what was written")
			}
			if tt.level < 4 || tt.level > 6 {
				return
			}
			// P is the XOR of the data, so each stripe XORs to zero over all
			// members but Q's.
			members := make([][]byte, len(paths))
			for i, p := range paths {
				b, err := os.ReadFile(p)
				if err != nil {
					t.Fatal(err)
				}
				members[i] = b[DataStart:]
			}
			for off := range 16 * testChunk {
				q := -1
				if tt.level == 6 {
					p := tt.devs - 1 - (off/testChunk)%tt.devs
					q = (p + 1) % tt.devs
				}
				var x byte
				for i, m := range members {
					if i != q {
						x ^= m[off]
					}
				}
				if x != 0 {
					t.Fatalf("P parity wrong at member offset %d", off)
				}
			}
		})
	}
}

func TestOutOfRange(t *testing.T) {
	a, _ := newArray(t, 5, 3)
	for _, off := range []int64{-1, a.Size(), a.Size() - 1} {
		if _, err := a.WriteAt([]byte("ab"), off); err == nil {
			t.Errorf("WriteAt(%d) succeeded", off)
		}
	}
}

func TestExamine(t *testing.T) {
	bin, err := exec.LookPath("mdadm")
	if err != nil {
		bin = "/usr/sbin/mdadm"
		if _, err := os.Stat(bin); err != nil {
			t.Skip("mdadm not installed")
		}
	}
	for _, tt := range arrays {
		t.Run(fmt.Sprintf("raid%d_%d", tt.level, tt.devs), func(t *testing.T) {
			_, paths := newArray(t, tt.level, tt.devs)
			for i, p := range paths {
				out, err := exec.Command(bin, "--examine", p).CombinedOutput()
				if err != nil {
					t.Fatalf("mdadm --examine: %v\n%s", err, out)
				}
				for _, want := range []string{
					fmt.Sprintf("Raid Level : raid%d\n", tt.level),
					fmt.Sprintf("Raid Devices : %d\n", tt.devs),
					fmt.Sprintf("Device Role : Active device %d\n", i),
					"- correct",
				} {
					if !strings.Contains(string(out), want) {
						t.Errorf("mdadm output lacks %q:\n%s", want, out)
					}
				}
			}
		})
	}
}

// TestWriteAtAlignsMirrors writes to arrays whose copies differ, as they do
// after mdadm --assume-clean or lvcreate --nosync on used devices.
func TestWriteAtAlignsMirrors(t *testing.T) {
	for _, tt := range []struct{ level, devs int }{{1, 2}, {1, 3}, {10, 2}, {10, 3}, {10, 4}} {
		t.Run(fmt.Sprintf("raid%d_%d", tt.level, tt.devs), func(t *testing.T) {
			a, _ := newArray(t, tt.level, tt.devs)
			want := bytes.Repeat([]byte{7}, 3*testChunk)
			// Only the first copy already holds what is about to be written.
			_, err := a.each(want, 0, func(b []byte, loc location) error {
				return a.writeMember(loc.data[0], b, a.copyOffset(loc, 0))
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := a.WriteAt(want, 0); err != nil {
				t.Fatal(err)
			}
			_, err = a.each(want, 0, func(b []byte, loc location) error {
				for i, m := range loc.data {
					got := make([]byte, len(b))
					if err := a.readMember(m, got, a.copyOffset(loc, i)); err != nil {
						return err
					}
					if !bytes.Equal(got, b) {
						t.Errorf("copy %d, on member %d, does not hold what was written", i, m)
					}
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}
