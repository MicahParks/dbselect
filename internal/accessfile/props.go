package accessfile

import (
	"math"
	"strings"
)

// properties are what Access keeps of a table or a query beside its definition: the object's own under an empty name,
// and each column's under its name in lower case.
type properties map[string]propertyMap

type propertyMap map[string]property

type property struct {
	kind Type
	b    []byte
	file *File
}

func (p properties) of(name string) propertyMap { return p[strings.ToLower(name)] }

func (p propertyMap) text(name string) string {
	v, ok := p[strings.ToLower(name)]
	if !ok || v.kind != ShortText && v.kind != LongText {
		return ""
	}
	text, err := v.file.text(nil, v.b)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(text))
}

func (p propertyMap) boolean(name string) (is, ok bool) {
	v, ok := p[strings.ToLower(name)]
	if !ok || v.kind != Boolean || len(v.b) == 0 {
		return false, false
	}
	return v.b[0] != 0, true
}

func (p propertyMap) yes(name string) bool {
	is, _ := p.boolean(name)
	return is
}

func (p propertyMap) number(name string) (int, bool) {
	v, ok := p[strings.ToLower(name)]
	switch {
	case ok && v.kind == Byte && len(v.b) >= 1:
		return int(v.b[0]), true
	case ok && v.kind == Integer && len(v.b) >= 2:
		return u16(v.b, 0), true
	case ok && v.kind == Long && len(v.b) >= 4:
		return int(min(u32(v.b, 0), math.MaxInt32)), true
	}
	return 0, false
}

const (
	propertyNames = 0x80
	maxProperties = 1 << 16
)

// properties reads the bytes they are kept in.
func (f *File) properties(b []byte) (properties, error) {
	out := properties{}
	if len(b) == 0 {
		return out, nil
	}
	r := &reader{b: b}
	if mark := string(r.bytes(4)); mark != "MR2\x00" && mark != "KKD\x00" {
		return nil, damaged("a table's properties do not begin as they should")
	}
	var names []string
	for r.left() > 0 && r.err == nil {
		size, kind := r.u32(), r.u16()
		if size < 6 || uint64(size) > uint64(len(b)) {
			return nil, damaged("a table's properties are out of their bounds")
		}
		in := &reader{b: r.bytes(int(size) - 6)}
		if r.err != nil {
			return nil, r.err
		}
		if kind == propertyNames {
			names = names[:0]
			for in.left() > 0 && in.err == nil {
				names = append(names, f.name(in.bytes(in.u16())))
			}
			if in.err != nil {
				return nil, in.err
			}
			continue
		}
		name := ""
		if in.left() > 0 {
			size := in.u32()
			at := in.at
			if size > 6 {
				name = f.name(in.bytes(in.u16()))
			}
			if size < 4 || int64(size)-4 > int64(len(in.b)-at) {
				return nil, damaged("a table's properties are out of their bounds")
			}
			in.at = at + int(size) - 4
		}
		if kind != 0 && kind != 1 {
			// An index's.
			continue
		}
		values := out[strings.ToLower(name)]
		if values == nil {
			values = propertyMap{}
			out[strings.ToLower(name)] = values
		}
		for in.left() > 0 && in.err == nil {
			at := in.at
			size := in.u16()
			in.skip(1)
			kind, nth := Type(in.u8()), in.u16()
			value := in.bytes(in.u16())
			if in.err != nil || nth >= len(names) || size < 2 || size > len(in.b)-at {
				return nil, damaged("a table's properties are out of their bounds")
			}
			values[strings.ToLower(names[nth])] = property{kind: kind, b: value, file: f}
			in.at = at + size
		}
		if in.err != nil {
			return nil, in.err
		}
	}
	return out, r.err
}
