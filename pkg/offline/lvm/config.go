package lvm

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// section is a parsed block of LVM's text format. Values are string, int64,
// []any or *section.
type section struct {
	names  []string // in file order
	values map[string]any
}

func (s *section) section(name string) *section {
	v, _ := s.values[name].(*section)
	if v == nil {
		return &section{}
	}
	return v
}

func (s *section) str(name string) string {
	v, _ := s.values[name].(string)
	return v
}

func (s *section) num(name string) int64 {
	v, _ := s.values[name].(int64)
	return v
}

func (s *section) list(name string) []any {
	v, _ := s.values[name].([]any)
	return v
}

type parser struct {
	text  string
	pos   int
	depth int
}

// token returns the next string (with its quote), punctuation mark or word,
// or "" at the end.
func (p *parser) token() (string, error) {
	for p.pos < len(p.text) {
		switch c := p.text[p.pos]; {
		case c == '#':
			for p.pos < len(p.text) && p.text[p.pos] != '\n' {
				p.pos++
			}
		case strings.IndexByte(" \t\r\n\x00", c) >= 0:
			p.pos++
		case strings.IndexByte("{}[]=,", c) >= 0:
			p.pos++
			return string(c), nil
		case c == '"':
			start := p.pos
			for p.pos++; p.pos < len(p.text); p.pos++ {
				if p.text[p.pos] == '\\' {
					p.pos++
				} else if p.text[p.pos] == '"' {
					p.pos++
					return p.text[start:p.pos], nil
				}
			}
			return "", errors.New("unterminated string")
		default:
			start := p.pos
			for p.pos < len(p.text) && strings.IndexByte(" \t\r\n\x00#{}[]=,\"", p.text[p.pos]) < 0 {
				p.pos++
			}
			return p.text[start:p.pos], nil
		}
	}
	return "", nil
}

func (p *parser) value(tok string) (any, error) {
	switch {
	case strings.HasPrefix(tok, `"`):
		return strconv.Unquote(tok)
	case tok == "[":
		var out []any
		for {
			t, err := p.token()
			switch {
			case err != nil:
				return nil, err
			case t == "]":
				return out, nil
			case t == ",":
				continue
			case t == "" || t == "[":
				return nil, errors.New("bad list")
			}
			v, err := p.value(t)
			if err != nil {
				return nil, err
			}
			out = append(out, v)
		}
	}
	return strconv.ParseInt(tok, 10, 64)
}

func (p *parser) body(end string) (*section, error) {
	if p.depth++; p.depth > 16 {
		return nil, errors.New("sections nest too deeply")
	}
	defer func() { p.depth-- }()
	s := &section{values: map[string]any{}}
	for {
		name, err := p.token()
		if err != nil {
			return nil, err
		}
		if name == end {
			return s, nil
		}
		op, err := p.token()
		if err != nil {
			return nil, err
		}
		var v any
		switch op {
		case "{":
			v, err = p.body("}")
		case "=":
			var t string
			if t, err = p.token(); err == nil {
				v, err = p.value(t)
			}
		default:
			err = fmt.Errorf("unexpected %q after %q", op, name)
		}
		if err != nil {
			return nil, err
		}
		s.names = append(s.names, name)
		s.values[name] = v
	}
}

func parseConfig(text []byte) (*section, error) {
	s, err := (&parser{text: string(text)}).body("")
	if err != nil {
		return nil, fmt.Errorf("lvm: parse metadata: %w", err)
	}
	return s, nil
}
