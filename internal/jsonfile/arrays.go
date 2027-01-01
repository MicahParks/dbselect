package jsonfile

import (
	"bufio"
	"io"
	"strings"
)

// Inside is an array inside a file's one object.
type Inside struct {
	// Path is the names that lead to it, joined by dots.
	Path string
	// Start is the byte after its bracket.
	Start int64
	// Elements are how many it holds, and Objects how many of them are objects.
	Elements, Objects int64
	// Ended says that its closing bracket was found.
	Ended bool
}

const (
	// listed is how many arrays are told apart, and longestName how much of a name a path holds.
	listed      = 200
	longestName = 200
)

// Arrays finds the arrays that names alone lead to in the object a file begins with: none inside another array. It
// reads up to limit bytes, and an array it did not reach the end of has the elements found so far. It checks nothing:
// whoever reads an array's elements does. ended says that the object's closing brace was found.
func Arrays(from io.Reader, limit int64) (out []Inside, ended bool, err error) {
	r := bufio.NewReaderSize(io.LimitReader(from, limit), 256<<10)
	type level struct {
		array  bool
		name   string
		inside int
		// value says that the next text is a value, and empty that nothing is in it yet.
		value, empty bool
	}
	var stack []level
	at := int64(0)
	next := func() (byte, bool, error) {
		c, err := r.ReadByte()
		if err == io.EOF {
			return 0, false, nil
		}
		at++
		return c, err == nil, err
	}
	path := func() string {
		var names []string
		for _, l := range stack {
			if !l.array {
				names = append(names, l.name)
			}
		}
		return strings.Join(names, ".")
	}
	// begins counts what begins an element of an array.
	begins := func(object bool) {
		if len(stack) == 0 {
			return
		}
		l := &stack[len(stack)-1]
		if !l.array || !l.empty {
			return
		}
		l.empty = false
		if l.inside >= 0 {
			out[l.inside].Elements++
			if object {
				out[l.inside].Objects++
			}
		}
	}
	for {
		c, ok, err := next()
		if !ok {
			return out, false, err
		}
		switch c {
		case ' ', '\n', '\r', '\t':
		case '"':
			keep := len(stack) > 0 && !stack[len(stack)-1].array && !stack[len(stack)-1].value
			begins(false)
			name := []byte{'"'}
			for {
				c, ok, err := next()
				if !ok {
					return out, false, err
				}
				if keep && len(name) < longestName {
					name = append(name, c)
				}
				if c == '"' {
					break
				}
				if c == '\\' {
					c, ok, err := next()
					if !ok {
						return out, false, err
					}
					if keep && len(name) < longestName {
						name = append(name, c)
					}
				}
			}
			if keep {
				if name[len(name)-1] != '"' {
					name = append(name, '"')
				}
				if end, err := skipString(name, 0); err == nil && end == len(name) {
					text, _ := AppendText(nil, name)
					stack[len(stack)-1].name = string(text)
				} else {
					stack[len(stack)-1].name = strings.ToValidUTF8(string(name[1:len(name)-1]), "\uFFFD")
				}
			}
		case ':':
			if len(stack) > 0 {
				stack[len(stack)-1].value = true
			}
		case ',':
			if len(stack) > 0 {
				stack[len(stack)-1].value, stack[len(stack)-1].empty = false, true
			}
		case '{', '[':
			begins(c == '{')
			l := level{array: c == '[', inside: -1, empty: true}
			reached := len(stack) > 0
			for _, above := range stack {
				reached = reached && !above.array
			}
			if l.array && reached && len(out) < listed {
				l.inside = len(out)
				out = append(out, Inside{Path: path(), Start: at})
			}
			if len(stack) > deepest {
				return out, false, errDeep
			}
			stack = append(stack, l)
		case '}', ']':
			if len(stack) > 0 {
				if i := stack[len(stack)-1].inside; i >= 0 {
					out[i].Ended = true
				}
				stack = stack[:len(stack)-1]
			}
			if len(stack) == 0 {
				return out, true, nil
			}
		default:
			begins(false)
		}
	}
}
