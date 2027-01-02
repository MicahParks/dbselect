package datacompare

import (
	"testing"

	"github.com/MicahParks/dbselect/internal/engine"
)

// TestGreatestFloat writes the greatest float of 32 bits by the digits of a double, which MySQL takes: its shortest
// text, 3.4028235e+38, is past it.
func TestGreatestFloat(t *testing.T) {
	single, double := engine.DataType{Kind: engine.KindFloat, Bits: 32}, engine.DataType{Kind: engine.KindFloat, Bits: 64}
	for name, test := range map[string]struct {
		from        engine.DataType
		value, want string
	}{
		"the greatest":       {single, "3.4028235e+38", "3.4028234663852886e+38"},
		"the least":          {single, "-3.4028235e+38", "-3.4028234663852886e+38"},
		"as a double has it": {double, "3.4028234663852886e+38", "3.4028234663852886e+38"},
		"one below it":       {single, "3.4028233e+38", "3.4028233e+38"},
		"an infinity":        {single, "Infinity", "Infinity"},
		"past it":            {double, "1e+300", "1e+300"},
	} {
		if got := string(ValuesOf(test.from, single).Written([]byte(test.value))); got != test.want {
			t.Errorf("%s: %s is written as %s", name, test.value, got)
		}
	}
}

// TestInfiniteNumbers takes an infinity for the same however a database writes it.
func TestInfiniteNumbers(t *testing.T) {
	number := engine.DataType{Kind: engine.KindNumber, Scale: engine.AnyScale}
	p := pairOf(engine.DataType{Kind: engine.KindNumber, Scale: engine.AnyScale, Bits: 64}, number)
	var a, b []byte
	for pair, want := range map[[2]string]bool{
		{"Inf", "Infinity"}: true, {"-Inf", "-Infinity"}: true, {"Inf", "-Infinity"}: false, {"Inf", "1"}: false, {"NaN", "NaN"}: true, {"NaN", "Infinity"}: false,
	} {
		if same, _ := p.same([]byte(pair[0]), []byte(pair[1]), &a, &b); same != want {
			t.Errorf("%s and %s are the same: %v", pair[0], pair[1], same)
		}
	}
}
