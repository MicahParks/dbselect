package mysql

import (
	"strings"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// A server writes a definition's strings with a backslash that escapes, whatever its sql_mode, and a session in
// NO_BACKSLASH_ESCAPES reads that backslash as itself. shown is a definition as the server's own sessions read it, and
// declared is a session's text as the server writes one.
func (d *DB) shown(definition string) string {
	if !d.itself || !strings.Contains(definition, `\`) {
		return definition
	}
	return inStrings(definition, closing, printed.Replace)
}

func (d *DB) declared(text string) string {
	if !d.itself || !strings.Contains(text, `\`) {
		return text
	}
	end := func(text string, i int) int {
		for j := i + 1; j < len(text); j++ {
			if text[j] == text[i] {
				return j
			}
		}
		return len(text) - 1
	}
	return inStrings(text, end, func(s string) string { return strings.ReplaceAll(s, `\`, `\\`) })
}

var _ engine.Printer = (*DB)(nil)

// Printed and reread turn the texts of a schema that Relation shows, and back.
func (d *DB) Printed(s *engine.SchemaSnapshot) { d.inTexts(s, d.declared) }

func (d *DB) reread(s *engine.SchemaSnapshot) { d.inTexts(s, d.shown) }

func (d *DB) inTexts(s *engine.SchemaSnapshot, fn func(string) string) {
	if !d.itself {
		return
	}
	for i, r := range s.Relations {
		// The schema's readers may share it.
		r = proto.CloneOf(r)
		s.Relations[i] = r
		for _, c := range r.GetColumns() {
			c.SetDataType(fn(c.GetDataType()))
			if c.HasDefaultValue() {
				c.SetDefaultValue(fn(c.GetDefaultValue()))
			}
			if c.HasGenerated() {
				c.SetGenerated(fn(c.GetGenerated()))
			}
		}
		for _, c := range r.GetConstraints() {
			if c.GetKind() == dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK {
				c.SetCheck(fn(c.GetCheck()))
				c.SetDefinition(fn(c.GetDefinition()))
			}
		}
	}
}

// inStrings is text with fn of each of its strings, whose ends end finds.
func inStrings(text string, end func(text string, i int) int, fn func(string) string) string {
	var out strings.Builder
	from := 0
	for i := 0; i < len(text); i++ {
		if c := text[i]; c != '\'' && c != '"' && c != '`' {
			continue
		}
		last := end(text, i)
		if text[i] != '`' {
			out.WriteString(text[from:i] + fn(text[i:last+1]))
			from = last + 1
		}
		i = last
	}
	return out.String() + text[from:]
}
