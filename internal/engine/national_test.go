package engine

import "testing"

func TestNationalLiteral(t *testing.T) {
	for text, want := range map[string]string{
		"it's":           "N'it''s'",
		`C:\a`:           `N'C:\a'`,
		"a\\\nb":         "N'a\\\\\n\nb'",
		"a\\\r\nb":       "N'a\\\\\r\n\r\nb'",
		"a\\\rb":         "N'a\\\\\rb'",
		"a\\\r\r\nb":     "N'a\\\\\r\r\nb'",
		"a\\\\\n\\\n'":   "N'a\\\\\\\n\n\\\\\n\n'''",
		"a\\ \nb\nc\r\\": "N'a\\ \nb\nc\r\\'",
	} {
		if got := NationalLiteral(text); got != want {
			t.Errorf("%q is %q, not %q", text, got, want)
		}
	}
}
