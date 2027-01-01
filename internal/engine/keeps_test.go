package engine

import "testing"

func TestFloat(t *testing.T) {
	tests := map[string]struct {
		text          string
		bits          int
		rounded, past bool
	}{
		"short":                           {text: "0.1", bits: 64},
		"the fewest digits":               {text: "0.30000000000000004", bits: 64},
		"another server's fewest digits":  {text: "9.999999999999999e+22", bits: 64},
		"the same float in Go":            {text: "1e+23", bits: 64},
		"every digit the float has":       {text: "0.1000000000000000055511151231257827021181583404541015625", bits: 64},
		"a whole number between two":      {text: "9007199254740993", bits: 64, rounded: true},
		"a digit more than it holds":      {text: "0.12345678901234567", bits: 64, rounded: true},
		"past the largest":                {text: "1e309", bits: 64, past: true},
		"no number":                       {text: "one and a half", bits: 64},
		"the fewest digits of a 32":       {text: "123456.79", bits: 32},
		"a whole number between two 32s":  {text: "16777217", bits: 32, rounded: true},
		"every digit a 32 has":            {text: "0.100000001490116119384765625", bits: 32},
		"a 64's fewest digits in a 32":    {text: "0.123456789", bits: 32, rounded: true},
		"zeros after the digits are none": {text: "1.50000000000000000000", bits: 64},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if rounded, past := Float(tt.text, tt.bits); rounded != tt.rounded || past != tt.past {
				t.Errorf("rounded = %t, past = %t", rounded, past)
			}
		})
	}
}
