package engine

import "regexp"

// continued is where a line of SQL Server's literals goes on: it leaves the backslash out, and the line break after it
// unless that is a carriage return alone.
var continued = regexp.MustCompile(`\\(?:(\r?\n)|\r)`)

// NationalLiteral renders text as a Unicode string literal of SQL Server's, which stores all of it: each backslash that
// ends a line is written twice, and so is its line break, and SQL Server leaves the second out with the first.
func NationalLiteral(text string) string {
	return "N" + continued.ReplaceAllString(Literal(text), `\$0$1`)
}
