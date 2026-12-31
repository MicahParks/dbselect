package schemadoc

import (
	"strconv"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// maxTitled is the most schemas a title names.
const maxTitled = 3

var routineKinds = map[dbselectv1.RoutineKind]string{
	dbselectv1.RoutineKind_ROUTINE_KIND_FUNCTION:  "function",
	dbselectv1.RoutineKind_ROUTINE_KIND_PROCEDURE: "procedure",
	dbselectv1.RoutineKind_ROUTINE_KIND_AGGREGATE: "aggregate",
	dbselectv1.RoutineKind_ROUTINE_KIND_WINDOW:    "window function",
}

// Heading names the schemas the document is of.
func (d *Document) Heading() string {
	names := make([]string, 0, maxTitled)
	for _, s := range d.Schemas[:min(len(d.Schemas), maxTitled)] {
		names = append(names, s.Name)
	}
	heading := strings.Join(names, ", ")
	if more := len(d.Schemas) - maxTitled; more > 0 {
		heading += ", and " + number(more) + " more"
	}
	return heading
}

// Title is the document's name in a list of others.
func (d *Document) Title() string { return d.Heading() + ": database documentation" }

// Summary is what the document holds, counted.
func (d *Document) Summary() string {
	out := d.Engine
	if len(d.Schemas) > 1 {
		out += ", " + counted(len(d.Schemas), "schema", "schemas")
	}
	return out + ": " + summary(d.counts()) + "."
}

func (d *Document) counts() [6]int {
	var counts [6]int
	for _, s := range d.Schemas {
		for i, n := range s.counts() {
			counts[i] += n
		}
	}
	return counts
}

func (s *Schema) counts() [6]int {
	return [6]int{len(s.Tables), len(s.Views), len(s.Sequences), len(s.Enums), len(s.Routines), len(s.Packages)}
}

// Summary is what the schema holds, counted.
func (s *Schema) Summary() string {
	return summary(s.counts()) + "."
}

// words are what counts holds, of one and of many.
var words = [6][2]string{{"table", "tables"}, {"view", "views"}, {"sequence", "sequences"}, {"enum type", "enum types"}, {"routine", "routines"}, {"package", "packages"}}

func summary(counts [6]int) string {
	var out []string
	for i, n := range counts {
		if n > 0 {
			out = append(out, counted(n, words[i][0], words[i][1]))
		}
	}
	switch len(out) {
	case 0:
		return "nothing"
	case 1:
		return out[0]
	}
	return strings.Join(out[:len(out)-1], ", ") + " and " + out[len(out)-1]
}

func counted(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return number(n) + " " + many
}

// number writes n with a comma between its thousands.
func number(n int) string {
	s := strconv.Itoa(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

func yes(b bool) string {
	if b {
		return "yes"
	}
	return ""
}

func nullable(c Column) string {
	if c.Nullable {
		return "yes"
	}
	return ""
}

func signature(r *dbselectv1.Routine) string {
	return r.GetName() + "(" + r.GetArguments() + ")"
}

// cached is how many values a sequence reserves, empty where it reserves none.
func cached(s *dbselectv1.SequenceDetails) string {
	if s.GetCache() == "1" || s.GetCache() == "0" {
		return ""
	}
	return s.GetCache()
}
