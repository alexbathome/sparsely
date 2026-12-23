package write

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/alexbathome/sparsely/pkg/offline/build"
	"github.com/alexbathome/sparsely/pkg/sparsely/spec"
)

func TestCommand(t *testing.T) {
	sp, err := spec.Parse(strings.NewReader("size: 10M\npartitions:\n  - {type: linux}\n"))
	if err != nil {
		t.Fatal(err)
	}
	image := filepath.Join(t.TempDir(), "disk.img")
	f, err := os.Create(image)
	if err != nil {
		t.Fatal(err)
	}
	if err := build.Image(f, sp, build.Options{}); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	run := func(stdin []byte, args ...string) error {
		cmd := Command()
		cmd.SetArgs(append([]string{image}, args...))
		cmd.SetIn(bytes.NewReader(stdin))
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		return cmd.Execute()
	}

	if err := run([]byte("from stdin"), "p1", "-"); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(image)
	if err != nil {
		t.Fatal(err)
	}
	// The first partition starts at 1 MiB.
	if !bytes.HasPrefix(got[1<<20:], []byte("from stdin")) {
		t.Error("partition does not hold what was written")
	}

	big := filepath.Join(t.TempDir(), "big")
	if err := os.WriteFile(big, bytes.Repeat([]byte{1}, 10<<20), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, args := range map[string][]string{
		"too large":      {"p1", big},
		"unknown volume": {"p2", big},
		"missing source": {"p1", big + ".none"},
	} {
		if err := run(nil, args...); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	after, err := os.ReadFile(image)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, after) {
		t.Error("a refused write changed the image")
	}
}
