package bakfile

import (
	"encoding/hex"
	"os"
	"strconv"
	"strings"
	"testing"
)

// shownValue is a value as a line of testdata/values.txt has it.
func shownValue(v Value) string {
	switch {
	case v.Null:
		return "NULL"
	case v.Bytes != nil:
		return strconv.Quote(string(v.Bytes))
	case v.Real != 0:
		return strconv.FormatFloat(v.Real, 'g', -1, 64)
	}
	return strconv.FormatInt(v.Integer, 10)
}

type storedValue struct {
	of    physical
	bytes []byte
	shown string
}

// storedValues are values of every type as SQL Server 2025 stored them, each with what the server's own CONVERT gives.
func storedValues(t testing.TB) []storedValue {
	b, err := os.ReadFile("testdata/values.txt")
	if err != nil {
		t.Fatal(err)
	}
	var out []storedValue
	for line := range strings.Lines(string(b)) {
		fields := strings.SplitN(strings.TrimSpace(line), " ", 7)
		number := func(i, base int) int {
			n, err := strconv.ParseInt(fields[i], base, 64)
			if err != nil {
				t.Fatal(err)
			}
			return int(n)
		}
		raw, err := hex.DecodeString(fields[5])
		if err != nil {
			t.Fatal(err)
		}
		of := physical{name: "v", kind: byte(number(0, 16)), length: number(1, 10), precision: number(2, 10), scale: number(3, 10), collation: int32(number(4, 10)), unpadded: true}
		out = append(out, storedValue{of, raw, fields[6]})
	}
	return out
}

func TestValues(t *testing.T) {
	for _, stored := range storedValues(t) {
		v, _, err := appendValue(nil, &stored.of, stored.bytes)
		if err != nil {
			t.Errorf("type %02x, %x: %v", stored.of.kind, stored.bytes, err)
		} else if got := shownValue(v); got != stored.shown {
			t.Errorf("type %02x, %x: got %s, not %s", stored.of.kind, stored.bytes, got, stored.shown)
		}
	}
}

// TestBytesOfNoText reads text that is no UTF-8 as the server does: each sequence that is cut short is one U+FFFD.
func TestBytesOfNoText(t *testing.T) {
	var utf8 int32
	for id, c := range collations() {
		if c.page == codePageUTF8 {
			utf8 = id
		}
	}
	for stored, want := range map[string]string{
		"\xB7\xA4A": "\uFFFD\uFFFDA", "\xE2\x82A": "\uFFFDA", "\xF0\x9F\x98A": "\uFFFDA", "\xC0A": "\uFFFDA", "\xF8\x88\x80A": "\uFFFD\uFFFD\uFFFDA", "é\xD7\xB3": "é\u05F3",
		"\xED\xA0\x80": "\uFFFD\uFFFD", "\xE0\x80A": "\uFFFDA", "\xF0\x80\x80A": "\uFFFD\uFFFDA", "\xF4\x90A": "\uFFFDA", "\xF1\x80\x80A": "\uFFFDA",
	} {
		if got, err := appendText(nil, []byte(stored), utf8); err != nil || string(got) != want {
			t.Errorf("%x is %q, not %q: %v", stored, got, want, err)
		}
	}
}

// TestVectors writes a number halfway between two as the server does, and the zeros that ANSI_PADDING off leaves out.
func TestVectors(t *testing.T) {
	head := "\xA9\x01\x02\x00\x00\x00\x00\x00"
	for name, c := range map[string]struct {
		stored   string
		unpadded bool
		want     string
	}{
		"a tie":             {head + "\x00\x90\x09\x41\x00\x90\x09\xC1", false, "[8.5976563e+000,-8.5976563e+000]"},
		"no last number":    {head + "\x00\x00\x80\x3F", true, "[1.0000000e+000,0.0000000e+000]"},
		"half a number":     {head + "\x00\x00\x80\x3F\x01", true, "[1.0000000e+000,1.4012985e-045]"},
		"none but its head": {head[:3], true, "[0.0000000e+000,0.0000000e+000]"},
	} {
		v, _, err := appendValue(nil, &physical{kind: typeVector, unpadded: c.unpadded}, []byte(c.stored))
		if err != nil || string(v.Bytes) != c.want {
			t.Errorf("%s: %s, not %s: %v", name, v.Bytes, c.want, err)
		}
	}
}

// TestUnreadAfterOthers keeps why a value can't be read, where others of its row were.
func TestUnreadAfterOthers(t *testing.T) {
	for _, kind := range []byte{typeXML, typeVector} {
		_, arena, err := appendValue([]byte("before"), &physical{kind: kind}, []byte("\x07\x07\x07\x07\x07\x07\x07\x07\x07"))
		if err == nil || string(arena) != "before" {
			t.Errorf("type %d: %v, and the values before it are %q", kind, err, arena)
		}
	}
}
