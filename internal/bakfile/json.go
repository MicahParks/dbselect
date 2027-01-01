package bakfile

import (
	"bytes"
	"strconv"
)

// SQL Server 2025 stores its json type as a tree of its own: the keys once each in a table, and each value a word that
// holds it or says where it is.
const (
	jsonDepth   = 130
	jsonTrailer = 16
	jsonKind    = 0xC0000000
	jsonInteger = 0x80000000
)

type jsonReader struct {
	b    []byte
	out  []byte
	wide bool
	// keys are where each key is, count of them from keys on.
	keys, count int
	// left bounds how many values and places for them are read: each takes four bytes of its own, and a document that
	// has more than its bytes allow names one twice.
	left int
}

var errJSON = damaged("a JSON value does not read")

func appendJSON(out, b []byte) (_ []byte, err error) {
	defer guard(&err, func() string { return "a JSON value" })
	if len(b) == 0 {
		return out, nil
	}
	if len(b) < 2+jsonTrailer || b[1]&^1 != 0 {
		return nil, unread("a JSON value is stored in a form dbSelect does not know")
	}
	j := &jsonReader{b: b, out: out, wide: b[1]&1 != 0, left: 2 * (len(b)/4 + 1)}
	end := len(b) - jsonTrailer
	if b[end] != 8 || b[len(b)-3]|b[len(b)-2]|b[len(b)-1] != 0 {
		return nil, unread("a JSON value is stored in a form dbSelect does not know")
	}
	root, table := u32(b, end+5), u32(b, end+9)
	if table != 0xFFFFFFFF {
		if int(table) >= end || b[table] != 6 {
			return nil, errJSON
		}
		count, spare, at := j.node(int(table))
		slots := count + spare&0x7F
		if at += 4 * slots; spare&0x80 != 0 {
			at += slots * j.word()
		}
		j.keys, j.count = at, count
	}
	if err := j.value(root, 0); err != nil {
		return nil, err
	}
	return j.out, nil
}

func (j *jsonReader) word() int {
	if j.wide {
		return 4
	}
	return 2
}

func (j *jsonReader) reference(at int) int {
	if j.wide {
		return int(u32(j.b, at))
	}
	return u16(j.b, at)
}

// node reads the count of a node, how many more places it has, and where they begin.
func (j *jsonReader) node(at int) (count, spare, slots int) {
	at++
	count = j.reference(at)
	at += j.word()
	return count, int(j.b[at]), at + 1
}

// sized is the bytes at a place that begin with how many they are.
func (j *jsonReader) sized(at int) ([]byte, error) {
	first := j.b[at]
	width := 0
	for n := 1; n <= 4; n++ {
		if first>>(n-1)&1 != 0 {
			width = n
			break
		}
	}
	if width == 0 {
		return nil, errJSON
	}
	size := 0
	for i := range width {
		size |= int(j.b[at+i]) << (8 * i)
	}
	at += width
	return j.b[at : at+size>>width], nil
}

func (j *jsonReader) value(v uint32, depth int) error {
	if j.left--; j.left < 0 || depth > jsonDepth {
		return errJSON
	}
	switch v & jsonKind {
	case jsonInteger:
		j.out = strconv.AppendInt(j.out, int64(int32(v<<2)>>2), 10)
		return nil
	case jsonKind:
		word, ok := map[uint32]string{0: "false", 1: "true", 2: "null", 4: "{}", 5: "[]", 6: `""`}[v&^jsonKind]
		if !ok {
			return errJSON
		}
		j.out = append(j.out, word...)
		return nil
	case 0:
	default:
		return errJSON
	}
	at := int(v)
	if at >= len(j.b)-jsonTrailer {
		return errJSON
	}
	switch j.b[at] {
	case 1, 2:
		return j.children(at, j.b[at] == 1, depth)
	case 3:
		s, err := j.sized(at + 1)
		if err != nil {
			return err
		}
		j.quote(s)
	case 4:
		j.out = strconv.AppendInt(j.out, i64(j.b, at+1), 10)
	case 5:
		return j.decimal(at + 1)
	default:
		return errJSON
	}
	return nil
}

// decimal reads a number with a point: its length counts pairs of bytes, and one more.
func (j *jsonReader) decimal(at int) error {
	n := int(j.b[at] >> 1)
	size := 2 * (n - 1)
	if j.b[at]&1 == 0 || n < 2 || size > 16 {
		return errJSON
	}
	at++
	precision, scale, sign := j.b[at], int(j.b[at+1]), j.b[at+2]
	if precision == 0 || precision > 38 || scale > int(precision) || sign > 1 {
		return errJSON
	}
	j.out = appendDecimal(j.out, j.b[at+2:at+3+size], scale)
	return nil
}

func (j *jsonReader) children(at int, object bool, depth int) error {
	count, spare, refs := j.node(at)
	slots := count + spare
	values := refs
	open, end := byte('['), byte(']')
	if object {
		values += slots * j.word()
		open, end = '{', '}'
	}
	j.out = append(j.out, open)
	deleted := 0x8000
	if j.wide {
		deleted = 0x80000000
	}
	first := true
	for i := range count {
		if j.left--; j.left < 0 {
			return errJSON
		}
		reference := 0
		if object {
			if reference = j.reference(refs + i*j.word()); reference&deleted != 0 {
				continue
			}
		}
		if !first {
			j.out = append(j.out, ',')
		}
		first = false
		if object {
			if err := j.key(reference); err != nil {
				return err
			}
		}
		if err := j.value(u32(j.b, values+4*i), depth+1); err != nil {
			return err
		}
		if len(j.out) > valueMost {
			return errJSON
		}
	}
	j.out = append(j.out, end)
	return nil
}

// key writes a key as it is stored, which is as JSON has it between its quotes.
func (j *jsonReader) key(i int) error {
	if i >= j.count {
		return errJSON
	}
	at := u32(j.b, j.keys+4*i)
	if at == jsonKind|6 {
		j.out = append(j.out, `"":`...)
		return nil
	}
	if j.b[at] != 7 {
		return errJSON
	}
	key, err := j.sized(int(at) + 1)
	if err != nil {
		return err
	}
	for i := 0; i < len(key); i++ {
		if key[i] == '\\' {
			if i++; i == len(key) {
				return errJSON
			}
		} else if key[i] == '"' || key[i] < ' ' {
			return errJSON
		}
	}
	j.out = append(j.out, '"')
	j.out = append(j.out, bytes.ToValidUTF8(key, []byte("\uFFFD"))...)
	j.out = append(j.out, `":`...)
	return nil
}

func (j *jsonReader) quote(s []byte) {
	j.out = append(j.out, '"')
	for _, c := range bytes.ToValidUTF8(s, []byte("\uFFFD")) {
		if i := bytes.IndexByte([]byte("\"\\\b\f\n\r\t"), c); i >= 0 {
			j.out = append(j.out, '\\', `"\bfnrt`[i])
		} else if c < ' ' {
			j.out = append(j.out, `\u00`...)
			j.out = append(j.out, "0123456789ABCDEF"[c>>4], "0123456789ABCDEF"[c&15])
		} else {
			j.out = append(j.out, c)
		}
	}
	j.out = append(j.out, '"')
}
