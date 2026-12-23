//go:build integration

// These tests activate offline-written volume groups with real LVM and the
// kernel. They need root:
//
//	go test -tags=integration -exec sudo ./pkg/offline/lvm/
package lvm

import (
	"bytes"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/alexbathome/sparsely/pkg/sparsely/spec"
)

const pvBytes = 101 * spec.MiB // 25 extents

func command(t *testing.T, args ...string) string {
	t.Helper()
	cmd := exec.Command(args[0], args[1:]...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("%s: %v\n%s%s", strings.Join(args, " "), err, &stdout, &stderr)
	}
	return strings.TrimSpace(stdout.String())
}

// host is a set of loop devices and an LVM that sees nothing else.
type host struct {
	loops  []string
	config string
}

func newHost(t *testing.T, paths []string) host {
	t.Helper()
	if os.Geteuid() != 0 {
		t.Fatal("integration tests need root: go test -tags=integration -exec sudo")
	}
	var h host
	var accept strings.Builder
	for _, p := range paths {
		loop := command(t, "losetup", "--find", "--show", p)
		t.Cleanup(func() { command(t, "losetup", "--detach", loop) })
		h.loops = append(h.loops, loop)
		fmt.Fprintf(&accept, `"a|^%s$|", `, loop)
	}
	h.config = fmt.Sprintf(`devices { use_devicesfile = 0 filter = [ %s"r|.*|" ] }`, &accept)
	command(t, "udevadm", "settle")
	return h
}

func (h host) lvm(t *testing.T, name string, args ...string) string {
	t.Helper()
	return command(t, append([]string{"lvm", name, "--config", h.config}, args...)...)
}

func imageFiles(t *testing.T, n int) []string {
	t.Helper()
	dir := t.TempDir()
	var paths []string
	for i := range n {
		p := filepath.Join(dir, fmt.Sprintf("pv%d.img", i))
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Truncate(p, pvBytes); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, p)
	}
	return paths
}

var raidCases = []struct {
	level                string
	pvs, stripes, mirror int
}{
	{"raid0", 3, 3, 0},
	{"raid1", 2, 0, 1},
	{"raid1", 3, 0, 2},
	{"raid5", 3, 2, 0},
	{"raid5", 5, 4, 0},
	{"raid6", 5, 3, 0},
	{"raid10", 4, 2, 1},
}

func TestKernelActivatesRaid(t *testing.T) {
	for _, tt := range raidCases {
		t.Run(fmt.Sprintf("%s_%d", tt.level, tt.pvs), func(t *testing.T) {
			name := fmt.Sprintf("sparsely_test_%d", os.Getpid())
			raid := &spec.Raid{Level: tt.level, Stripes: tt.stripes, Mirrors: tt.mirror}
			vg := spec.VG{Name: name, PVs: make([]int, tt.pvs), LVs: []spec.LV{
				{Name: "a", Size: "24M", Raid: raid},
				{Name: "b", Size: "100%FREE", Raid: raid},
			}}
			paths := imageFiles(t, tt.pvs)
			var devs []Device
			for _, p := range paths {
				f, err := os.OpenFile(p, os.O_RDWR, 0)
				if err != nil {
					t.Fatal(err)
				}
				defer f.Close()
				devs = append(devs, Device{W: f, Size: pvBytes})
			}
			v, err := Create(vg, devs, Options{})
			if err != nil {
				t.Fatal(err)
			}
			// Random runs over each LV, ending at its last byte.
			want := map[string][]byte{}
			rng := rand.NewChaCha8([32]byte{3})
			for _, lv := range v.LVs {
				b := make([]byte, lv.Size)
				for _, off := range []int64{0, 100_000, lv.Size/2 - 7, lv.Size - 300_000} {
					run := b[off : off+300_000]
					if _, err := rng.Read(run); err != nil {
						t.Fatal(err)
					}
					if _, err := lv.WriterAt().WriteAt(run, off); err != nil {
						t.Fatal(err)
					}
				}
				want[lv.Name] = b
			}

			h := newHost(t, paths)
			t.Cleanup(func() { h.lvm(t, "vgchange", "-an", name) })
			h.lvm(t, "vgchange", "-ay", name)
			command(t, "udevadm", "settle")
			for _, lv := range v.LVs {
				f, err := os.Open("/dev/" + name + "/" + lv.Name)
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
				if !bytes.Equal(got, want[lv.Name]) {
					t.Errorf("%s: kernel reads %d bytes that differ from the %d written", lv.Name, len(got), len(want[lv.Name]))
				}
				if tt.level == "raid0" {
					continue
				}
				full := name + "/" + lv.Name
				report := func(field string) string { return h.lvm(t, "lvs", "--noheadings", "-o", field, full) }
				// No resync may be pending: the array must arrive in sync.
				if got := report("sync_percent"); got != "100.00" {
					t.Errorf("%s: sync_percent = %s on activation", lv.Name, got)
				}
				if n := h.scrub(t, full); n != 0 {
					t.Errorf("%s: mismatch count = %d, want 0", lv.Name, n)
				}
				if got := report("lv_health_status"); got != "" {
					t.Errorf("%s: health = %q", lv.Name, got)
				}
			}
		})
	}
}

// scrub has the kernel check every mirror and parity block of a raid LV and
// returns the mismatch count.
func (h host) scrub(t *testing.T, lv string) int {
	t.Helper()
	report := func(field string) string { return h.lvm(t, "lvs", "--noheadings", "-o", field, lv) }
	h.lvm(t, "lvchange", "--syncaction", "check", lv)
	for deadline := time.Now().Add(time.Minute); report("raid_sync_action") != "idle"; {
		if time.Now().After(deadline) {
			t.Fatal("check did not finish")
		}
		time.Sleep(100 * time.Millisecond)
	}
	n, err := strconv.Atoi(report("raid_mismatch_count"))
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// TestScrubDetectsCorruption guards against a scrub that passes because it
// never ran.
func TestScrubDetectsCorruption(t *testing.T) {
	for _, tt := range raidCases {
		if tt.level == "raid0" {
			continue
		}
		t.Run(fmt.Sprintf("%s_%d", tt.level, tt.pvs), func(t *testing.T) {
			name := fmt.Sprintf("sparsely_bad_%d", os.Getpid())
			paths := imageFiles(t, tt.pvs)
			var devs []Device
			var files []*os.File
			for _, p := range paths {
				f, err := os.OpenFile(p, os.O_RDWR, 0)
				if err != nil {
					t.Fatal(err)
				}
				defer f.Close()
				files = append(files, f)
				devs = append(devs, Device{W: f, Size: pvBytes})
			}
			v, err := Create(spec.VG{Name: name, PVs: make([]int, tt.pvs), LVs: []spec.LV{
				{Name: "a", Size: "24M", Raid: &spec.Raid{Level: tt.level, Stripes: tt.stripes, Mirrors: tt.mirror}},
			}}, devs, Options{})
			if err != nil {
				t.Fatal(err)
			}
			image := v.LV("a").raid.images[1].Segments[0]
			if _, err := files[1].WriteAt([]byte("corrupt"), image.PVOffset); err != nil {
				t.Fatal(err)
			}

			h := newHost(t, paths)
			t.Cleanup(func() { h.lvm(t, "vgchange", "-an", name) })
			h.lvm(t, "vgchange", "-ay", name)
			if n := h.scrub(t, name+"/a"); n == 0 {
				t.Error("mismatch count = 0 on a corrupted array")
			}
		})
	}
}

// TestSizesMatchLvcreate builds the same LVs with real lvcreate.
func TestSizesMatchLvcreate(t *testing.T) {
	for _, tt := range raidCases {
		t.Run(fmt.Sprintf("%s_%d", tt.level, tt.pvs), func(t *testing.T) {
			name := fmt.Sprintf("sparsely_ref_%d", os.Getpid())
			h := newHost(t, imageFiles(t, tt.pvs))
			h.lvm(t, "pvcreate", append([]string{"-y"}, h.loops...)...)
			for _, sizes := range [][]string{{"10M", "50%FREE", "100%FREE"}, {"33%VG", "20M", "50%VG"}} {
				h.lvm(t, "vgcreate", append([]string{name}, h.loops...)...)
				lvs := []spec.LV{}
				want := []string{}
				for i, size := range sizes {
					lv := "lv" + strconv.Itoa(i)
					lvs = append(lvs, spec.LV{Name: lv, Size: size, Raid: &spec.Raid{Level: tt.level, Stripes: tt.stripes, Mirrors: tt.mirror}})
					args := []string{"-y", "-Zn", "-Wn", "--type", tt.level, "-n", lv}
					if tt.stripes > 0 {
						args = append(args, "--stripes", strconv.Itoa(tt.stripes))
					}
					if tt.mirror > 0 {
						args = append(args, "--mirrors", strconv.Itoa(tt.mirror))
					}
					if strings.Contains(size, "%") {
						args = append(args, "--extents", size)
					} else {
						args = append(args, "--size", size)
					}
					// lvcreate may find no room for a later LV; so must we.
					out, err := exec.Command("lvm", append([]string{"lvcreate", "--config", h.config}, append(args, name)...)...).CombinedOutput()
					if err != nil {
						t.Logf("lvcreate %s: %s", size, out)
						want = append(want, "error")
						break
					}
					want = append(want, h.lvm(t, "lvs", "--noheadings", "--nosuffix", "--units", "b", "-o", "lv_size", name+"/"+lv))
				}
				h.lvm(t, "vgremove", "-ff", "-y", name)

				var got []string
				for n := 1; n <= len(want); n++ {
					var devs []Device
					for range tt.pvs {
						devs = append(devs, Device{W: newSparse(), Size: pvBytes})
					}
					v, err := Layout(spec.VG{Name: name, PVs: make([]int, tt.pvs), LVs: lvs[:n]}, devs, Options{})
					if err != nil {
						t.Logf("Layout: %v", err)
						got = append(got, "error")
						break
					}
					got = append(got, strconv.FormatInt(v.LVs[n-1].Size, 10))
				}
				if fmt.Sprint(got) != fmt.Sprint(want) {
					t.Errorf("sizes %v: got %v, want %v", sizes, got, want)
				}
			}
		})
	}
}
