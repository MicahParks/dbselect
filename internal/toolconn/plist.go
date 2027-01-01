package toolconn

import (
	"encoding/binary"
	"errors"
	"math"
	"strconv"
	"strings"
	"unicode/utf16"
)

const (
	binaryPlist = "bplist00"
	// allotted is the room made for a collection before what it holds is read: one may hold itself.
	allotted = 1024
)

var errPlist = errors.New("the file is not a property list")

// parsePlist reads a property list, XML or binary, as nested map[string]any and []any of strings: a number and a
// boolean are their text, and a date and data are left empty.
func parsePlist(data []byte) (any, error) {
	if strings.HasPrefix(string(data[:min(len(data), len(binaryPlist))]), binaryPlist) {
		return parseBinaryPlist(data)
	}
	root, err := parseXML(data)
	if err != nil || root.name != "plist" || len(root.children) == 0 {
		return nil, errPlist
	}
	return plistValue(root.children[0])
}

func plistValue(e *element) (any, error) {
	switch e.name {
	case "dict":
		out := make(map[string]any, len(e.children)/2)
		if len(e.children)%2 != 0 {
			return nil, errPlist
		}
		for i := 0; i < len(e.children); i += 2 {
			if e.children[i].name != "key" {
				return nil, errPlist
			}
			value, err := plistValue(e.children[i+1])
			if err != nil {
				return nil, err
			}
			out[e.children[i].text] = value
		}
		return out, nil
	case "array":
		out := make([]any, 0, len(e.children))
		for _, c := range e.children {
			value, err := plistValue(c)
			if err != nil {
				return nil, err
			}
			out = append(out, value)
		}
		return out, nil
	case "true", "false":
		return e.name, nil
	case "string", "integer", "real":
		return e.text, nil
	case "data", "date":
		return "", nil
	}
	return nil, errPlist
}

// binaryReader reads Apple's binary property list: objects by their place in a table of offsets.
type binaryReader struct {
	data    []byte
	offsets []uint64
	refSize int
	objects int
	// texts are the strings read, by their object: many references to one hold it once.
	texts map[uint64]string
}

func parseBinaryPlist(data []byte) (any, error) {
	const trailer = 32
	if len(data) < len(binaryPlist)+trailer {
		return nil, errPlist
	}
	end := data[len(data)-trailer:]
	offsetSize, refSize := int(end[6]), int(end[7])
	count, top, table := binary.BigEndian.Uint64(end[8:]), binary.BigEndian.Uint64(end[16:]), binary.BigEndian.Uint64(end[24:])
	size := uint64(len(data) - trailer)
	if offsetSize < 1 || offsetSize > 8 || refSize < 1 || refSize > 8 || count == 0 || count > size || top >= count || table > size || count*uint64(offsetSize) > size-table {
		return nil, errPlist
	}
	r := &binaryReader{data: data[:size], offsets: make([]uint64, count), refSize: refSize, texts: map[uint64]string{}}
	for i := range r.offsets {
		at := table + uint64(i*offsetSize)
		r.offsets[i] = bigEndian(data[at : at+uint64(offsetSize)])
	}
	return r.object(top, 0)
}

func bigEndian(b []byte) uint64 {
	var n uint64
	for _, c := range b {
		n = n<<8 | uint64(c)
	}
	return n
}

// slice is size bytes at from, or nil where the file holds fewer.
func (r *binaryReader) slice(from, size uint64) []byte {
	if from > uint64(len(r.data)) || size > uint64(len(r.data))-from {
		return nil
	}
	return r.data[from : from+size : from+size]
}

func (r *binaryReader) object(ref uint64, depth int) (any, error) {
	if r.objects++; ref >= uint64(len(r.offsets)) || depth > maxDepth || r.objects > maxElements {
		return nil, errPlist
	}
	if text, ok := r.texts[ref]; ok {
		return text, nil
	}
	at := r.offsets[ref]
	head := r.slice(at, 1)
	if head == nil {
		return nil, errPlist
	}
	kind, low := head[0]>>4, uint64(head[0]&0x0f)
	at++
	if kind == 0x0 {
		return map[uint64]string{8: "false", 9: "true"}[low], nil
	}
	if kind == 0x1 || kind == 0x2 {
		if low > 4 {
			return nil, errPlist
		}
		b := r.slice(at, 1<<low)
		switch {
		case b == nil:
			return nil, errPlist
		case kind == 0x1:
			return strconv.FormatInt(int64(bigEndian(b[max(0, len(b)-8):])), 10), nil
		case len(b) == 4:
			return strconv.FormatFloat(float64(math.Float32frombits(uint32(bigEndian(b)))), 'f', -1, 32), nil
		}
		return strconv.FormatFloat(math.Float64frombits(bigEndian(b)), 'f', -1, 64), nil
	}
	if low == 0x0f && kind != 0x3 && kind != 0x8 {
		size := r.slice(at, 1)
		if size == nil || size[0]>>4 != 0x1 || size[0]&0x0f > 3 {
			return nil, errPlist
		}
		width := uint64(1) << (size[0] & 0x0f)
		b := r.slice(at+1, width)
		if b == nil {
			return nil, errPlist
		}
		low, at = bigEndian(b), at+1+width
	}
	if low > uint64(len(r.data)) {
		return nil, errPlist
	}
	switch kind {
	case 0x3, 0x4, 0x8:
		return "", nil
	case 0x5, 0x7:
		b := r.slice(at, low)
		if b == nil {
			return nil, errPlist
		}
		r.texts[ref] = string(b)
		return r.texts[ref], nil
	case 0x6:
		b := r.slice(at, 2*low)
		if b == nil {
			return nil, errPlist
		}
		units := make([]uint16, low)
		for i := range units {
			units[i] = binary.BigEndian.Uint16(b[2*i:])
		}
		r.texts[ref] = string(utf16.Decode(units))
		return r.texts[ref], nil
	case 0xa, 0xc:
		if low > maxElements {
			return nil, errPlist
		}
		refs := r.slice(at, low*uint64(r.refSize))
		if refs == nil {
			return nil, errPlist
		}
		out := make([]any, 0, min(low, allotted))
		for i := range low {
			value, err := r.object(r.ref(refs, i), depth+1)
			if err != nil {
				return nil, err
			}
			out = append(out, value)
		}
		return out, nil
	case 0xd:
		if low > maxElements {
			return nil, errPlist
		}
		refs := r.slice(at, 2*low*uint64(r.refSize))
		if refs == nil {
			return nil, errPlist
		}
		out := make(map[string]any, min(low, allotted))
		for i := range low {
			key, err := r.object(r.ref(refs, i), depth+1)
			if err != nil {
				return nil, err
			}
			word, ok := key.(string)
			if !ok {
				return nil, errPlist
			}
			if out[word], err = r.object(r.ref(refs, low+i), depth+1); err != nil {
				return nil, err
			}
		}
		return out, nil
	}
	return nil, errPlist
}

func (r *binaryReader) ref(refs []byte, i uint64) uint64 {
	size := uint64(r.refSize)
	return bigEndian(refs[i*size : (i+1)*size])
}
