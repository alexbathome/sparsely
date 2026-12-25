package build

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestCommand(t *testing.T) {
	const good = "size: 10M\npartitions:\n  - {type: linux}\n"
	// Valid, but the volume group turns out not to fit once building starts.
	const tooSmall = "size: 10M\npartitions:\n  - {size: 1M, type: lvm}\nlvm:\n  - {name: vg, pvs: [1], lvs: [{name: a}]}\n"
	out := filepath.Join(t.TempDir(), "disk.img")
	run := func(spec string, args ...string) error {
		cmd := Command()
		cmd.SetArgs(append([]string{"-f", "-", "-o", out}, args...))
		cmd.SetIn(strings.NewReader(spec))
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		return cmd.Execute()
	}

	if err := run(good); err != nil {
		t.Fatal(err)
	}
	first, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if err := run(good); err == nil {
		t.Error("overwrote an existing image without --force")
	}
	if err := run(tooSmall, "--force"); err == nil {
		t.Error("built a volume group that does not fit")
	}
	if now, err := os.ReadFile(out); err != nil || string(now) != string(first) {
		t.Errorf("a failed build changed the image (%v)", err)
	}
	if err := run(good, "--force"); err != nil {
		t.Error(err)
	}
	if left, err := filepath.Glob(filepath.Join(filepath.Dir(out), ".sparsely-*")); err != nil || len(left) != 0 {
		t.Errorf("temporary files left: %v %v", left, err)
	}
}

// TestForceReplacesOnlyFiles checks what --force does to an output that is not
// a plain file. Renaming over a device node would replace the node.
func TestForceReplacesOnlyFiles(t *testing.T) {
	dir := t.TempDir()
	path := func(name string) string { return filepath.Join(dir, name) }
	if err := syscall.Mkfifo(path("fifo"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path("dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path("file"), []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	for link, target := range map[string]string{"to-file": "file", "to-fifo": "fifo", "dangling": "nowhere"} {
		if err := os.Symlink(target, path(link)); err != nil {
			t.Fatal(err)
		}
	}
	tests := []struct {
		output  string
		wantErr bool
	}{
		{"fifo", true},
		{"dir", true},
		{"to-fifo", true},
		{"dangling", true},
		{"to-file", false},
	}
	for _, tt := range tests {
		t.Run(tt.output, func(t *testing.T) {
			before, err := os.Lstat(path(tt.output))
			if err != nil {
				t.Fatal(err)
			}
			cmd := Command()
			cmd.SetArgs([]string{"-f", "-", "--force", "-o", path(tt.output)})
			cmd.SetIn(strings.NewReader("size: 10M\n"))
			cmd.SetOut(io.Discard)
			cmd.SetErr(io.Discard)
			if err := cmd.Execute(); (err != nil) != tt.wantErr {
				t.Errorf("build: got error %v, want error = %v", err, tt.wantErr)
			}
			after, err := os.Lstat(path(tt.output))
			if err != nil {
				t.Fatal(err)
			}
			if !os.SameFile(before, after) {
				t.Errorf("%s itself was replaced", tt.output)
			}
		})
	}
	fi, err := os.Stat(path("file"))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := fi.Size(), int64(10<<20); got != want {
		t.Errorf("file the link names: got %d bytes, want %d", got, want)
	}
}

func TestSeedAndSourceDate(t *testing.T) {
	const sp = "size: 16M\npartitions: [{type: lvm}]\nlvm: [{name: vg, pvs: [1], lvs: [{name: a}]}]\n"
	build := func(args ...string) ([]byte, error) {
		t.Helper()
		out := filepath.Join(t.TempDir(), "disk.img")
		cmd := Command()
		cmd.SetArgs(append([]string{"-f", "-", "-o", out}, args...))
		cmd.SetIn(strings.NewReader(sp))
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		if err := cmd.Execute(); err != nil {
			return nil, err
		}
		return os.ReadFile(out)
	}
	t.Setenv("SOURCE_DATE_EPOCH", "1700000000")
	first, err := build("--seed", "0")
	if err != nil {
		t.Fatal(err)
	}
	if again, err := build("--seed", "0"); err != nil || string(again) != string(first) {
		t.Errorf("the same seed and date gave another image (error %v)", err)
	}
	if random, err := build(); err != nil || string(random) == string(first) {
		t.Errorf("no seed gave the image of seed 0 (error %v)", err)
	}
	if !strings.Contains(string(first), "creation_time = 1700000000\t# Tue Nov 14 22:13:20 2023") {
		t.Error("the metadata lacks the date of SOURCE_DATE_EPOCH, in UTC")
	}
	t.Setenv("SOURCE_DATE_EPOCH", "yesterday")
	if _, err := build(); err == nil {
		t.Error("accepted a bad SOURCE_DATE_EPOCH")
	}
}
