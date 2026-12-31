package sortkey

import (
	"bytes"
	"math/big"
	"slices"
	"testing"
)

func TestNumber(t *testing.T) {
	ordered := []string{
		"-Infinity", "-1e400", "-12345678901234567890123456789012345678901", "-100", "-99.99", "-10", "-9", "-1.51", "-1.5", "-0.01", "-1e-400",
		"0", "1e-400", "0.001", "0.01", "0.1", "1", "1.4999999999999999999999", "1.5", "2", "9", "10", "99", "100", "1e3", "1001", "1E+30", "1e400", "Infinity", "NaN", "abc",
	}
	for i := range len(ordered) - 1 {
		if CompareNumbers(ordered[i], ordered[i+1]) >= 0 || CompareNumbers(ordered[i+1], ordered[i]) <= 0 {
			t.Errorf("%s is not before %s", ordered[i], ordered[i+1])
		}
	}
	for _, same := range [][2]string{{"1.5", "1.50"}, {"0", "-0.000"}, {"007", "7"}, {"1e2", "100"}, {"+1", "1"}, {"0.0010", "1e-3"}, {".5", "0.5"}, {"1000", "1e3"}} {
		if CompareNumbers(same[0], same[1]) != 0 {
			t.Errorf("%s is not %s", same[0], same[1])
		}
	}
}

func FuzzNumber(f *testing.F) {
	f.Add("1.5", "-20e3")
	f.Add("100", "1e2")
	f.Fuzz(func(t *testing.T, a, b string) {
		x, _, errX := big.ParseFloat(a, 10, 2000, big.ToNearestEven)
		y, _, errY := big.ParseFloat(b, 10, 2000, big.ToNearestEven)
		_, _, ex, okX := parse([]byte(a))
		_, _, ey, okY := parse([]byte(b))
		if errX != nil || errY != nil || !okX || !okY || len(a) > 300 || len(b) > 300 || max(ex, ey, -ex, -ey) > 300 {
			t.Skip()
		}
		if got := CompareNumbers(a, b); got != x.Cmp(y) {
			t.Fatalf("%q and %q compare as %d, not %d", a, b, got, x.Cmp(y))
		}
	})
}

func TestTime(t *testing.T) {
	ordered := []string{"-infinity", "4713-01-01 BC", "0044-03-15 BC", "0044-03-16 BC", "0001-01-01", "1999-12-31 23:59:59", "2026-01-01", "2026-01-01 00:00:00.5", "10000-01-01", "infinity"}
	var keys [][]byte
	for _, s := range ordered {
		keys = append(keys, Time(nil, []byte(s)))
	}
	if !slices.IsSortedFunc(keys, bytes.Compare) {
		t.Errorf("out of order: %q", keys)
	}
}

func TestText(t *testing.T) {
	ordered := []string{"", "\x00", "\x00a", "a", "a\x00", "a\x00b", "aa", "b"}
	for i := range len(ordered) - 1 {
		if bytes.Compare(Text(nil, []byte(ordered[i])), Text(nil, []byte(ordered[i+1]))) >= 0 {
			t.Errorf("%q is not before %q", ordered[i], ordered[i+1])
		}
	}
}
