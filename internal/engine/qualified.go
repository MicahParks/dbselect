package engine

import (
	"regexp"
	"slices"
	"strings"

	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// takesName is a function that takes the name of an object as a string.
var takesName = regexp.MustCompile(`(?i)^(nextval|currval|setval|to_reg\w+|pg_\w+|has_\w+_privilege|object_id|object_definition|objectproperty(ex)?|type_id|col_length|columnproperty|indexproperty|ident_(current|seed|incr)|sp_\w+)$`)

// beginsSQL is a string a program runs, or puts together to run.
var beginsSQL = regexp.MustCompile(`(?i)^[\s(]*(SELECT|INSERT|UPDATE|DELETE|MERGE|WITH|CREATE|ALTER|DROP|TRUNCATE|CALL|EXEC|EXECUTE|GRANT|REVOKE|COPY|ANALYZE|VACUUM|REFRESH|REINDEX|LOCK|COMMENT|BEGIN|DECLARE|EXPLAIN|REPLACE)\s`)

// requalified is text with rewrite done to each part of it that re may find a qualified name in: all but its strings.
// What a string holds is its own, https://shop.example.com/ of a schema shop, unless it names an object where it
// stands or is SQL that a program runs.
func requalified(text string, syntax sqlsplit.Syntax, re *regexp.Regexp, rewrite func(string) string) string {
	if !re.MatchString(text) {
		return text
	}
	if !strings.ContainsAny(text, `'"$`) {
		return rewrite(text)
	}
	program := slices.ContainsFunc(sqlsplit.Words(text, syntax, programWithin), func(w string) bool {
		return slices.Contains([]string{"TRIGGER", "FUNCTION", "PROCEDURE", "PROC", "PACKAGE"}, strings.ToUpper(w))
	})
	return requalifiedIn(text, syntax, rewrite, program, false)
}

// programWithin is how many words may come before what a CREATE of a program makes.
const programWithin = 8

func requalifiedIn(text string, syntax sqlsplit.Syntax, rewrite func(string) string, program, body bool) string {
	runes := []rune(text)
	var out strings.Builder
	from := 0
	tokens := sqlsplit.Tokens(text, syntax)
	for i, t := range tokens {
		if t.Kind != sqlsplit.Literal || !strings.ContainsAny(t.Text, `'"$`) {
			continue
		}
		out.WriteString(rewrite(string(runes[from:t.Offset])))
		from = t.End
		open, inside, end, doubled := unquotedString(t.Text)
		switch {
		case open[0] == '$' && program && !body, program && beginsSQL.MatchString(inside):
			single := strings.ReplaceAll(inside, doubled+doubled, doubled)
			if strings.ReplaceAll(single, doubled, doubled+doubled) != inside {
				// A backslash stands before a quote in it.
				out.WriteString(open + rewrite(inside) + end)
				continue
			}
			single = requalifiedIn(single, syntax, rewrite, program, true)
			out.WriteString(open + strings.ReplaceAll(single, doubled, doubled+doubled) + end)
		case namesObject(tokens, i):
			out.WriteString(rewrite(t.Text))
		default:
			out.WriteString(t.Text)
		}
	}
	out.WriteString(rewrite(string(runes[from:])))
	return out.String()
}

// unquotedString is what a string holds, as it is written, between what opens it and what ends it. doubled is the quote that is
// written twice in it, empty where none is.
func unquotedString(text string) (open, inside, end, doubled string) {
	at := strings.IndexAny(text, `'"$`)
	size := 1
	switch {
	case text[at] == '$':
		size = strings.Index(text[1:], "$") + 2
	case strings.ContainsAny(text[:at], "qQ"):
		size = 2
	default:
		doubled = text[at : at+1]
	}
	if len(text) < at+2*size {
		return text, "", "", ""
	}
	return text[:at+size], text[at+size : len(text)-size], text[len(text)-size:], doubled
}

// namesObject reports a string that is cast to one of PostgreSQL's types of an object's name, or that a function takes
// as one.
func namesObject(tokens []sqlsplit.Token, at int) bool {
	text := func(i int) string {
		if i < 0 || i >= len(tokens) {
			return ""
		}
		return strings.ToLower(tokens[i].Text)
	}
	for i := at + 1; i < len(tokens); {
		switch {
		case text(i) == ")":
			i++
			continue
		case text(i) == ":" && text(i+1) == ":", text(i) == "as":
			if text(i) == ":" {
				i++
			}
			i++
			if strings.HasPrefix(text(i), "reg") {
				return true
			}
			if i++; text(i-1) == "text" || text(i-1) == "varchar" {
				continue
			}
		}
		break
	}
	if strings.HasPrefix(text(at-1), "sp_") {
		return true
	}
	for i := at - 1; i >= 0; i-- {
		if tokens[i].Text == "(" && tokens[i].Depth < tokens[at].Depth {
			return i > 0 && tokens[i-1].Kind == sqlsplit.Word && takesName.MatchString(tokens[i-1].Text)
		}
	}
	return false
}
