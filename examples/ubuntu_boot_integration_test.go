//go:build integration && osimage

// These tests build the Ubuntu examples and boot them under QEMU. They download
// about 350 MB, take several minutes without KVM and need no root, so they have
// their own tag on top of integration:
//
//	go test -tags=integration,osimage -timeout=30m -run=Boot -v ./examples/

package examples_test

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sync"
	"syscall"
	"testing"
	"time"
)

// console is the serial console of a running machine.
type console struct {
	mu   sync.Mutex
	out  []byte
	read int // bytes of out already matched
	in   io.Writer
}

// Write collects the machine's output.
func (c *console) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.out = append(c.out, p...)
	return len(p), nil
}

// expect waits for pattern in the output that no earlier expect has matched.
func (c *console) expect(t *testing.T, pattern string, timeout time.Duration) []string {
	t.Helper()
	re := regexp.MustCompile(pattern)
	for deadline := time.Now().Add(timeout); ; time.Sleep(200 * time.Millisecond) {
		c.mu.Lock()
		rest := c.out[c.read:]
		if m := re.FindSubmatchIndex(rest); m != nil {
			var groups []string
			for i := 0; i < len(m); i += 2 {
				groups = append(groups, string(rest[m[i]:m[i+1]]))
			}
			c.read += m[1]
			c.mu.Unlock()
			return groups
		}
		tail := string(c.out[max(0, len(c.out)-4000):])
		c.mu.Unlock()
		if time.Now().After(deadline) {
			t.Fatalf("no %q on the console after %v; it ends:\n%s", pattern, timeout, tail)
		}
	}
}

func (c *console) send(t *testing.T, line string) {
	t.Helper()
	if _, err := io.WriteString(c.in, line+"\n"); err != nil {
		t.Fatalf("send to console: %v", err)
	}
}

// boot starts image and stops it when the test ends.
func boot(t *testing.T, image string) *console {
	t.Helper()
	c := &console{}
	cmd := exec.Command("./boot.sh", image, "-snapshot")
	cmd.Stdout, cmd.Stderr = c, c
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	c.in = in
	// A process group, so that QEMU dies with the script that started it.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil {
			t.Errorf("stop qemu: %v", err)
		}
		// The error only says that the process was killed.
		_ = cmd.Wait()
	})
	return c
}

func TestUbuntuExamplesBoot(t *testing.T) {
	tests := []struct {
		dir  string
		want []string // console output of the first boot, in order
	}{
		{
			dir:  "10-ubuntu-efi",
			want: []string{`sparsely-example: root is /dev/vda2`},
		},
		{
			dir: "11-ubuntu-lvm-on-raid",
			want: []string{
				`sparsely-example: root is /dev/mapper/vg0-root`,
				`sparsely-example: md\d+ : active raid1`,
				`sparsely-example: srv is /dev/mapper/vg0-data`,
			},
		},
	}
	// The images do not fit a tmpfs /tmp, so work under the user cache.
	cache, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range tests {
		t.Run(tt.dir, func(t *testing.T) {
			dir, err := os.MkdirTemp(cache, "sparsely-boot-test-*")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := os.RemoveAll(dir); err != nil {
					t.Error(err)
				}
			})
			image := filepath.Join(dir, "disk.img")
			build := exec.Command("./"+tt.dir+"/build.sh", image)
			build.Env = append(os.Environ(), "PASSWORD=ubuntu")
			if out, err := build.CombinedOutput(); err != nil {
				t.Fatalf("build.sh: %v\n%s", err, out)
			}

			c := boot(t, image)
			for _, want := range tt.want {
				c.expect(t, want, 10*time.Minute)
			}
			c.expect(t, `sparsely-example: done`, time.Minute)
			c.send(t, "")
			c.expect(t, `sparsely login: `, time.Minute)
			c.send(t, "ubuntu")
			c.expect(t, `Password: `, time.Minute)
			c.send(t, "ubuntu")
			c.expect(t, `\$ `, 2*time.Minute)
			c.send(t, `echo "system is $(systemctl is-system-running --wait)"`)
			if got := c.expect(t, `system is (\w+)`, 5*time.Minute)[1]; got != "running" {
				c.send(t, `systemctl --failed --no-pager; echo listed-$((1+1))`)
				c.expect(t, `listed-2`, time.Minute)
				t.Errorf("system state: got %q, want %q; failed units:\n%s", got, "running", c.out)
			}
		})
	}
}
