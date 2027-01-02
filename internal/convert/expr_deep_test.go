package convert

import (
	"strings"
	"testing"
)

// A dump may hold an expression nested as deep as a statement is long, and a stack that overflows ends the app.
func TestParseDeep(t *testing.T) {
	for name, of := range map[string]string{"parentheses": "(", "NOTs": "NOT ", "signs": "- ", "calls": "coalesce(", "a sum": "1+"} {
		if e := parse(strings.Repeat(of, 4<<20/len(of)*3)+"1", nil, false); e != nil {
			t.Errorf("%s were read", name)
		}
	}
	for _, of := range []string{"NOT ", "- ", "1+"} {
		if e := parse(strings.Repeat(of, mostLexemes/2-1)+"1", nil, false); e == nil || e.constant() {
			t.Errorf("as many %sas are read were not", of)
		}
	}
	if parse(strings.Repeat("(", 50)+"1"+strings.Repeat(")", 50), nil, false) == nil {
		t.Error("50 parentheses were not read")
	}
}
