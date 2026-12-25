//go:build unix

package write

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestClaim(t *testing.T) {
	dir := t.TempDir()
	image, other, link := filepath.Join(dir, "disk.img"), filepath.Join(dir, "other.img"), filepath.Join(dir, "link.img")
	for _, p := range []string{image, other} {
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(image, link); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name    string
		backing string // of loop3; empty means that no file is attached
		want    string // in the error; empty means success
	}{
		{name: "nothing attached"},
		{name: "another file attached", backing: other},
		{name: "deleted file attached", backing: filepath.Join(dir, "gone.img") + " (deleted)"},
		{name: "attached", backing: image, want: "/dev/loop3"},
		{name: "attached by another name", backing: link, want: "/dev/loop3"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sys := t.TempDir()
			// An unused loop device has no "loop" directory.
			if err := os.MkdirAll(filepath.Join(sys, "loop0"), 0o755); err != nil {
				t.Fatal(err)
			}
			if tt.backing != "" {
				if err := os.MkdirAll(filepath.Join(sys, "loop3", "loop"), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(sys, "loop3", "loop", "backing_file"), []byte(tt.backing+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			f, err := os.OpenFile(image, os.O_RDWR, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = f.Close() }() // nothing was written
			err = claim(f, sys)
			if tt.want == "" && err != nil {
				t.Errorf("claim: %v", err)
			}
			if tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)) {
				t.Errorf("claim: got %v, want an error naming %s", err, tt.want)
			}
		})
	}
}

func TestClaimIsExclusive(t *testing.T) {
	image := filepath.Join(t.TempDir(), "disk.img")
	if err := os.WriteFile(image, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	open := func() *os.File {
		t.Helper()
		f, err := os.OpenFile(image, os.O_RDWR, 0)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	sys := t.TempDir()
	first, second := open(), open()
	defer func() { _ = second.Close() }() // nothing was written
	if err := claim(first, sys); err != nil {
		t.Fatal(err)
	}
	if err := claim(second, sys); err == nil {
		t.Error("claimed an image that another writer holds")
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	if err := claim(second, sys); err != nil {
		t.Errorf("claim after the other writer closed: %v", err)
	}
}
