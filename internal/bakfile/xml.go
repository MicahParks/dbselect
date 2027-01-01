package bakfile

import (
	"encoding/base64"
	"math"
	"strconv"
	"strings"
	"time"
)

// XML is stored as tokens (MS-BINXML), and shown as the text SQL Server writes of them.
const (
	xmlDepth = 1024
	xmlFrame = 8040
)

type xmlSpan []byte

type xmlName struct{ prefix, local xmlSpan }

type xmlReader struct {
	b    []byte
	at   int
	out  []byte
	name []xmlSpan
	full []xmlName
	open []xmlName
	// started is a tag that is still to be closed, and nested how many documents this one is in.
	started bool
	nested  int
	// most is how long out may be.
	most int
}

// xmlGrows is how many times longer a value's text may be than what is stored: a name is stored once, and then told by
// a number each time.
const xmlGrows = 1024

var (
	errXML     = damaged("an XML value does not read")
	errXMLSize = damaged("an XML value is longer than any its size could be of")
)

// appendXML adds an XML value's text to out.
func appendXML(out, b []byte) (_ []byte, err error) {
	defer guard(&err, func() string { return "an XML value" })
	if len(b) >= 2 && b[0] == 0xE8 && b[1] == 0xE8 {
		if b, err = unpackXML(b); err != nil {
			return nil, err
		}
	}
	x := &xmlReader{b: b, out: out, most: len(out) + min(valueMost, 1<<20+xmlGrows*len(b))}
	if err := x.document(false); err != nil {
		return nil, err
	}
	return x.out, nil
}

// unpackXML undoes the compression SQL Server 2022 has for an XML index and column of their own.
func unpackXML(b []byte) ([]byte, error) {
	if b[2] != 1 || b[3] != 0 || int(u32(b, 4)) != len(b)-12 {
		return nil, unread("an XML value is compressed in a way dbSelect does not know")
	}
	total, first := int(u32(b, 8)), int(u32(b, 20))
	if total > valueMost || first <= 12 || first > len(b) || (first-12)%12 != 0 {
		return nil, errXML
	}
	held, end := 0, first
	for at := 12; at < first; at += 12 {
		stored, size, from := int(u32(b, at)), int(u32(b, at+4)), int(u32(b, at+8))
		held += size
		if stored == 0 || size == 0 || size > xmlFrame || from != end || stored > len(b)-from || held > total {
			return nil, errXML
		}
		end += stored
	}
	if held != total {
		return nil, errXML
	}
	out := make([]byte, total)
	into := out
	h := new(huffman)
	for at := 12; at < first; at += 12 {
		stored, size, from := int(u32(b, at)), int(u32(b, at+4)), int(u32(b, at+8))
		if stored == size {
			copy(into, b[from:from+size])
		} else if err := unpackXpress(h, b[from:from+stored], into[:size], false); err != nil {
			return nil, err
		}
		into = into[size:]
	}
	return out, nil
}

func (x *xmlReader) byte() byte {
	x.at++
	return x.b[x.at-1]
}

func (x *xmlReader) peek() int {
	if x.at < len(x.b) {
		return int(x.b[x.at])
	}
	return -1
}

func (x *xmlReader) take(n int) []byte {
	x.at += n
	return x.b[x.at-n : x.at]
}

func (x *xmlReader) number() int {
	v := 0
	for shift := 0; shift <= 28; shift += 7 {
		c := x.byte()
		v |= int(c&0x7F) << shift
		if c < 0x80 {
			break
		}
	}
	return v & math.MaxInt32
}

func (x *xmlReader) text() xmlSpan { return x.take(2 * x.number()) }

func (x *xmlReader) document(nested bool) error {
	head := x.take(5)
	if head[0] != 0xDF || head[1] != 0xFF || head[2] > 2 || head[3] != 0xB0 || head[4] != 4 {
		return errXML
	}
	if x.nested+len(x.open) >= xmlDepth {
		return errXML
	}
	x.nested++
	name, full := x.name, x.full
	x.reset()
	err := x.content(nested)
	x.name, x.full = name, full
	x.nested--
	return err
}

func (x *xmlReader) reset() { x.name, x.full = []xmlSpan{nil}, []xmlName{{}} }

// names reads what gives names to numbers, and is false for any other token.
func (x *xmlReader) names(token byte) bool {
	switch token {
	case 0xF0:
		x.name = append(x.name, x.text())
	case 0xEF:
		_, prefix, local := x.number(), x.number(), x.number()
		x.full = append(x.full, xmlName{x.name[prefix], x.name[local]})
	case 0xE9:
		x.reset()
	case 0xEA:
		x.take(x.number())
	default:
		return false
	}
	return true
}

func (x *xmlReader) writeName(n xmlName) {
	x.out = appendWide(x.out, n.prefix)
	if len(n.local) > 0 {
		if len(n.prefix) > 0 {
			x.out = append(x.out, ':')
		}
		x.out = appendWide(x.out, n.local)
	}
}

func (x *xmlReader) closeTag() {
	if x.started {
		x.out = append(x.out, '>')
		x.started = false
	}
}

func (x *xmlReader) qualified() (xmlName, error) {
	n := x.number()
	if n == 0 || n >= len(x.full) {
		return xmlName{}, errXML
	}
	return x.full[n], nil
}

func (x *xmlReader) element() error {
	if x.nested+len(x.open) >= xmlDepth {
		return errXML
	}
	x.closeTag()
	n, err := x.qualified()
	if err != nil {
		return err
	}
	x.out = append(x.out, '<')
	x.writeName(n)
	x.open = append(x.open, n)
	x.started = true
	for any := false; ; {
		if len(x.out) > x.most {
			return errXMLSize
		}
		switch token := x.peek(); {
		case token == 0xF6:
			x.at++
			if err := x.attribute(); err != nil {
				return err
			}
			any = true
		case token == 0xF5 && any:
			x.at++
			return nil
		case token == 0xF0, token == 0xEF, token == 0xE9, token == 0xEA:
			x.names(x.byte())
		default:
			return nil
		}
	}
}

func (x *xmlReader) attribute() error {
	n, err := x.qualified()
	if err != nil {
		return err
	}
	x.out = append(x.out, ' ')
	x.writeName(n)
	x.out = append(x.out, `="`...)
	for {
		if len(x.out) > x.most {
			return errXMLSize
		}
		if token := x.peek(); token < 0 || token == 0xF6 || token == 0xF5 {
			break
		}
		token := x.byte()
		if x.names(token) {
			continue
		}
		if token >= 0xE9 {
			return errXML
		}
		units, ascii, _, err := x.atom(token)
		if err != nil {
			return err
		}
		x.escaped(units, true)
		x.out = append(x.out, ascii...)
	}
	x.out = append(x.out, '"')
	return nil
}

func (x *xmlReader) escaped(s xmlSpan, attribute bool) {
	from := 0
	for i := 0; i+1 < len(s); i += 2 {
		if s[i+1] != 0 {
			continue
		}
		escape := ""
		switch s[i] {
		case '&':
			escape = "&amp;"
		case '<':
			escape = "&lt;"
		case '>':
			escape = "&gt;"
		case '\r':
			escape = "&#x0D;"
		case '"':
			escape = "&quot;"
		case '\t':
			escape = "&#x09;"
		case '\n':
			escape = "&#x0A;"
		default:
			continue
		}
		if !attribute && (s[i] == '"' || s[i] == '\t' || s[i] == '\n') {
			continue
		}
		x.out = append(appendWide(x.out, s[from:i]), escape...)
		from = i + 2
	}
	x.out = appendWide(x.out, s[from:])
}

// textNode writes text of an element. The last of what is all white space is written by its number: read again, it would
// be dropped otherwise.
func (x *xmlReader) textNode(s xmlSpan) {
	for i := 0; i+1 < len(s); i += 2 {
		if s[i+1] != 0 || s[i] != ' ' && s[i] != '\t' && s[i] != '\n' && s[i] != '\r' {
			x.escaped(s, false)
			return
		}
	}
	if len(s) < 2 {
		return
	}
	x.escaped(s[:len(s)-2], false)
	x.out = append(x.out, "&#x"...)
	last := strings.ToUpper(strconv.FormatInt(int64(s[len(s)-2]), 16))
	x.out = append(append(append(x.out, "00"[:2-len(last)]...), last...), ';')
}

func (x *xmlReader) endElement() error {
	if len(x.open) == 0 {
		return errXML
	}
	n := x.open[len(x.open)-1]
	x.open = x.open[:len(x.open)-1]
	if x.started {
		x.out = append(x.out, "/>"...)
		x.started = false
		return nil
	}
	x.out = append(x.out, "</"...)
	x.writeName(n)
	x.out = append(x.out, '>')
	return nil
}

func (x *xmlReader) content(nested bool) error {
	depth := len(x.open)
	for x.at < len(x.b) {
		if len(x.out) > x.most {
			return errXMLSize
		}
		token := x.byte()
		if x.names(token) {
			continue
		}
		var err error
		switch token {
		case 0xF8:
			err = x.element()
		case 0xF7:
			if len(x.open) <= depth {
				return errXML
			}
			err = x.endElement()
		case 0xF3:
			x.closeTag()
			x.out = append(appendWide(append(x.out, "<!--"...), x.text()), "-->"...)
		case 0xF4:
			x.closeTag()
			x.out = append(appendWide(append(x.out, "<?"...), x.name[x.number()]), ' ')
			x.out = append(appendWide(x.out, x.text()), "?>"...)
		case 0xF2:
			x.closeTag()
			x.escaped(x.text(), false)
			for x.peek() == 0xF2 {
				x.at++
				x.escaped(x.text(), false)
			}
			if x.byte() != 0xF1 {
				return errXML
			}
		case 0xFE:
			// What the document said of its encoding, which SQL Server does not write again.
			x.text()
			if x.peek() == 0xFD {
				x.at++
				x.text()
			}
			x.byte()
		case 0xEC:
			err = x.document(true)
		case 0xEB:
			if !nested || len(x.open) != depth {
				return errXML
			}
			return nil
		default:
			if token >= 0xE9 {
				return errXML
			}
			var units xmlSpan
			var ascii string
			var wide bool
			if units, ascii, wide, err = x.atom(token); err != nil {
				return err
			}
			if wide && len(units) == 0 {
				continue
			}
			x.closeTag()
			if wide {
				x.textNode(units)
			} else {
				x.out = append(x.out, ascii...)
			}
		}
		if err != nil {
			return err
		}
	}
	if nested || len(x.open) != depth {
		return errXML
	}
	return nil
}

// atom reads one value: text as it is stored, or another type's in the letters SQL Server writes it with.
func (x *xmlReader) atom(token byte) (units xmlSpan, ascii string, wide bool, err error) {
	switch token {
	case 0x0E, 0x11, 0x18:
		return x.text(), "", true, nil
	case 0x87:
		ascii, err = x.decimal()
	case 0x04:
		ascii, err = xmlFloat(math.Float64frombits(u64(x.take(8), 0)), 15)
	case 0x03:
		ascii, err = xmlFloat(float64(math.Float32frombits(u32(x.take(4), 0))), 7)
	case 0x86:
		ascii = strconv.FormatBool(x.byte() != 0)
	case 0x85:
		ascii = base64.StdEncoding.EncodeToString(x.take(x.number()))
	case 0x84:
		ascii = strings.ToUpper(hexOf(x.take(x.number())))
	case 0x7A, 0x7B, 0x7C, 0x7D, 0x7E, 0x7F:
		ascii, err = x.date(token)
	default:
		err = unread("an XML value holds a value of a type dbSelect does not read (0x%02X)", token)
	}
	return nil, ascii, false, err
}

func hexOf(b []byte) string {
	const digits = "0123456789abcdef"
	out := make([]byte, 0, 2*len(b))
	for _, c := range b {
		out = append(out, digits[c>>4], digits[c&15])
	}
	return string(out)
}

func (x *xmlReader) decimal() (string, error) {
	size := x.number()
	if size != 7 && size != 11 && size != 15 && size != 19 {
		return "", errXML
	}
	b := x.take(size)
	if b[0] > 38 || b[1] > b[0] || b[2] > 1 {
		return "", errXML
	}
	out := string(appendDecimal(nil, b[2:], int(b[1])))
	if strings.Contains(out, ".") {
		out = strings.TrimSuffix(strings.TrimRight(out, "0"), ".")
	}
	if out == "-0" {
		out = "0"
	}
	return out, nil
}

// xmlFloat is a number as XQuery writes it: with a point from a millionth to a million, and with an exponent past them.
func xmlFloat(v float64, digits int) (string, error) {
	switch {
	case math.IsInf(v, 1):
		return "INF", nil
	case math.IsInf(v, -1):
		return "-INF", nil
	case math.IsNaN(v):
		return "", errXML
	case v == 0 && math.Signbit(v):
		return "-0.0E0", nil
	case v == 0:
		return "0.0E0", nil
	}
	mantissa, power, _ := strings.Cut(strconv.FormatFloat(v, 'e', digits-1, 64), "e")
	exponent, err := strconv.Atoi(power)
	if err != nil {
		return "", err
	}
	short := func(s string) string {
		if strings.Contains(s, ".") {
			s = strings.TrimSuffix(strings.TrimRight(s, "0"), ".")
		}
		return s
	}
	if exponent >= -6 && exponent <= 5 {
		return short(strconv.FormatFloat(v, 'f', max(0, digits-1-exponent), 64)), nil
	}
	if mantissa = short(mantissa); !strings.Contains(mantissa, ".") {
		mantissa += ".0"
	}
	return mantissa + "E" + strconv.Itoa(exponent), nil
}

func (x *xmlReader) date(token byte) (string, error) {
	var ticks uint64
	if token != 0x7F {
		scale := int(x.byte())
		if scale > 7 {
			return "", errXML
		}
		for i, c := range x.take(timeSize(scale)) {
			ticks |= uint64(c) << (8 * i)
		}
		for ; scale < 7; scale++ {
			ticks *= 10
		}
	}
	b := x.take(3)
	days := int(b[0]) | int(b[1])<<8 | int(b[2])<<16
	if days > lastDay || ticks >= ticksOfDay {
		return "", errXML
	}
	at := dayOf(days).Add(time.Duration(ticks) * 100)
	zone := ""
	if token <= 0x7C {
		offset := int(int16(u16(x.take(2), 0)))
		if offset < -14*60 || offset > 14*60 {
			return "", errXML
		}
		at = at.Add(time.Duration(offset) * time.Minute)
		if zone = "Z"; offset != 0 {
			zone = at.In(time.FixedZone("", offset*60)).Format("-07:00")
		}
	}
	const day, clock = "2006-01-02", "15:04:05.9999999"
	switch token {
	case 0x7B, 0x7E:
		return at.Format(day+"T"+clock) + zone, nil
	case 0x7C, 0x7F:
		return at.Format(day) + zone, nil
	}
	return at.Format(clock) + zone, nil
}
