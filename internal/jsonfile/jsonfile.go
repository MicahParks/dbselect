// Package jsonfile reads the values of a JSON file one at a time, from whatever part of it is in memory: the lines of
// JSON lines, the elements of an array, or the members of an object. It checks what it reads, keeps every digit of a
// number, and holds no more than the value it is at.
package jsonfile

import (
	"bytes"
	"errors"
	"fmt"
	"unicode/utf16"
	"unicode/utf8"
)

// Kind is what a value is.
type Kind uint8

const (
	Null Kind = iota
	Bool
	Number
	String
	Object
	Array
)

func (k Kind) String() string {
	return [...]string{"null", "a true or false", "a number", "a text", "an object", "an array"}[k]
}

// deepest is how many levels a value may nest.
const deepest = 1000

var (
	// ErrShort is a value whose end is not in what was given.
	ErrShort = errors.New("it ends inside a value")
	errDeep  = fmt.Errorf("it nests deeper than %d levels", deepest)
)

// SyntaxError is text that is not JSON, at a place in what was given.
type SyntaxError struct {
	Offset int
	What   string
}

func (e *SyntaxError) Error() string { return e.What }

func unexpected(raw []byte, i int, wanted string) error {
	c, _ := utf8.DecodeRune(raw[i:])
	return &SyntaxError{Offset: i, What: fmt.Sprintf("%q where %s belongs", c, wanted)}
}

// Space is the first place at or after i that holds no white space.
func Space(raw []byte, i int) int {
	for i < len(raw) && (raw[i] == ' ' || raw[i] == '\n' || raw[i] == '\r' || raw[i] == '\t') {
		i++
	}
	return i
}

// Skip checks the value that begins at i, white space ahead of it left out, and returns its end.
func Skip(raw []byte, i int) (end int, kind Kind, err error) { return skip(raw, Space(raw, i), 0) }

func skip(raw []byte, i, depth int) (int, Kind, error) {
	if i >= len(raw) {
		return i, Null, ErrShort
	}
	switch c := raw[i]; c {
	case '"':
		end, err := skipString(raw, i)
		return end, String, err
	case '{', '[':
		if depth >= deepest {
			return i, Null, errDeep
		}
		if c == '[' {
			end, err := skipArray(raw, i, depth)
			return end, Array, err
		}
		end, err := members(raw, i, depth, nil)
		return end, Object, err
	case 't':
		return literal(raw, i, "true", Bool)
	case 'f':
		return literal(raw, i, "false", Bool)
	case 'n':
		return literal(raw, i, "null", Null)
	}
	end, err := skipNumber(raw, i)
	return end, Number, err
}

func literal(raw []byte, i int, word string, kind Kind) (int, Kind, error) {
	have := raw[i:min(len(raw), i+len(word))]
	if string(have) == word {
		return i + len(word), kind, nil
	}
	if word[:len(have)] == string(have) {
		return i, kind, ErrShort
	}
	return i, kind, unexpected(raw, i, "a value")
}

// ends reports a byte that may follow a number.
func ends(c byte) bool {
	return c == ',' || c == '}' || c == ']' || c == ' ' || c == '\n' || c == '\r' || c == '\t'
}

// skipNumber takes a number at the end of raw for whole: whoever has more of the file asks again with it.
func skipNumber(raw []byte, i int) (int, error) {
	from := i
	digits := func() bool {
		start := i
		for i < len(raw) && raw[i]-'0' <= 9 {
			i++
		}
		return i > start
	}
	if raw[i] == '-' {
		i++
	}
	if i < len(raw) && raw[i] == '0' {
		i++
	} else if !digits() {
		if i == len(raw) {
			return i, ErrShort
		}
		return i, unexpected(raw, i, "a value")
	}
	if i < len(raw) && raw[i] == '.' {
		if i++; !digits() {
			if i == len(raw) {
				return i, ErrShort
			}
			return i, unexpected(raw, i, "a digit")
		}
	}
	if i < len(raw) && raw[i]|0x20 == 'e' {
		if i++; i < len(raw) && (raw[i] == '+' || raw[i] == '-') {
			i++
		}
		if !digits() {
			if i == len(raw) {
				return i, ErrShort
			}
			return i, unexpected(raw, i, "a digit")
		}
	}
	if i < len(raw) && !ends(raw[i]) {
		return from, unexpected(raw, i, "the end of a number")
	}
	return i, nil
}

func skipString(raw []byte, i int) (int, error) {
	i++
	for {
		for i < len(raw) && raw[i] != '"' && raw[i] != '\\' && raw[i] >= ' ' {
			i++
		}
		if i == len(raw) {
			return i, ErrShort
		}
		switch raw[i] {
		case '"':
			return i + 1, nil
		case '\\':
			if i+1 == len(raw) {
				return i, ErrShort
			}
			switch raw[i+1] {
			case '"', '\\', '/', 'b', 'f', 'n', 'r', 't':
				i += 2
			case 'u':
				for j := i + 2; j < i+6; j++ {
					if j >= len(raw) {
						return i, ErrShort
					}
					if _, ok := hex(raw[j]); !ok {
						return j, unexpected(raw, j, "a hexadecimal digit")
					}
				}
				i += 6
			default:
				return i, &SyntaxError{Offset: i, What: fmt.Sprintf("a text holds \\%c, which is no escape", raw[i+1])}
			}
		default:
			return i, &SyntaxError{Offset: i, What: "a text is not closed on its line"}
		}
	}
}

func hex(c byte) (rune, bool) {
	switch {
	case '0' <= c && c <= '9':
		return rune(c - '0'), true
	case 'a' <= c|0x20 && c|0x20 <= 'f':
		return rune(c|0x20-'a') + 10, true
	}
	return 0, false
}

func skipArray(raw []byte, i, depth int) (int, error) {
	i = Space(raw, i+1)
	if i < len(raw) && raw[i] == ']' {
		return i + 1, nil
	}
	for {
		end, _, err := skip(raw, Space(raw, i), depth+1)
		if err != nil {
			return end, err
		}
		i = Space(raw, end)
		if i == len(raw) {
			return i, ErrShort
		}
		if raw[i] == ']' {
			return i + 1, nil
		}
		if raw[i] != ',' {
			return i, unexpected(raw, i, "a comma or ]")
		}
		i++
	}
}

// Member is a member of an object: its name as it is written, between its quotes, and its value.
type Member struct {
	Name, Value []byte
	Kind        Kind
}

// Members checks the object that begins at i, hands fn each member, and returns the object's end. fn may be given some
// before an error.
func Members(raw []byte, i int, fn func(m Member)) (int, error) { return members(raw, i, 0, fn) }

func members(raw []byte, i, depth int, fn func(m Member)) (int, error) {
	i = Space(raw, i+1)
	if i < len(raw) && raw[i] == '}' {
		return i + 1, nil
	}
	for {
		i = Space(raw, i)
		if i == len(raw) {
			return i, ErrShort
		}
		if raw[i] != '"' {
			return i, unexpected(raw, i, "a name in quotes")
		}
		named, err := skipString(raw, i)
		if err != nil {
			return named, err
		}
		name := raw[i:named]
		if i = Space(raw, named); i == len(raw) {
			return i, ErrShort
		}
		if raw[i] != ':' {
			return i, unexpected(raw, i, "a colon")
		}
		start := Space(raw, i+1)
		end, kind, err := skip(raw, start, depth+1)
		if err != nil {
			return end, err
		}
		if fn != nil {
			fn(Member{Name: name, Value: raw[start:end], Kind: kind})
		}
		if i = Space(raw, end); i == len(raw) {
			return i, ErrShort
		}
		if raw[i] == '}' {
			return i + 1, nil
		}
		if raw[i] != ',' {
			return i, unexpected(raw, i, "a comma or }")
		}
		i++
	}
}

// AppendText appends the text that a checked JSON string holds. What is no character, half of a pair or a byte that is
// not UTF-8, becomes U+FFFD, and whole says there was none.
func AppendText(out, quoted []byte) (text []byte, whole bool) {
	v := quoted[1 : len(quoted)-1]
	whole = true
	for len(v) > 0 {
		i := bytes.IndexByte(v, '\\')
		plain := v
		if i >= 0 {
			plain = v[:i]
		}
		if utf8.Valid(plain) {
			out = append(out, plain...)
		} else {
			out, whole = append(out, bytes.ToValidUTF8(plain, []byte("\uFFFD"))...), false
		}
		if i < 0 {
			break
		}
		c := v[i+1]
		v = v[i+2:]
		switch c {
		case 'b':
			out = append(out, '\b')
		case 'f':
			out = append(out, '\f')
		case 'n':
			out = append(out, '\n')
		case 'r':
			out = append(out, '\r')
		case 't':
			out = append(out, '\t')
		case 'u':
			r := unit(v)
			v = v[4:]
			if utf16.IsSurrogate(r) {
				if len(v) >= 6 && v[0] == '\\' && v[1] == 'u' {
					if pair := utf16.DecodeRune(r, unit(v[2:])); pair != utf8.RuneError {
						out, v = utf8.AppendRune(out, pair), v[6:]
						continue
					}
				}
				whole = false
			}
			out = utf8.AppendRune(out, r)
		default:
			out = append(out, c)
		}
	}
	return out, whole
}

func unit(v []byte) rune {
	r := rune(0)
	for _, c := range v[:4] {
		d, _ := hex(c)
		r = r<<4 | d
	}
	return r
}

// AppendCompact appends a checked value without the white space between its parts.
func AppendCompact(out, value []byte) []byte {
	for i := 0; i < len(value); {
		switch c := value[i]; c {
		case ' ', '\n', '\r', '\t':
			i++
		case '"':
			end, _ := skipString(value, i)
			out = append(out, value[i:end]...)
			i = end
		default:
			out = append(out, c)
			i++
		}
	}
	return out
}
