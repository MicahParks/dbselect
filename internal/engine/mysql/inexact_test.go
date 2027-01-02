package mysql

import "testing"

func TestSurely(t *testing.T) {
	for text, want := range map[string]string{
		`{"a": "base64:type252:AP8="}`: "the JSON's bytes become text",
		`[1.50]`:                       "the JSON's DECIMALs become DOUBLEs",
		`{"a": 10.20, "b": "base64:type15:YQ=="}`: "the JSON's bytes become text, and its DECIMALs become DOUBLEs",
		`1.10`: "the JSON's DECIMALs become DOUBLEs",
		`{"a": 1.0, "b": 1.05, "c": 100, "d": 0.0}`: "",
		`{"a": "[1.50]", "b": "it's \" 2.50"}`:      "",
		`{"a": "base64:AP8=", "b": "2026-01-02"}`:   "",
	} {
		if got := surely([]byte(text)); got != want {
			t.Errorf("%s: %q, and not %q", text, got, want)
		}
	}
}

func TestTypedJSON(t *testing.T) {
	for text, want := range map[string]bool{
		`{"a": "2026-01-02"}`: true, `["2026-01-02 03:04:05.000000"]`: true, `"-10:20:30.000000"`: true, `"838:59:59.000000"`: true, `[1.5]`: true, `{"a": "base64:type252:AP8="}`: true,
		`{"a": "2026-01-02T03:04:05Z"}`: false, `{"a": 5, "b": "x"}`: false, `["10:20:30"]`: false,
	} {
		if got := typedJSON.MatchString(text); got != want {
			t.Errorf("%s: %v", text, got)
		}
	}
}
