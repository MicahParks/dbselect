package sqlserver

import (
	"regexp"

	"github.com/MicahParks/dbselect/internal/engine"
)

// nLiteral is how this package puts a text into a statement.
func nLiteral(text string) string { return engine.NationalLiteral(text) }

var lineEnd = regexp.MustCompile(`\\([\r\n])`)

// keptLiteral is nLiteral in a default or a check. SQL Server keeps the expression with each literal's text as it reads,
// and reads that again for each row, when a backslash that ends a line is left out after all: there the literal is cut.
func keptLiteral(text string) string {
	if !lineEnd.MatchString(text) {
		return nLiteral(text)
	}
	return "(N" + lineEnd.ReplaceAllString(engine.Literal(text), `\' + N'$1`) + ")"
}
