package image

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/alexbathome/sparsely/pkg/sparsely/spec"
)

func TestRoundTrip(t *testing.T) {
	f, err := os.Create(filepath.Join(t.TempDir(), "img"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	const size = 4 << 20
	if err := f.Truncate(size); err != nil {
		t.Fatal(err)
	}
	in := Meta{CreatedAt: time.Now().UTC().Truncate(time.Second), Size: size, Spec: spec.Spec{Size: "4M", Table: "gpt"}}
	if err := Write(f, in); err != nil {
		t.Fatal(err)
	}
	fi, _ := f.Stat()
	out, err := Read(f, fi.Size())
	if err != nil {
		t.Fatal(err)
	}
	if out.Spec.Size != "4M" || out.Size != size || !out.CreatedAt.Equal(in.CreatedAt) {
		t.Fatalf("got %+v", out)
	}
	// Rewriting replaces the old trailer rather than stacking.
	if err := Write(f, in); err != nil {
		t.Fatal(err)
	}
	if fi2, _ := f.Stat(); fi2.Size() != fi.Size() {
		t.Fatalf("size changed %d -> %d", fi.Size(), fi2.Size())
	}
}

func TestNoMetadata(t *testing.T) {
	b := bytes.Repeat([]byte{0}, 4096)
	if _, err := Read(bytes.NewReader(b), int64(len(b))); err != ErrNoMetadata {
		t.Fatalf("err = %v", err)
	}
}
