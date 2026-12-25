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
