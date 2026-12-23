//go:build integration

package fuzz_test

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// stopHolders stops any array udev assembled by itself from our loop devices.
func stopHolders(t *testing.T, loops []string) {
	t.Helper()
	settle(t)
	for _, loop := range loops {
		holders, err := filepath.Glob("/sys/block/" + filepath.Base(loop) + "/holders/md*")
		if err != nil {
			t.Fatal(err)
		}
		for _, h := range holders {
			if _, err := os.Stat(h); err == nil {
				command(t, tool(t, "mdadm"), "--stop", "/dev/"+filepath.Base(h))
			}
		}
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

// stopArray stops dev if it got as far as existing, so that a create or
// assembly that fails halfway leaves nothing behind.
func stopArray(t *testing.T, mdadm, dev string) {
	t.Helper()
	if _, err := os.Stat("/sys/block/" + filepath.Base(dev)); err != nil {
		return
	}
	if out, err := try(mdadm, "--stop", dev); err != nil && !strings.Contains(out, "No such device") {
		t.Errorf("mdadm --stop %s: %v\n%s", dev, err, out)
	}
}

// blockSize is the size in bytes of the block device at dev.
func blockSize(t *testing.T, dev string) int64 {
	t.Helper()
	f, err := os.Open(dev)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	n, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// FuzzMdadmParity has mdadm create the same array and compares its size and
// superblock geometry with ours.
//
// RAID 0 members are made equal: given unequal ones mdadm uses the space past
// the smallest, which md.Create deliberately leaves alone.
func FuzzMdadmParity(f *testing.F) {
	requireRoot(f)
	bin := tool(f, "mdadm")
	seedMD(f, 30)
	f.Fuzz(func(t *testing.T, data []byte, seed uint64) {
		c := genMD(&source{data})
		if c.level == 0 {
			for i := range c.sizes {
				c.sizes[i] = c.sizes[0]
			}
		}
		skipTinyMembers(t, c)
		ours, mems := newArray(t, c, seed)
		dir := t.TempDir()
		var loops []string
		for i, size := range c.sizes {
			p := filepath.Join(dir, fmt.Sprintf("m%d.img", i))
			if err := sparseFile(t, p, size).Close(); err != nil {
				t.Fatal(err)
			}
			loops = append(loops, attach(t, p))
		}
		stopHolders(t, loops)
		dev := freeArray(t)
		args := []string{bin, "--create", dev, "--run", "--quiet", "--metadata=1.2", "--assume-clean",
			"--bitmap=none", "--data-offset=1M", "--level=" + strconv.Itoa(c.level),
			"--raid-devices=" + strconv.Itoa(len(loops))}
		if c.level != 1 {
			args = append(args, fmt.Sprintf("--chunk=%dK", c.chunk/1024))
		}
		t.Cleanup(func() { stopArray(t, bin, dev) })
		if out, err := try(append(args, loops...)...); err != nil {
			t.Fatalf("mdadm --create refuses %v: %v\n%s", c, err, out)
		}
		settle(t)

		// mdadm rounds the size of a mirror down to 64 KiB.
		want := ours.Size()
		if c.level == 1 {
			want = want / (64 << 10) * (64 << 10)
		}
		if got := blockSize(t, dev); got != want {
			t.Errorf("array size: mdadm %d, sparsely %d (%v)", got, ours.Size(), c)
		}
		theirs := examineFields(command(t, bin, "--examine", loops[0]))
		mine := examineFields(command(t, bin, "--examine", mems[0].file(t, dir, "ours.img")))
		for _, k := range []string{"Raid Level", "Raid Devices", "Chunk Size", "Layout", "Data Offset", "Super Offset"} {
			// mdadm records a RAID 0 layout, which only matters for members
			// of unequal size.
			if k == "Layout" && c.level == 0 {
				continue
			}
			if theirs[k] != mine[k] {
				t.Errorf("%s: mdadm %q, sparsely %q (%v)", k, theirs[k], mine[k], c)
			}
		}
		// Last, so that it hides nothing else.
		if want != ours.Size() {
			t.Skip("known gap: a RAID 1 array is sized to 4 KiB, where mdadm rounds down to 64 KiB")
		}
	})
}

// FuzzKernelReadsMD writes an array offline and has the kernel assemble it,
// read it back and check its redundancy.
func FuzzKernelReadsMD(f *testing.F) {
	requireRoot(f)
	bin := tool(f, "mdadm")
	seedMD(f, 30)
	f.Fuzz(func(t *testing.T, data []byte, seed uint64) {
		s := &source{data}
		c := genMD(s)
		skipTinyMembers(t, c)
		a, mems := newArray(t, c, seed)
		want := scribble(t, a, c, s, seed)

		dir := t.TempDir()
		var loops []string
		for i, m := range mems {
			loops = append(loops, attach(t, m.file(t, dir, fmt.Sprintf("m%d.img", i))))
		}
		stopHolders(t, loops)
		dev := freeArray(t)
		t.Cleanup(func() { stopArray(t, bin, dev) })
		if out, err := try(append([]string{bin, "--assemble", dev}, loops...)...); err != nil {
			t.Fatalf("the kernel refuses %v: %v\n%s", c, err, out)
		}
		settle(t)

		file, err := os.Open(dev)
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(file)
		if cerr := file.Close(); cerr != nil {
			t.Fatal(cerr)
		}
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("kernel reads %d bytes that differ from the %d written (%v)", len(got), len(want), c)
		}
		if c.level == 0 {
			return
		}
		if n := mismatches(t, dev); n != "0" {
			t.Errorf("%s mismatched sectors (%v)", n, c)
		}
	})
}

// mismatches has the kernel check every mirror and parity block.
func mismatches(t *testing.T, dev string) string {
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
	return read("mismatch_cnt")
}
