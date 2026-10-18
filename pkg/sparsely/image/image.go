// Package image reads and writes the metadata trailer of a sparsely image.
//
// Layout of the file:
//
//	[ disk (Meta.Size bytes) ][ JSON Meta ][ magic (8) | JSON length (8, LE) ]
//
// The loop device only covers the disk region, so the trailer never collides
// with partition tables or filesystems.
package image

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/alexbathome/sparsely/pkg/sparsely/spec"
)

const (
	Version    = 1
	footerSize = 16
	maxMeta    = 1 << 20
)

var magic = [8]byte{'S', 'P', 'A', 'R', 'S', 'E', 'L', 'Y'}

// ErrNoMetadata means the file has no sparsely trailer.
var ErrNoMetadata = errors.New("not a sparsely image: no metadata trailer")

// Meta is what we record about how an image was built.
type Meta struct {
	Version   int       `json:"version"`
	CreatedAt time.Time `json:"created_at"`
	Size      int64     `json:"size"`
	Spec      spec.Spec `json:"spec"`
}

// Write appends the trailer for m after the first m.Size bytes of f,
// discarding anything that followed.
func Write(f *os.File, m Meta) error {
	m.Version = Version
	blob, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if len(blob) > maxMeta {
		return fmt.Errorf("metadata too large (%d bytes)", len(blob))
	}
	var footer [footerSize]byte
	copy(footer[:8], magic[:])
	binary.LittleEndian.PutUint64(footer[8:], uint64(len(blob)))

	if err := f.Truncate(m.Size); err != nil {
		return err
	}
	if _, err := f.WriteAt(append(blob, footer[:]...), m.Size); err != nil {
		return err
	}
	return f.Sync()
}

// Read loads the trailer from an image of the given total size.
func Read(r io.ReaderAt, size int64) (Meta, error) {
	if size < footerSize {
		return Meta{}, ErrNoMetadata
	}
	var footer [footerSize]byte
	if _, err := r.ReadAt(footer[:], size-footerSize); err != nil {
		return Meta{}, err
	}
	if [8]byte(footer[:8]) != magic {
		return Meta{}, ErrNoMetadata
	}
	n := binary.LittleEndian.Uint64(footer[8:])
	if n > maxMeta || int64(n) > size-footerSize {
		return Meta{}, fmt.Errorf("corrupt metadata trailer: bad length %d", n)
	}
	blob := make([]byte, n)
	if _, err := r.ReadAt(blob, size-footerSize-int64(n)); err != nil {
		return Meta{}, err
	}
	var m Meta
	if err := json.Unmarshal(blob, &m); err != nil {
		return Meta{}, fmt.Errorf("corrupt metadata trailer: %w", err)
	}
	if m.Version != Version {
		return Meta{}, fmt.Errorf("unsupported metadata version %d", m.Version)
	}
	if m.Size != size-footerSize-int64(n) {
		return Meta{}, fmt.Errorf("corrupt metadata trailer: size mismatch")
	}
	return m, nil
}
