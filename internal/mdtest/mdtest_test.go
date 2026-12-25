//go:build unix

package mdtest

import (
	"path/filepath"
	"testing"
)

func TestReserve(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lock")
	release, err := reserve(path)
	if err != nil {
		t.Fatal(err)
	}
	if release == nil {
		t.Fatal("a new lock is taken")
	}
	if again, err := reserve(path); err != nil || again != nil {
		t.Errorf("reserve while held: got a lock = %v, error %v; want neither", again != nil, err)
	}
	release()
	again, err := reserve(path)
	if err != nil {
		t.Fatal(err)
	}
	if again == nil {
		t.Fatal("still taken after release")
	}
	again()
}

func TestFreeArrayDoesNotRepeat(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	if a, b := FreeArray(t), FreeArray(t); a == b {
		t.Errorf("got %s twice", a)
	}
}
