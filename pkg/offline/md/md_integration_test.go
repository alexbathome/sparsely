//go:build integration

// These tests assemble offline-written arrays with the real kernel. They need
// root:
//
//	go test -tags=integration -exec sudo ./pkg/offline/md/
package md

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func command(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.Command(args[0], args[1:]...).CombinedOutput()
	if err != nil {
		t.Fatalf("%s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// attach puts path on a loop device, detached again when the test ends.
func attach(t *testing.T, path string) string {
	t.Helper()
	loop := command(t, "losetup", "--find", "--show", path)
	t.Cleanup(func() { command(t, "losetup", "--detach", loop) })
	return loop
}

// stopHolders stops any array udev assembled by itself from our loop devices.
func stopHolders(t *testing.T, loops []string) {
	t.Helper()
	command(t, "udevadm", "settle")
	for _, loop := range loops {
		holders, err := filepath.Glob("/sys/block/" + filepath.Base(loop) + "/holders/md*")
		if err != nil {
			t.Fatal(err)
		}
		for _, h := range holders {
			if _, err := os.Stat(h); err == nil {
				command(t, "mdadm", "--stop", "/dev/"+filepath.Base(h))
			}
		}
	}
}

func requireRoot(t *testing.T) {
	t.Helper()
	if os.Geteuid() != 0 {
		t.Fatal("integration tests need root: go test -tags=integration -exec sudo")
	}
}

// freeArray returns an md device path whose number is unused. Left to pick one,
// mdadm can choose a stopped device that the kernel has not yet removed.
func freeArray(t *testing.T) string {
	t.Helper()
	for n := 200; n < 512; n++ {
		if _, err := os.Stat(fmt.Sprintf("/sys/block/md%d", n)); errors.Is(err, fs.ErrNotExist) {
			return fmt.Sprintf("/dev/md%d", n)
		}
	}
	t.Fatal("no free md device number")
	return ""
}

// assemble has the kernel assemble the members at paths, until the test ends.
func assemble(t *testing.T, paths []string) string {
	t.Helper()
	var loops []string
	for _, p := range paths {
		loops = append(loops, attach(t, p))
	}
	stopHolders(t, loops)
	dev := freeArray(t)
	command(t, append([]string{"mdadm", "--assemble", dev}, loops...)...)
	t.Cleanup(func() { command(t, "mdadm", "--stop", dev) })
	command(t, "udevadm", "settle")
	return dev
}

func TestKernelAssembles(t *testing.T) {
	requireRoot(t)
	for _, tt := range arrays {
		t.Run(fmt.Sprintf("raid%d_%d", tt.level, tt.devs), func(t *testing.T) {
			a, paths := newArray(t, tt.level, tt.devs)
			want := scribble(t, a)

			dev := assemble(t, paths)
			f, err := os.Open(dev)
			if err != nil {
				t.Fatal(err)
			}
			got, err := io.ReadAll(f)
			if cerr := f.Close(); cerr != nil {
				t.Fatal(cerr)
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != len(want) {
				t.Fatalf("kernel array is %d bytes, want %d", len(got), len(want))
			}
			if !bytes.Equal(got, want) {
				t.Fatal("kernel reads different data")
			}
			if tt.level == 0 {
				return
			}
			if got := scrub(t, dev); got != 0 {
				t.Errorf("mismatch_cnt = %d, want 0", got)
			}
		})
	}
}

// TestScrubDetectsCorruption guards against a scrub that passes because it
// never ran.
func TestScrubDetectsCorruption(t *testing.T) {
	requireRoot(t)
	for _, tt := range []struct{ level, devs int }{{1, 2}, {5, 3}, {6, 4}, {10, 4}} {
		t.Run(fmt.Sprintf("raid%d", tt.level), func(t *testing.T) {
			_, paths := newArray(t, tt.level, tt.devs)
			f, err := os.OpenFile(paths[1], os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			_, err = f.WriteAt([]byte("corrupt"), DataStart)
			if cerr := f.Close(); cerr != nil {
				t.Fatal(cerr)
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := scrub(t, assemble(t, paths)); got == 0 {
				t.Error("mismatch_cnt = 0 on a corrupted array")
			}
		})
	}
}

// scrub has the kernel check every mirror and parity block and returns the
// number of mismatched sectors.
func scrub(t *testing.T, dev string) int {
	t.Helper()
	node, err := filepath.EvalSymlinks(dev)
	if err != nil {
		t.Fatal(err)
	}
	sys := "/sys/block/" + filepath.Base(node) + "/md/"
	read := func(name string) string {
		b, err := os.ReadFile(sys + name)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(b))
	}
	if err := os.WriteFile(sys+"sync_action", []byte("check"), 0o644); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(time.Minute); read("sync_action") != "idle"; {
		if time.Now().After(deadline) {
			t.Fatal("check did not finish")
		}
		time.Sleep(50 * time.Millisecond)
	}
	n, err := strconv.Atoi(read("mismatch_cnt"))
	if err != nil {
		t.Fatal(err)
	}
	return n
}
