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
