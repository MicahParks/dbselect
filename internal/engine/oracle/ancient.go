package oracle

import (
	"strings"

	"github.com/MicahParks/dbselect/internal/engine"
)

// ancient is a column of dates without a zone. The session's own formats read no year before Christ: one with the sign
// would write a space before every other year.
func ancient(declared string) (engine.Loose, bool) {
	from, whole := "", ""
	switch {
	case declared == "DATE":
		from, whole = "TO_DATE(%, "+dateFormat+")", "TO_DATE("
	case strings.HasPrefix(declared, "TIMESTAMP") && !strings.HasSuffix(declared, "TIME ZONE"):
		from, whole = "TO_TIMESTAMP(%, 'SYYYY-MM-DD HH24:MI:SSXFF')", "TO_TIMESTAMP("
	default:
		return engine.Loose{}, false
	}
	signed := func(param, text string) (string, bool) {
		if !strings.HasPrefix(strings.TrimSpace(text), "-") {
			return param, false
		}
		return strings.Replace(from, "%", param, 1), true
	}
	return engine.Loose{
		Whole: func(param string) string { return whole + param + ")" },
		Value: func(param, text string) string {
			value, _ := signed(param, text)
			return value
		},
		Equal: func(column, param, text string) string {
			if value, ok := signed(param, text); ok {
				return column + " = " + value
			}
			return ""
		},
	}, true
}
