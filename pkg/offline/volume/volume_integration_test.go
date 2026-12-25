//go:build integration

// This test writes real filesystems into an image and mounts them through the
// kernel, mdadm and LVM. It needs root:
//
//	go test -tags=integration -exec sudo ./pkg/offline/volume/
package volume_test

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

	"github.com/alexbathome/sparsely/pkg/sparsely/commands/write"
)

const real = `
size: 600M
partitions:
  - {size: 40M, type: efi}
  - {size: 16M, type: swap}
  - {size: 32M, type: linux}
  - {size: 32M, type: raid}
  - {size: 32M, type: raid}
  - {size: 32M, type: raid}
  - {size: 32M, type: raid}
  - {size: 32M, type: raid}
  - {size: 64M, type: lvm}
  - {size: 64M, type: lvm}
  - {size: 64M, type: lvm}
md:
  - {name: PREFIXmd, level: 1, devices: [4, 5]}
  - {name: PREFIXpv, level: 5, devices: [6, 7, 8]}
lvm:
  - name: PREFIXa
    md_pvs: [PREFIXpv]
    lvs: [{name: root, size: 20M}]
  - name: PREFIXb
    pvs: [9, 10, 11]
    lvs:
      - {name: data, size: 24M}
      - {name: mirror, size: 16M, raid: {level: raid1}}
      - {name: parity, size: 16M, raid: {level: raid5, stripes: 2}}
`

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

// system is the image brought up on this machine.
type system struct {
	image, prefix string
	loop          string
	arrays        map[string]string // md name to device
	config        string
}

func (s *system) lvm(t *testing.T, args ...string) string {
	t.Helper()
	return command(t, append([]string{"lvm", args[0], "--config", s.config}, args[1:]...)...)
}

// stop takes down whatever is up, including what udev started by itself.
func (s *system) stop(t *testing.T) {
	t.Helper()
	if s.loop == "" {
		return
	}
	command(t, "udevadm", "settle")
	for _, vg := range []string{s.prefix + "a", s.prefix + "b"} {
		// The VG may not be active, or known to LVM yet.
		_ = exec.Command("vgchange", "--devicesfile", "", "-an", vg).Run()
	}
	name := filepath.Base(s.loop)
	holders, err := filepath.Glob("/sys/block/" + name + "/" + name + "p*/holders/md*")
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range holders {
		// An array is listed once per member.
		if _, err := os.Stat(h); err == nil {
			command(t, "mdadm", "--stop", "/dev/"+filepath.Base(h))
		}
	}
}

func (s *system) down(t *testing.T) {
	t.Helper()
	if s.loop == "" {
		return
	}
	s.stop(t)
	command(t, "losetup", "--detach", s.loop)
	s.loop = ""
}

func (s *system) up(t *testing.T) {
	t.Helper()
	s.loop = command(t, "losetup", "--find", "--show", "--partscan", s.image)
	s.stop(t)
	part := func(n int) string { return s.loop + "p" + strconv.Itoa(n) }
	s.arrays = map[string]string{}
	accept := fmt.Sprintf(`"a|^%sp(9|10|11)$|", `, s.loop)
	for name, members := range map[string][]string{
		s.prefix + "md": {part(4), part(5)},
		s.prefix + "pv": {part(6), part(7), part(8)},
	} {
		dev := freeArray(t)
		command(t, append([]string{"mdadm", "--assemble", dev}, members...)...)
		s.arrays[name] = dev
		accept += fmt.Sprintf(`"a|^%s$|", `, dev)
	}
	s.config = fmt.Sprintf(`devices { use_devicesfile = 0 filter = [ %s"r|.*|" ] }`, accept)
	for _, vg := range []string{s.prefix + "a", s.prefix + "b"} {
		s.lvm(t, "vgchange", "-ay", vg)
	}
	command(t, "udevadm", "settle")
}

// device is where the kernel shows the volume called name.
func (s *system) device(name string) string {
	switch {
	case strings.HasPrefix(name, "md/"):
		return s.arrays[strings.TrimPrefix(name, "md/")]
	case strings.HasPrefix(name, "p") && !strings.Contains(name, "/"):
		return s.loop + name
	}
	return "/dev/" + name
}

// ext4 writes, through the CLI, a filesystem holding one file with content.
func (s *system) ext4(t *testing.T, volume, content string) {
	t.Helper()
	_, vols := open(t, s.image)
	var size int64
	for _, v := range vols {
		if v.Name == volume {
			size = v.Size
		}
	}
	dir := t.TempDir()
	root := filepath.Join(dir, "root")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "marker"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(dir, "fs.img")
	if err := os.WriteFile(source, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(source, size); err != nil {
		t.Fatal(err)
	}
	command(t, "mkfs.ext4", "-q", "-F", "-d", root, source)
	s.write(t, volume, source)
}

func (s *system) write(t *testing.T, volume, source string) {
	t.Helper()
	cmd := write.Command()
	cmd.SetArgs([]string{s.image, volume, source})
	cmd.SetErr(io.Discard)
	if err := cmd.Execute(); err != nil {
		t.Fatalf("write %s: %v", volume, err)
	}
}

// check expects a clean filesystem on volume, holding content.
func (s *system) check(t *testing.T, volume, content string) {
	t.Helper()
	dev := s.device(volume)
	command(t, "fsck.ext4", "-fn", dev)
	dir := t.TempDir()
	command(t, "mount", "-o", "ro", dev, dir)
	got, err := os.ReadFile(filepath.Join(dir, "marker"))
	command(t, "umount", dir)
	if err != nil || string(got) != content {
		t.Errorf("%s: marker = %q, %v; want %q", volume, got, err, content)
	}
}

func TestWrittenFilesystemsMount(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Fatal("integration tests need root: go test -tags=integration -exec sudo")
	}
	s := &system{prefix: fmt.Sprintf("sparsely_w%d_", os.Getpid())}
	y := strings.ReplaceAll(real, "PREFIX", s.prefix)
	s.image = buildImage(t, y)
	t.Cleanup(func() { s.down(t) })

	dir := t.TempDir()
	vfat, swap := filepath.Join(dir, "vfat"), filepath.Join(dir, "swap")
	for path, size := range map[string]int64{vfat: 40 << 20, swap: 16 << 20} {
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Truncate(path, size); err != nil {
			t.Fatal(err)
		}
	}
	command(t, "mkfs.vfat", "-n", "EFI", vfat)
	command(t, "mkswap", "-L", "swap", swap)
	s.write(t, "p1", vfat)
	s.write(t, "p2", swap)

	a, b := s.prefix+"a", s.prefix+"b"
	volumes := []string{"p3", "md/" + s.prefix + "md", a + "/root", b + "/data", b + "/mirror", b + "/parity"}
	for _, v := range volumes {
		s.ext4(t, v, "first "+v)
	}

	s.up(t)
	refused := write.Command()
	refused.SetArgs([]string{s.image, "p1", vfat})
	refused.SetOut(io.Discard)
	refused.SetErr(io.Discard)
	if err := refused.Execute(); err == nil || !strings.Contains(err.Error(), s.loop) {
		t.Errorf("write to the attached image: got %v, want an error naming %s", err, s.loop)
	}
	for _, v := range volumes {
		s.check(t, v, "first "+v)
	}
	for part, want := range map[string]string{"p1": "vfat", "p2": "swap"} {
		if got := command(t, "blkid", "-p", "-o", "value", "-s", "TYPE", s.device(part)); got != want {
			t.Errorf("%s: type = %q, want %q", part, got, want)
		}
	}
	// Have real LVM rewrite the metadata, adding volumes of its own.
	s.lvm(t, "lvcreate", "-y", "-Zn", "-Wn", "-n", "added", "-L", "12M", b)
	s.lvm(t, "lvcreate", "-y", "-Zn", "-Wn", "-n", "addedraid", "--type", "raid1", "-m1", "--nosync", "-L", "8M", b)
	s.down(t)

	// Write again, over data the kernel has seen and into LVM's volumes.
	volumes = append(volumes, b+"/added", b+"/addedraid")
	for _, v := range volumes {
		s.ext4(t, v, "second "+v)
	}
	s.up(t)
	for _, v := range volumes {
		s.check(t, v, "second "+v)
	}
}
