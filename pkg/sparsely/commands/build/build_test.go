package build

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCommand(t *testing.T) {
	const good = "size: 10M\npartitions:\n  - {type: linux}\n"
	const withFS = "size: 10M\npartitions:\n  - {type: linux, fs: ext4}\n"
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
	if err := run(withFS, "--force"); err == nil {
		t.Error("built filesystems")
	}
	if now, err := os.ReadFile(out); err != nil || string(now) != string(first) {
		t.Errorf("a failed build changed the image (%v)", err)
	}
	if err := run(withFS, "--force", "--skip-filesystems"); err != nil {
		t.Error(err)
	}
	if left, err := filepath.Glob(filepath.Join(filepath.Dir(out), ".sparsely-*")); err != nil || len(left) != 0 {
		t.Errorf("temporary files left: %v %v", left, err)
	}
}
