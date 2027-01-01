package bakfile

import (
	"bytes"
	"encoding/hex"
	"os"
	"strings"
	"testing"
)

type ownValue struct {
	base  string
	exact bool
	bytes []byte
	text  string
}

func ownValues(t testing.TB) []ownValue {
	t.Helper()
	b, err := os.ReadFile("testdata/own.txt")
	if err != nil {
		t.Fatal(err)
	}
	var out []ownValue
	for line := range strings.Lines(string(b)) {
		if strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Split(strings.TrimRight(line, "\n"), "\t")
		raw, err := hex.DecodeString(fields[2])
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, ownValue{fields[1], fields[0] == "2025", raw, fields[3]})
	}
	if len(out) < 100 {
		t.Fatalf("there are %d values", len(out))
	}
	return out
}

func TestOwn(t *testing.T) {
	for _, own := range ownValues(t) {
		if got, ok := AppendOwn([]byte("before "), own.base, own.bytes, own.exact); !ok || string(got) != "before "+own.text {
			t.Errorf("%s %X is %s, %v, and not %s", own.base, own.bytes, got, ok, own.text)
		}
	}
}

// TestOwnNotSure holds that what is no value of its type is not written, and leaves what was there.
func TestOwnNotSure(t *testing.T) {
	for name, c := range map[string]struct{ base, held string }{
		"another type":                 {"vector", "58"},
		"no path":                      {"hierarchyid", "01"},
		"a path that ends at a dot":    {"hierarchyid", "62"},
		"no shape":                     {"geometry", ""},
		"a shape of the third version": {"geometry", "00000000030C000000000000F03F0000000000000040"},
		"a shape cut short":            {"geometry", "00000000010C000000000000F03F00000000000000"},
		"bytes after the shape":        {"geometry", "00000000010C000000000000F03F000000000000004000"},
		"more points than bytes":       {"geometry", "000000000104FFFFFF7F"},
		"fewer points than none":       {"geometry", "000000000104FFFFFFFF"},
		"a number that is none":        {"geometry", "00000000010C000000000000F87F0000000000000040"},
		"a globe that is flat":         {"geometry", "000000000224000000000000000001000000FFFFFFFFFFFFFFFF0B"},
		"a shape within itself":        {"geometry", "00000000010400000000000000000200000000000000000000000701000000FFFFFFFF07"},
	} {
		b, err := hex.DecodeString(c.held)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got, ok := AppendOwn([]byte("before"), c.base, b, true); ok || string(got) != "before" {
			t.Errorf("%s is %s, %v", name, got, ok)
		}
	}
}

// TestOwnDeep holds that a shape of more collections than are read one in another is not written.
func TestOwnDeep(t *testing.T) {
	deep := func(n int) []byte {
		b := []byte{0, 0, 0, 0, 1, 4, 0, 0, 0, 0, 0, 0, 0, 0, byte(n), byte(n >> 8), 0, 0}
		for i := range n {
			parent, figure := uint32(i-1), uint32(0)
			if i == n-1 {
				figure = 1<<32 - 1
			}
			for _, v := range []uint32{parent, figure} {
				b = append(b, byte(v), byte(v>>8), byte(v>>16), byte(v>>24))
			}
			b = append(b, shapeKindCollection)
		}
		return b
	}
	if got, ok := AppendOwn(nil, "geometry", deep(3), true); !ok || string(got) != "GEOMETRYCOLLECTION (GEOMETRYCOLLECTION (GEOMETRYCOLLECTION EMPTY))" {
		t.Errorf("three are %s, %v", got, ok)
	}
	if _, ok := AppendOwn(nil, "geometry", deep(60000), true); ok {
		t.Error("60,000 are written")
	}
}

func FuzzOwn(f *testing.F) {
	for _, own := range ownValues(f) {
		f.Add(own.base, own.exact, own.bytes)
	}
	f.Fuzz(func(t *testing.T, base string, exact bool, b []byte) {
		before := []byte("before")
		out, ok := AppendOwn(bytes.Clone(before), base, b, exact)
		if !bytes.HasPrefix(out, before) || !ok && len(out) != len(before) {
			t.Fatalf("%q is left", out)
		}
		// A point is at least 16 bytes, and no number takes more than 24 characters.
		if len(out) > 1000+200*len(b) {
			t.Fatalf("%d bytes make %d", len(b), len(out))
		}
	})
}
