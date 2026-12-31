package csvfile

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
)

func said(s *string) string {
	if s == nil {
		return "none"
	}
	return *s
}

func TestSummarize(t *testing.T) {
	data := "id,price,name,note,far\n" +
		"9,1.50,Zoë,,1.5e+300\n" +
		"-10,0.1,ann,\"\",2\n" +
		"900719925474099300,0.2,Bob,,1\n" +
		"900719925474099300,,Bob,\"\",\n"
	tests := map[string]struct {
		column int
		want   string
	}{
		"integers":             {0, "4 rows, 0 null, 0 empty, 3 distinct, -10 to 900719925474099300, sum 1801439850948198599 false"},
		"decimals":             {1, "4 rows, 1 null, 0 empty, 3 distinct, 0.1 to 1.50, sum 1.80 false"},
		"text":                 {2, "4 rows, 0 null, 0 empty, 3 distinct, Bob to ann, sum none false"},
		"nothing":              {3, "4 rows, 2 null, 2 empty, 0 distinct, none to none, sum none false"},
		"one with an exponent": {4, "4 rows, 1 null, 0 empty, 3 distinct, 1 to 1.5e+300, sum 1.5e+300 true"},
		"past the last":        {5, "4 rows, 4 null, 0 empty, 0 distinct, none to none, sum none false"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			s, err := open(t, []byte(data), Options{}).Summarize(t.Context(), tt.column)
			got := fmt.Sprintf("%d rows, %d null, %d empty, %d distinct, %s to %s, sum %s %v", s.Rows, s.Null, s.Empty, s.Distinct, said(s.Least), said(s.Greatest), said(s.Sum), s.Rounded)
			if err != nil || got != tt.want {
				t.Errorf("%s, %v; want %s", got, err, tt.want)
			}
		})
	}
}

// TestSummarizeParts sums past 64 bits, over many segments.
func TestSummarizeParts(t *testing.T) {
	var data strings.Builder
	data.WriteString("n,v\n")
	rng := rand.New(rand.NewPCG(7, 8))
	const rows = 200_000
	cents := int64(0)
	for range rows {
		c := rng.Int64N(2_000_00) - 1_000_00
		cents += c
		sign := ""
		if c < 0 {
			sign, c = "-", -c
		}
		fmt.Fprintf(&data, "999999999999999999,%s%d.%02d\n", sign, c/100, c%100)
	}
	f := open(t, []byte(data.String()), Options{})
	s, err := f.Summarize(t.Context(), 0)
	if want := "199999999999999999800000"; err != nil || said(s.Sum) != want || s.Distinct != 1 {
		t.Errorf("the sum is %s of %d values, %v; want %s", said(s.Sum), s.Distinct, err, want)
	}
	sign, c := "", cents
	if c < 0 {
		sign, c = "-", -c
	}
	s, err = f.Summarize(t.Context(), 1)
	if want := fmt.Sprintf("%s%d.%02d", sign, c/100, c%100); err != nil || said(s.Sum) != want {
		t.Errorf("the sum is %s, %v; want %s", said(s.Sum), err, want)
	}
}
