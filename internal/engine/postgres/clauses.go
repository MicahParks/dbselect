package postgres

import (
	"regexp"
	"slices"
	"strings"
)

var (
	// clauses are what a key's, a foreign key's, and a check's definition may say beyond its columns and its condition.
	clauses = regexp.MustCompile(`NULLS NOT DISTINCT|WITHOUT OVERLAPS|PERIOD|MATCH (?:FULL|PARTIAL)|ON DELETE SET (?:NULL|DEFAULT) \([^()]*\)|DEFERRABLE|INITIALLY DEFERRED|NO INHERIT|NOT VALID|NOT ENFORCED`)
	// madeClauses are those the app writes, and an index's storage options.
	madeClauses = regexp.MustCompile(`^(?:(?:^| )(?:NULLS NOT DISTINCT|WITHOUT OVERLAPS|PERIOD|MATCH FULL|DEFERRABLE|INITIALLY DEFERRED|NO INHERIT|NOT VALID|NOT ENFORCED|WITH \([a-z_]+=[\w'.]+(?:, [a-z_]+=[\w'.]+)*\)))+$`)
	quotes      = regexp.MustCompile(`"(?:[^"]|"")*"|'(?:[^']|'')*'`)
	lastColumn  = regexp.MustCompile(`([^(, ]+)\)`)
	actions     = regexp.MustCompile(` ON (?:DELETE|UPDATE) |$`)
	// settings are an identity column's sequence's.
	settings = regexp.MustCompile(`^\((?: ?(?:(?:START WITH|INCREMENT BY|MINVALUE|MAXVALUE|CACHE) -?\d+|CYCLE))+\)$`)
	// storage are a table's options as its catalog lists them.
	storage = regexp.MustCompile(`^[a-z_][a-z_.]*=[\w.+-]+(?:, [a-z_][a-z_.]*=[\w.+-]+)*$`)
)

// masked is text with its quotes' content blanked, each character where it was.
func masked(text string) string {
	return quotes.ReplaceAllStringFunc(text, func(quoted string) string { return strings.Repeat("_", len(quoted)) })
}

// clausesOf are a constraint's clauses that only its definition says.
func clausesOf(definition string) string {
	if strings.HasPrefix(definition, "CHECK") {
		_, rest := divideCheck(definition)
		return rest
	}
	var out []string
	for _, at := range clauses.FindAllStringIndex(masked(definition), -1) {
		// A foreign key's PERIOD is in both its lists.
		if clause := definition[at[0]:at[1]]; !slices.Contains(out, clause) {
			out = append(out, clause)
		}
	}
	return strings.Join(out, " ")
}

// withClauses puts each clause where the constraint takes it: NULLS NOT DISTINCT after UNIQUE, WITHOUT OVERLAPS after a
// key's last column, PERIOD before each last one of a foreign key, MATCH FULL after those it references, and the rest last. An index takes them all after its columns.
func withClauses(clause, beyond string) (string, bool) {
	if !madeClauses.MatchString(beyond) {
		return "", false
	}
	const distinct, full = "NULLS NOT DISTINCT", "MATCH FULL"
	if rest, ok := strings.CutPrefix(clause, "UNIQUE "); ok && strings.Contains(beyond, distinct) {
		clause, beyond = "UNIQUE "+distinct+" "+rest, strings.Replace(beyond, distinct, "", 1)
	}
	if clause != "" && strings.Contains(beyond, full) {
		at := actions.FindStringIndex(masked(clause))[0]
		clause, beyond = clause[:at]+" "+full+clause[at:], strings.Replace(beyond, full, "", 1)
	}
	const overlaps, period = "WITHOUT OVERLAPS", "PERIOD"
	if clause != "" && strings.Contains(beyond, overlaps) {
		at := strings.IndexByte(masked(clause), ')')
		clause, beyond = clause[:at]+" "+overlaps+clause[at:], strings.Replace(beyond, overlaps, "", 1)
	}
	if clause != "" && strings.Contains(beyond, period) {
		for _, at := range slices.Backward(lastColumn.FindAllStringSubmatchIndex(masked(clause), 2)) {
			clause = clause[:at[2]] + period + " " + clause[at[2]:]
		}
		beyond = strings.Replace(beyond, period, "", 1)
	}
	return strings.TrimSpace(clause + " " + strings.Join(strings.Fields(beyond), " ")), true
}

func columnClause(beyond string) (string, bool) { return beyond, settings.MatchString(beyond) }

// dividedOptions are a table's options where a statement takes them as the catalog lists them.
func dividedOptions(options string) (made, left string) {
	if storage.MatchString(options) {
		return options, ""
	}
	return "", options
}
