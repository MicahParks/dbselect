package clickhouse

import (
	"errors"
	"fmt"
	"strings"
)

// errLiteral is text that is not written as ClickHouse writes a value of its type.
var errLiteral = errors.New("not a value of its type")

// literal reads an Array, a Map, or a Tuple as ClickHouse writes one, and writes it again with what its checkers made
// of the values within.
type literal struct {
	s  string
	at int
	// kept is how far s is written to out.
	kept int
	out  strings.Builder
	// each, where it is set, is given every value within in place of its check.
	each func(c *checker, raw string) error
	cut  bool
	lost string
}

func (r *literal) space() {
	for r.at < len(r.s) && (r.s[r.at] == ' ' || r.s[r.at] == '\n' || r.s[r.at] == '\t' || r.s[r.at] == '\r') {
		r.at++
	}
}

// next takes c, past white space, where it is next.
func (r *literal) next(c byte) bool {
	r.space()
	if r.at < len(r.s) && r.s[r.at] == c {
		r.at++
		return true
	}
	return false
}

func (r *literal) value(c *checker) error {
	r.space()
	switch {
	case len(c.parts) == 0:
		return r.leaf(c)
	case family(c.typeName) == "Array":
		return r.list('[', ']', func(int) error { return r.value(c.parts[0]) })
	case family(c.typeName) == "Map":
		return r.list('{', '}', func(int) error {
			if err := r.value(c.parts[0]); err != nil {
				return err
			}
			if !r.next(':') {
				return errLiteral
			}
			return r.value(c.parts[1])
		})
	}
	return r.list('(', ')', func(n int) error {
		if n >= len(c.parts) {
			return errLiteral
		}
		return r.value(c.parts[n])
	})
}

func (r *literal) list(open, end byte, item func(n int) error) error {
	if !r.next(open) {
		return errLiteral
	}
	for n := 0; !r.next(end); n++ {
		if err := item(n); err != nil {
			return err
		}
		if !r.next(',') {
			if r.next(end) {
				return nil
			}
			return errLiteral
		}
	}
	return nil
}

// leaf reads one value that is no Array, Map, or Tuple of checked ones, and checks it.
func (r *literal) leaf(c *checker) error {
	start := r.at
	quoted := r.at < len(r.s) && r.s[r.at] == '\''
	if err := r.skip(); err != nil {
		return err
	}
	raw := strings.TrimRight(r.s[start:r.at], " \t\r\n")
	if raw == "" {
		return errLiteral
	}
	if r.each != nil {
		return r.each(c, raw)
	}
	if !quoted && strings.EqualFold(raw, "NULL") {
		if !c.null {
			return fmt.Errorf("%s takes no NULL, and ClickHouse would store its default", article(c.typeName))
		}
		return nil
	}
	if c.check == nil && c.picks == nil {
		return nil
	}
	text := raw
	if quoted {
		var err error
		if text, err = unquote(raw); err != nil {
			return errLiteral
		}
	}
	check := func() (sent, error) { return c.check(text, true) }
	if c.picks != nil {
		check = func() (sent, error) { return c.pick(raw, text) }
	}
	v, err := check()
	if err != nil {
		return err
	}
	r.cut = r.cut || v.cut
	if r.lost == "" {
		r.lost = v.lost
	}
	if quoted && v.text != text {
		r.out.WriteString(r.s[r.kept:start])
		r.out.WriteString(quoteValue(v.text))
		r.kept = start + len(raw)
	}
	return nil
}

// skip passes over one value: text in quotes, or anything up to the comma, colon, or bracket that ends it.
func (r *literal) skip() error {
	depth := 0
	for r.at < len(r.s) {
		switch c := r.s[r.at]; c {
		case '\'':
			end := closing(r.s, r.at)
			if end < 0 {
				return errLiteral
			}
			r.at = end
			continue
		case '[', '(', '{':
			depth++
		case ']', ')', '}':
			if depth == 0 {
				return nil
			}
			depth--
		case ',', ':':
			if depth == 0 {
				return nil
			}
		}
		r.at++
	}
	return nil
}

// closing is where the text whose quote opens at start has ended, a doubled quote being one within it, or -1.
func closing(s string, start int) int {
	for i := start + 1; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '\'':
			if i+1 < len(s) && s[i+1] == '\'' {
				i++
				continue
			}
			return i + 1
		}
	}
	return -1
}
