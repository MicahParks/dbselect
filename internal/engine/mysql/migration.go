package mysql

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

var (
	_ engine.OfflineDriver = Driver{}
	_ engine.Migrator      = (*offline)(nil)
	_ engine.Migrator      = (*offlineMariaDB)(nil)
)

// offline and offlineMariaDB are databases with no server: they plan, and do nothing else.
type (
	offline        struct{ *MySQL }
	offlineMariaDB struct{ *MariaDB }
)

func (offline) Close() {}

func (offlineMariaDB) Close() {}

func (Driver) Offline(_ context.Context, e dbselectv1.Engine, version string, plan *engine.Blueprint) (engine.Migrator, error) {
	db := MySQL{&DB{db: sqldb.NoServer(), plan: plan, info: engine.Info{Engine: e, ServerVersion: version}}}
	if e == dbselectv1.Engine_ENGINE_MARIADB {
		return &offlineMariaDB{&MariaDB{db}}, nil
	}
	return &offline{&db}, nil
}

func (d *DB) Blueprint() *engine.Blueprint { return d.plan }

func (d *MySQL) MigrationWords() engine.MigrationWords {
	return engine.MigrationWords{
		// The file is UTF-8, whatever character set the client takes from where it runs.
		Before: []string{"SET NAMES utf8mb4;"},
		Runs: []string{
			"The database keeps each statement as it runs: where one is refused, those before it stay, so mend it and run the file from there.",
			"Run the mysql or the mariadb client with --comments, since some versions of each leave the comments out of what they send, and out of a trigger or a routine with it.",
		},
		Statement: statement,
		Last:      true,
		Fills:     fills,
		NotKept:   d.notKept,
		Refuses: func(plan *engine.Blueprint, changes []*dbselectv1.SchemaChange) []string {
			return engine.Held(plan, changes, engine.Holding{Counting: true})
		},
		NotCompared: []string{"a view's definer", "an index's comment and visibility"},
	}
}

// fills reports a type with an empty value: a date has none that a server in its default sql_mode takes.
func fills(dataType string) bool {
	name, _, _ := strings.Cut(strings.ToLower(dataType), "(")
	return !slices.Contains([]string{"date", "datetime", "timestamp", "geometry", "point", "linestring", "polygon", "multipoint", "multilinestring", "multipolygon", "geometrycollection"}, strings.Fields(name + " ")[0])
}

var makesProgram = regexp.MustCompile(`(?i)^CREATE\s+(?:OR\s+REPLACE\s+)?(?:TRIGGER|FUNCTION|PROCEDURE)\s`)

// statement sets the terminator to one a stored program does not hold where its body has a semicolon, which the mysql
// shell would end it at.
func statement(sql string) string {
	sql = strings.TrimRight(strings.TrimSpace(sql), ";")
	if !makesProgram.MatchString(sql) {
		return engine.Terminated(sql)
	}
	sql = indented(sql)
	if !strings.Contains(sql, ";") {
		return engine.Terminated(sql)
	}
	delimiter := "$$"
	for n := 1; strings.Contains(sql, delimiter); n++ {
		delimiter = fmt.Sprintf("$%d$", n)
	}
	return "DELIMITER " + delimiter + "\n" + sql + "\n" + delimiter + "\nDELIMITER ;\n"
}

var linedDelimiter = regexp.MustCompile(`(?i)\ndelimiter`)

// indented is a program with a space before each line of its code that begins with the word delimiter, such as a
// column's name: at a line's start the client takes it for its own command.
func indented(sql string) string {
	if !linedDelimiter.MatchString(sql) {
		return sql
	}
	r := []rune(sql)
	for _, t := range slices.Backward(sqlsplit.Tokens(sql, sqlsplit.MySQL)) {
		if t.Kind == sqlsplit.Word && strings.EqualFold(t.Text, "delimiter") && t.Offset > 0 && r[t.Offset-1] == '\n' {
			r = slices.Insert(r, t.Offset, ' ')
		}
	}
	return string(r)
}

var (
	// tableOption is an option of a table's that names one thing, and is written as it stands.
	tableOption = regexp.MustCompile(`^(?:ENGINE|CHARSET|COLLATE|ROW_FORMAT|KEY_BLOCK_SIZE)=[A-Za-z0-9_]+$`)
)

// options are a table's as SHOW CREATE TABLE has them: the ones a statement repeats, and the rest.
func options(definition string) (kept, others []string) {
	_, tail, ok := strings.Cut(definition, "\n) ")
	if !ok {
		return nil, nil
	}
	tail, partitions, _ := strings.Cut(tail, "\n")
	words := attributes(strings.TrimSuffix(tail, ";"))
	for i := 0; i < len(words); i++ {
		word := words[i]
		if word == "DEFAULT" && i+1 < len(words) {
			i++
			word = words[i]
		}
		switch {
		case tableOption.MatchString(word):
			kept = append(kept, word)
		case !strings.HasPrefix(word, "COMMENT=") && !strings.HasPrefix(word, "AUTO_INCREMENT="):
			others = append(others, word)
		}
	}
	if partitions != "" {
		others = append(others, strings.Join(strings.Fields(strings.TrimSuffix(partitions, ";")), " "))
	}
	return kept, others
}

// extras are what a column's definition has that the app's own does not: a character set and a collation other than
// its table's, and an ON UPDATE, INVISIBLE, or STORED.
func extras(definition string, table []string) (collation string, out []string) {
	words := attributes(versioned.ReplaceAllString(definition, "$1"))
	is := func(i int, word string) bool { return i < len(words) && strings.EqualFold(words[i], word) }
	for i := 1; i < len(words); i++ {
		switch {
		case is(i, "unsigned"), is(i, "zerofill"), is(i, "NULL"), is(i, "AUTO_INCREMENT"):
		// MariaDB's check of a column is one of the table's constraints too.
		case is(i, "NOT") && is(i+1, "NULL"), is(i, "DEFAULT"), is(i, "COMMENT"), is(i, "CHECK"):
			i++
		case is(i, "GENERATED"):
			if slices.ContainsFunc(words[i:], func(w string) bool { return strings.EqualFold(w, "STORED") || strings.EqualFold(w, "PERSISTENT") }) {
				out = append(out, "STORED")
			}
			return collation, out
		case is(i, "CHARACTER") && is(i+1, "SET") && i+2 < len(words):
			i += 2
			// A collation the character set has unasked is left out, whatever the table's is.
			if !slices.Contains(table, "CHARSET="+words[i]) || !is(i+1, "COLLATE") {
				collation = "CHARACTER SET " + words[i]
			}
		case is(i, "COLLATE") && i+1 < len(words):
			i++
			if !slices.Contains(table, "COLLATE="+words[i]) {
				collation = strings.TrimSpace(collation + " COLLATE " + words[i])
			}
		case is(i, "ON") && is(i+1, "UPDATE") && i+2 < len(words):
			i += 2
			out = append(out, "ON UPDATE "+words[i])
		default:
			out = append(out, words[i])
		}
	}
	return collation, out
}

// beyond fills in what only the table's definition says: its options, its columns' collations and other attributes, the
// parts of a column that a key is on, and a check that is not enforced.
func beyond(r *dbselectv1.RelationDetails) {
	definition := r.GetDefinition()
	kept, others := options(definition)
	r.SetOptions(strings.Join(slices.Concat(kept, others), " "))
	for _, c := range r.GetColumns() {
		line, _ := columnDefinition(definition, c.GetName())
		collation, rest := extras(line, kept)
		c.SetCollation(collation)
		c.SetBeyond(strings.Join(rest, " "))
	}
	for _, c := range r.GetConstraints() {
		switch c.GetKind() {
		case dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK:
			for line := range strings.Lines(definition) {
				if strings.HasPrefix(line, "  CONSTRAINT "+quote(c.GetName())+" CHECK ") && strings.HasSuffix(strings.TrimRight(line, ",\n"), " /*!80016 NOT ENFORCED */") {
					c.SetBeyond(unenforced)
				}
			}
		case dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY, dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE:
			for _, i := range r.GetIndexes() {
				parts := strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(i.GetDefinition(), "PRIMARY KEY "), "UNIQUE KEY "), quote(i.GetName())+" ")
				if parts, _, _ = strings.Cut(parts, " USING "); i.GetName() == c.GetName() && partOfColumn.MatchString(parts) {
					c.SetBeyond("ON " + parts)
				}
			}
		}
	}
}

// partOfColumn matches a part of an index that is not a column alone in ascending order.
var partOfColumn = regexp.MustCompile("`(?:\\(\\d+\\)| DESC)")

const unenforced = "NOT ENFORCED"

// notEnforced is MySQL's one clause of a check's.
func notEnforced(clause, beyond string) (string, bool) {
	return strings.TrimSpace(clause + " " + unenforced), beyond == unenforced
}

// madeClauses are the attributes of a column that a new one is made with, after its type.
var madeClauses = regexp.MustCompile(`^(?i:(?:^| )(?:ON UPDATE CURRENT_TIMESTAMP(?:\(\d?\))?|INVISIBLE))+$`)

func columnClause(beyond string) (string, bool) { return beyond, madeClauses.MatchString(beyond) }

// dividedOptions are the options of a table's that a statement repeats, and the rest.
func dividedOptions(options string) (made, left string) {
	var kept, others []string
	for _, word := range attributes(options) {
		if tableOption.MatchString(word) {
			kept = append(kept, word)
		} else {
			others = append(others, word)
		}
	}
	return strings.Join(kept, " "), strings.Join(others, " ")
}

func tableOptions(options string) (string, error) {
	if _, left := dividedOptions(options); left != "" {
		return "", fmt.Errorf("%q is not an option a table is made with", left)
	}
	return options, nil
}

func (d *MySQL) notKept(plan *engine.Blueprint, changes []*dbselectv1.SchemaChange) []string {
	var out, made []string
	for _, c := range changes {
		table, then := c.GetAlterTable().GetName(), c.GetAlterTable().GetChanges()
		if c.HasCreateTable() {
			table, then = c.GetCreateTable().GetName(), c.GetCreateTable().GetThen()
		}
		for _, change := range then {
			switch {
			case change.HasSetViewQuery():
				made = append(made, "the view "+table)
			case change.HasAddTrigger(), change.HasReplaceTrigger():
				made = append(made, "a trigger on "+table)
				if said := firesLast(plan.Relation(table), change.GetReplaceTrigger()); said != "" {
					out = append(out, said)
				}
			}
		}
		switch {
		case c.HasCreateView():
			made = append(made, "the view "+c.GetCreateView().GetName())
		case c.HasCreateRoutine():
			made = append(made, "the routine "+c.GetCreateRoutine().GetName())
		case c.HasReplaceRoutine():
			made = append(made, "the routine "+c.GetReplaceRoutine().GetName())
			if !d.mariaDB() {
				out = append(out, "The routine "+c.GetReplaceRoutine().GetName()+" is dropped and made again: the grants on it go with it.")
			}
		}
	}
	if len(made) > 0 {
		slices.Sort(made)
		out = append(out, "The login that runs this file becomes the definer, with its sql_mode, of: "+strings.Join(slices.Compact(made), ", ")+".")
	}
	return out
}

// firesLast says what becomes of a replaced trigger's place among its table's: a schema as it is read does not hold it.
func firesLast(table *dbselectv1.RelationDetails, replaced *dbselectv1.TriggerReplacement) string {
	p, err := parseTrigger(replaced.GetDefinition(), sqlsplit.MySQL)
	if err != nil || p.order != "" {
		return ""
	}
	fires := p.fires(sqlsplit.MySQL)
	for _, t := range table.GetTriggers() {
		if other, err := parseTrigger(t.GetDefinition(), sqlsplit.MySQL); err == nil && t.GetName() != replaced.GetName() && other.fires(sqlsplit.MySQL) == fires {
			return "The trigger " + replaced.GetName() + " on " + table.GetName() + " fires last of its table's " + fires + " triggers from then on: write FOLLOWS or PRECEDES and another's name after its FOR EACH ROW to have it elsewhere."
		}
	}
	return ""
}

// viewOptions are what a view's definition says beside its name, its definer, and its query, where that is not what a
// view has that says nothing: its algorithm, whose rights it runs with, and its check option.
var viewOptions = regexp.MustCompile(`^(?:ALGORITHM=(MERGE|TEMPTABLE))?(?:(?:^| )SQL SECURITY (INVOKER))?(?:(?:^| )WITH (CASCADED|LOCAL) CHECK OPTION)?$`)

// viewOptionsOf reads a view's options as viewOptions has them.
func viewOptionsOf(algorithm, security, check string) string {
	var out []string
	if algorithm == "MERGE" || algorithm == "TEMPTABLE" {
		out = append(out, "ALGORITHM="+algorithm)
	}
	if security == "INVOKER" {
		out = append(out, "SQL SECURITY INVOKER")
	}
	if check == "CASCADED" || check == "LOCAL" {
		out = append(out, "WITH "+check+" CHECK OPTION")
	}
	return strings.Join(out, " ")
}

// viewStatement makes a view with its options.
func viewStatement(create, options, definer, view, query string) (string, error) {
	has := viewOptions.FindStringSubmatch(options)
	if has == nil {
		return "", fmt.Errorf("%q are not a view's options", options)
	}
	if has[1] != "" {
		create += "ALGORITHM = " + has[1] + " "
	}
	create += definer
	if has[2] != "" {
		create += "SQL SECURITY INVOKER "
	}
	statement := create + "VIEW " + view + " AS\n" + strings.TrimRight(strings.TrimSpace(query), ";")
	if has[3] != "" {
		statement += "\nWITH " + has[3] + " CHECK OPTION"
	}
	return statement, nil
}

// versioned is an attribute SHOW CREATE TABLE writes for the servers that know it.
var versioned = regexp.MustCompile(`/\*M?!\d+ ([A-Za-z0-9_ =]+?) ?\*/`)

// oneColumn is an error for a column's definition that says more than one column's: a file's may.
func oneColumn(definition string) error {
	definition = versioned.ReplaceAllString(definition, "")
	if err := engine.Closed(definition, sqlsplit.MySQL); err != nil {
		return err
	}
	if slices.ContainsFunc(sqlsplit.Tokens(definition, sqlsplit.MySQL), func(t sqlsplit.Token) bool { return t.Depth == 0 && t.Text == "," }) {
		return errors.New("a comma ends it")
	}
	return nil
}
