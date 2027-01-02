package convert

import (
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine"
)

func TestMagnitude(t *testing.T) {
	for n, want := range map[string][2]int{
		"0": {0, 0}, "0.000": {0, 0}, "1": {1, 1}, "-120": {2, 3}, "0.5": {1, 0}, "0.05": {1, -1}, "1e125": {1, 126}, "1e-130": {1, -129}, "12.50e2": {3, 4}, "+007": {1, 1},
	} {
		if significant, exponent := magnitude([]byte(n)); [2]int{significant, exponent} != want {
			t.Errorf("%s has %d digits, %d before its point", n, significant, exponent)
		}
	}
}

// TestJSONLimits tells of JSON that a column of the type refuses, or keeps another value of.
func TestJSONLimits(t *testing.T) {
	maria, mysql := limits{depth: 31, pairs: true}, limits{depth: 100, pairs: true, most: 309}
	oracle := limits{depth: 1024, most: 126, digits: 38}
	nest := func(n int) string { return strings.Repeat(`{"a":[`, n/2) + strings.Repeat(`]}`, n/2) }
	for name, test := range map[string]struct {
		limits limits
		value  string
		want   Issue
	}{
		"as deep as it may be":          {mysql, nest(100), IssueNone},
		"deeper":                        {mysql, nest(102), IssueRange},
		"brackets in text":              {maria, `"\"` + strings.Repeat("[", 50) + `"`, IssueNone},
		"half a pair":                   {maria, `"\ud800"`, IssueCharacter},
		"a pair":                        {maria, `"\ud83d\ude00"`, IssueNone},
		"a zero character":              {maria, `"\u0000"`, IssueNone},
		"past a double":                 {mysql, `[1e309]`, IssueRange},
		"the greatest double":           {mysql, `[1.7976931348623157e308]`, IssueNone},
		"past Oracle's numbers":         {oracle, `{"a": 1e126}`, IssueRange},
		"Oracle's greatest":             {oracle, `{"a": 9e125}`, IssueNone},
		"more digits than Oracle keeps": {oracle, `[0.` + strings.Repeat("9", 50) + `]`, IssueRound},
	} {
		c := &Column{holds: engine.ColumnType{Kind: engine.KindJSON}, limits: test.limits}
		if got := c.json([]byte(test.value)); got != test.want {
			t.Errorf("%s: %q, want %q", name, words[got], words[test.want])
		}
	}
}
