package sqlite

import (
	"fmt"
	"regexp"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

const (
	autoincrement = "AUTOINCREMENT"
	deferred      = "DEFERRABLE INITIALLY DEFERRED"
)

// madeClauses are what follows a key's, a foreign key's, or a check's own words in one this package writes.
var madeClauses = regexp.MustCompile(`^(?:ON CONFLICT (?:ROLLBACK|FAIL|IGNORE|REPLACE)|` + deferred + `)$`)

func withClauses(clause, beyond string) (string, bool) {
	if beyond == autoincrement {
		return strings.TrimSuffix(clause, ")") + " " + autoincrement + ")", true
	}
	return clause + " " + beyond, madeClauses.MatchString(beyond)
}

// beyond is what a clause says that its kind, its columns, and its actions do not. What SQLite does unasked is left
// out: ON CONFLICT ABORT, and every DEFERRABLE but the one that is deferred.
func (d *definition) beyond(c *clause) string {
	tokens, err := tokenize(d.text[c.start:c.end])
	if err != nil || c.kind == checkClause {
		return ""
	}
	at := func(i int, words ...string) bool {
		for j, word := range words {
			if i+j >= len(tokens) || !tokens[i+j].is(word) {
				return false
			}
		}
		return true
	}
	var out []string
	for i := range tokens {
		switch {
		case at(i, "DESC"), at(i, autoincrement):
			out = append(out, strings.ToUpper(tokens[i].text))
		case at(i, "COLLATE") && i+1 < len(tokens):
			out = append(out, "COLLATE "+strings.ToUpper(tokens[i+1].name()))
		case at(i, "ON", "CONFLICT") && !at(i+2, "ABORT") && i+2 < len(tokens):
			out = append(out, "ON CONFLICT "+strings.ToUpper(tokens[i+2].name()))
		case at(i, "DEFERRABLE", "INITIALLY", "DEFERRED") && (i == 0 || !at(i-1, "NOT")):
			out = append(out, deferred)
		}
	}
	return strings.Join(out, " ")
}

// describe adds to a column what only its definition has.
func (d *definition) describe(column *dbselectv1.ColumnDetails) {
	var beyond []string
	for _, c := range d.clauses {
		if c.column == nil || !strings.EqualFold(c.column.name, column.GetName()) {
			continue
		}
		switch c.kind {
		case collateClause:
			if tokens, err := tokenize(d.text[c.start:c.end]); err == nil && !tokens[len(tokens)-1].is("BINARY") {
				column.SetCollation("COLLATE " + strings.ToUpper(tokens[len(tokens)-1].name()))
			}
		case notNullClause:
			if conflict := d.beyond(c); conflict != "" {
				beyond = append(beyond, "NOT NULL "+conflict)
			}
		case generatedClause:
			beyond = append(beyond, d.text[c.start:c.end])
		}
	}
	column.SetBeyond(strings.Join(beyond, " "))
}

// options are what follows a table's body.
func (d *definition) options() string {
	var out []string
	if d.withoutRowID() {
		out = append(out, "WITHOUT ROWID")
	}
	if d.strict() {
		out = append(out, "STRICT")
	}
	return strings.Join(out, ", ")
}

func tableOptions(options string) (string, error) {
	for option := range strings.SplitSeq(options, ", ") {
		if option != "WITHOUT ROWID" && option != "STRICT" {
			return "", fmt.Errorf("%q is not an option of a table's", option)
		}
	}
	return options, nil
}
