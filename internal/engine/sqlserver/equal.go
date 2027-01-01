package sqlserver

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/MicahParks/dbselect/internal/engine"
)

// clrParam reads a type of the server's own .NET from the text a result shows it as, \x and the hex of its bytes, or
// from the text the type writes itself as.
func clrParam(typeName, param string) string {
	return "CASE WHEN LEFT(" + param + `, 2) = '\x' THEN CONVERT(` + typeName + ", CONVERT(VARBINARY(MAX), SUBSTRING(" + param + ", 3, LEN(" + param + ")), 2)) ELSE CONVERT(" + typeName + ", " + param + ") END"
}

// looseOf are the columns of a type that SQL Server has no equality for, and of sql_variant, whose value equals text
// only where it is text itself.
func looseOf(types map[string]columnType) map[string]engine.Loose {
	out := map[string]engine.Loose{}
	for name, t := range types {
		switch t.name {
		case "text", "ntext", "xml", "json", "vector":
			out[name] = engine.Loose{Equal: func(column, param, _ string) string { return "CONVERT(NVARCHAR(MAX), " + column + ") = " + param }}
		case "image":
			out[name] = engine.Loose{Equal: func(column, param, _ string) string { return "CONVERT(VARBINARY(MAX), " + column + ") = " + param }}
		case "geometry", "geography":
			out[name] = engine.Loose{Equal: func(column, param, _ string) string {
				return "CONVERT(VARBINARY(MAX), " + column + ") = CONVERT(VARBINARY(MAX), " + param + ")"
			}}
		case sqlVariant:
			out[name] = engine.Loose{Equal: variantEqual}
		}
	}
	return out
}

var (
	shownMoment = regexp.MustCompile(`^\d{4}-\d\d-\d\d`)
	shownTime   = regexp.MustCompile(`^\d\d:\d\d:\d\d`)
)

// variantEqual compares a sql_variant with what text is as each type that shows a value so.
func variantEqual(expr, param, text string) string {
	conds := []string{expr + " = " + param}
	as := func(types ...string) {
		for _, t := range types {
			conds = append(conds, expr+" = TRY_CONVERT("+fmt.Sprintf(t, param)+")")
		}
	}
	switch {
	case strings.HasPrefix(text, `\x`):
		as("VARBINARY(8000), SUBSTRING(%s, 3, 4000), 2")
	case engine.Numeral(text):
		_, fraction, _ := strings.Cut(text, ".")
		as(fmt.Sprintf("DECIMAL(38, %d), %%s", min(len(fraction), 38)), "FLOAT, %s", "REAL, %s")
	case shownMoment.MatchString(text):
		as("DATETIMEOFFSET, %s, 121", "DATETIME, %s, 121")
	case shownTime.MatchString(text):
		as("TIME, %s")
	case len(text) == uuidLength:
		as("UNIQUEIDENTIFIER, %s")
	}
	return "(" + strings.Join(conds, " OR ") + ")"
}
