package fuzz_test

import (
	"fmt"
	"strconv"
	"strings"
	"testing"
)

// section is one "name { ... }" block of LVM's text format. Values are kept as
// written, apart from the quotes around strings.
type section struct {
	values   map[string]string
	children map[string]*section
	order    []string // child names as they appear
}

// parseLVMText parses the VG text metadata. It accepts only what LVM's grammar
// needs for it: comments, "key = value", "key = [ ... ]" and "name {".
func parseLVMText(t testing.TB, text string) *section {
	t.Helper()
	newSection := func() *section {
		return &section{values: map[string]string{}, children: map[string]*section{}}
	}
	root := newSection()
	stack := []*section{root}
	lines := strings.Split(text, "\n")
	for i := 0; i < len(lines); i++ {
		line := strings.TrimSpace(lines[i])
		top := stack[len(stack)-1]
		switch {
		case line == "" || strings.HasPrefix(line, "#"):
		case line == "}":
			if len(stack) == 1 {
				t.Fatalf("line %d: unmatched }", i+1)
			}
			stack = stack[:len(stack)-1]
		case strings.HasSuffix(line, "{"):
			name := strings.TrimSpace(strings.TrimSuffix(line, "{"))
			if _, ok := top.children[name]; ok {
				t.Fatalf("line %d: duplicate section %q", i+1, name)
			}
			child := newSection()
			top.children[name] = child
			top.order = append(top.order, name)
			stack = append(stack, child)
		default:
			key, value, ok := strings.Cut(line, "=")
			if !ok {
				t.Fatalf("line %d: cannot parse %q", i+1, line)
			}
			key, value = strings.TrimSpace(key), strings.TrimSpace(value)
			if value == "[" {
				var parts []string
				for i++; i < len(lines) && strings.TrimSpace(lines[i]) != "]"; i++ {
					parts = append(parts, strings.TrimSpace(lines[i]))
				}
				value = "[" + strings.Join(parts, " ") + "]"
			}
			if s, err := strconv.QuotedPrefix(value); err == nil && strings.HasPrefix(value, `"`) {
				value, err = strconv.Unquote(s)
				if err != nil {
					t.Fatalf("line %d: %v", i+1, err)
				}
			} else if before, _, found := strings.Cut(value, "#"); found {
				value = strings.TrimSpace(before)
			}
			if _, ok := top.values[key]; ok {
				t.Fatalf("line %d: duplicate key %q", i+1, key)
			}
			top.values[key] = value
		}
	}
	if len(stack) != 1 {
		t.Fatalf("%d sections are not closed", len(stack)-1)
	}
	return root
}

func (s *section) child(t testing.TB, path ...string) *section {
	t.Helper()
	for _, name := range path {
		next := s.children[name]
		if next == nil {
			t.Fatalf("metadata has no section %q", name)
		}
		s = next
	}
	return s
}

func (s *section) int(t testing.TB, key string) int64 {
	t.Helper()
	n, err := strconv.ParseInt(s.values[key], 10, 64)
	if err != nil {
		t.Fatalf("metadata %s = %q: %v", key, s.values[key], err)
	}
	return n
}

// stripe returns the PV name and first extent of a linear segment.
func (s *section) stripe(t testing.TB) (string, int64) {
	t.Helper()
	var pv string
	var first int64
	v := strings.NewReplacer("[", "", "]", "", ",", " ").Replace(s.values["stripes"])
	if _, err := fmt.Sscanf(v, "%q %d", &pv, &first); err != nil {
		t.Fatalf("stripes = %q: %v", s.values["stripes"], err)
	}
	return pv, first
}
