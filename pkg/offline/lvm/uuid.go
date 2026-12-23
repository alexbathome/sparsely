package lvm

import (
	crand "crypto/rand"
	"fmt"
	"math/rand/v2"
	"strings"
)

const uuidAlphabet = "0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ"

// uuidLen is the length of an LVM2 identifier without hyphens.
const uuidLen = 32

// idSource hands out unique identifiers. With a seed the sequence is
// reproducible; without one it comes from crypto/rand.
type idSource struct {
	read func([]byte)
	used map[string]bool
}

func newIDSource(seed *uint64) *idSource {
	s := &idSource{used: map[string]bool{}}
	if seed != nil {
		var key [32]byte
		for i := range 8 {
			key[i] = byte(*seed >> (8 * i))
		}
		c := rand.NewChaCha8(key)
		s.read = func(p []byte) { _, _ = c.Read(p) }
	} else {
		s.read = func(p []byte) {
			if _, err := crand.Read(p); err != nil {
				panic(err) // crypto/rand does not fail on supported platforms
			}
		}
	}
	return s
}

// reserve marks a caller-supplied identifier as taken.
func (s *idSource) reserve(id string) error {
	if err := checkID(id); err != nil {
		return err
	}
	if s.used[id] {
		return fmt.Errorf("duplicate identifier %q", id)
	}
	s.used[id] = true
	return nil
}

// next returns a fresh 32-character identifier.
func (s *idSource) next() string {
	for {
		var out [uuidLen]byte
		for i := 0; i < uuidLen; {
			var buf [64]byte
			s.read(buf[:])
			for _, c := range buf {
				// 248 is the largest multiple of 62 that fits a byte: rejecting
				// the rest keeps every character equally likely.
				if c < 248 && i < uuidLen {
					out[i] = uuidAlphabet[int(c)%len(uuidAlphabet)]
					i++
				}
			}
		}
		if id := string(out[:]); !s.used[id] {
			s.used[id] = true
			return id
		}
	}
}

func checkID(id string) error {
	if len(id) != uuidLen {
		return fmt.Errorf("identifier %q must be %d characters", id, uuidLen)
	}
	for _, c := range id {
		if !strings.ContainsRune(uuidAlphabet, c) {
			return fmt.Errorf("identifier %q has invalid character %q", id, c)
		}
	}
	return nil
}

// FormatUUID renders an identifier the way the text metadata does:
// 6-4-4-4-4-4-6 groups separated by hyphens.
func FormatUUID(id string) string {
	if len(id) != uuidLen {
		return id
	}
	return strings.Join([]string{id[0:6], id[6:10], id[10:14], id[14:18], id[18:22], id[22:26], id[26:32]}, "-")
}
