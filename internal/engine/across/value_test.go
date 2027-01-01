package across

import (
	"math"
	"testing"
)

func TestNumberOf(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		whole bool
		want  value
		not   bool
	}{
		"12":                             {whole: true, want: integerValue(12)},
		"12.0":                           {whole: true, want: integerValue(12)},
		"12.00":                          {want: floatValue(12)},
		"10.50":                          {want: floatValue(10.5)},
		"-0.00":                          {want: floatValue(0)},
		"0.1":                            {want: floatValue(0.1)},
		"9007199254740993":               {want: integerValue(9007199254740993)},
		"-9223372036854775808":           {want: integerValue(math.MinInt64)},
		"9007199254740993.01":            {not: true},
		"18446744073709551615":           {whole: true, not: true},
		"0.1000000000000000055511151231": {not: true},
		"1E+400":                         {not: true},
		"1e-400":                         {not: true},
		"Infinity":                       {want: floatValue(math.Inf(1))},
		"NaN":                            {not: true},
		"$5":                             {not: true},
		"0x10":                           {not: true},
		"1_000":                          {not: true},
		"":                               {not: true},
	}
	for name, tt := range tests {
		got, ok := numberOf([]byte(name), tt.whole)
		if ok == tt.not || ok && (got.kind != tt.want.kind || got.n != tt.want.n) {
			t.Errorf("%q is %+v, %v", name, got, ok)
		}
	}
}

func TestCompareMoments(t *testing.T) {
	t.Parallel()
	// Each line is of one moment, and after those before it. What is no moment comes last, by its bytes.
	ordered := [][]string{
		{"-infinity"},
		{"0044-03-15 BC", "-0044-03-15", "-0044-03-15 00:00:00"},
		{"0001-12-31 BC"},
		{"0001-01-01"},
		{"2026-00-00"},
		{"2026-01-00"},
		{"2026-01-31", "2026-01-31 00:00", "2026-01-31T00:00:00", "2026-01-31 00:00:00.000000000", "2026-01-31 02:00:00+02:00", "2026-01-30 19:00:00-05", "2026-01-31 05:30:00+0530"},
		{"2026-01-31 00:00:00.000000001"},
		{"2026-01-31 23:59:59.9999999"},
		{"2026-02-01", "2026-01-31 24:00:00", "2026-01-31T23:00:00-01:00"},
		{"12026-01-31"},
		{"infinity"},
		{"-838:59:59"},
		{"00:00:00", "00:00"},
		{"23:59:59.5"},
		{"838:59:59"},
		{""},
		{"2026-01-31 25:61"},
		{"2026-13-01"},
		{"tomorrow"},
	}
	for i, as := range ordered {
		for _, a := range as {
			for j, bs := range ordered {
				for _, b := range bs {
					want := 0
					switch {
					case i < j:
						want = -1
					case i > j:
						want = 1
					}
					if got := compareMoments(a, b); got != want {
						t.Errorf("%q and %q compare as %d, want %d", a, b, got, want)
					}
				}
			}
		}
	}
}

func TestCompareUUIDs(t *testing.T) {
	t.Parallel()
	const one = "00112233-4455-6677-8899-aabbccddeeff"
	for _, same := range []string{"00112233445566778899AABBCCDDEEFF", "{00112233-4455-6677-8899-AABBCCDDEEFF}"} {
		if compareUUIDs(one, same) != 0 || compareUUIDs(same, one) != 0 {
			t.Errorf("%q is not %q", same, one)
		}
	}
	for _, more := range []string{"00112233-4455-6677-8899-aabbccddef00", "", "0011", "00112233x4455-6677-8899-aabbccddeeff", one + " "} {
		if compareUUIDs(one, more) != -1 || compareUUIDs(more, one) != 1 {
			t.Errorf("%q does not come after %q", more, one)
		}
	}
}
