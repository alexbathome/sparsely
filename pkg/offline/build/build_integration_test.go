//go:build integration

// This test attaches a built image and brings it up with the kernel, mdadm and
// LVM. It needs root:
//
//	go test -tags=integration -exec sudo ./pkg/offline/build/
package build

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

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

func TestImageComesUp(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Fatal("integration tests need root: go test -tags=integration -exec sudo")
	}
	prefix := fmt.Sprintf("sparsely_img%d_", os.Getpid())
	s := everythingSpec(t, prefix)
	f := newImage(t)
	if err := Image(f, s, Options{}); err != nil {
		t.Fatal(err)
	}

	loop := command(t, "losetup", "--find", "--show", "--partscan", f.Name())
	t.Cleanup(func() { command(t, "losetup", "--detach", loop) })
	command(t, "udevadm", "settle")
	if out := command(t, "sfdisk", "--verify", loop); !strings.Contains(out, "No errors detected") {
		t.Errorf("sfdisk --verify: %s", out)
	}

	vgs := []string{prefix + "a", prefix + "b"}
	// udev may have brought things up by itself; start from nothing.
	deactivate := func() {
		for _, vg := range vgs {
			// The VG may not be active, or known to LVM yet.
			_ = exec.Command("vgchange", "--devicesfile", "", "-an", vg).Run()
		}
		holders, err := filepath.Glob("/sys/block/" + filepath.Base(loop) + "/" + filepath.Base(loop) + "p*/holders/md*")
		if err != nil {
			t.Fatal(err)
		}
		for _, h := range holders {
			if _, err := os.Stat(h); err == nil {
				command(t, "mdadm", "--stop", "/dev/"+filepath.Base(h))
			}
		}
	}
	deactivate()

	array := freeArray(t)
	command(t, "mdadm", "--assemble", array, loop+"p2", loop+"p3")
	t.Cleanup(deactivate)
	command(t, "udevadm", "settle")

	config := fmt.Sprintf(`devices { use_devicesfile = 0 filter = [ "a|^%sp[45]$|", "a|^%s$|", "r|.*|" ] }`, loop, array)
	lvm := func(args ...string) string {
		return command(t, append([]string{"lvm", args[0], "--config", config}, args[1:]...)...)
	}
	for _, vg := range vgs {
		lvm("vgchange", "-ay", vg)
	}
	command(t, "udevadm", "settle")
	for _, lv := range []string{vgs[0] + "/root", vgs[1] + "/mirror", vgs[1] + "/data"} {
		if _, err := os.Stat("/dev/" + lv); err != nil {
			t.Errorf("%s did not activate: %v", lv, err)
		}
		if got := lvm("lvs", "--noheadings", "-o", "lv_health_status", lv); got != "" {
			t.Errorf("%s: health = %q", lv, got)
		}
	}
	if got := lvm("lvs", "--noheadings", "-o", "sync_percent", vgs[1]+"/mirror"); got != "100.00" {
		t.Errorf("raid LV sync_percent = %s", got)
	}
}
