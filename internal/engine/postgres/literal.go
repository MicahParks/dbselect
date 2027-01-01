package postgres

import (
	"strings"

	"github.com/MicahParks/dbselect/internal/engine"
)

// literal is a string that a session reads alike whatever its standard_conforming_strings: one with a backslash says
// that it holds escapes.
func literal(text string) string {
	if !strings.Contains(text, `\`) {
		return engine.Literal(text)
	}
	return "E" + engine.Literal(strings.ReplaceAll(text, `\`, `\\`))
}
