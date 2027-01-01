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
		Runs: []string{
			"The database keeps each statement as it runs: where one is refused, those before it stay, so mend it and run the file from there.",
			"In the mysql shell, run it with --default-character-set=utf8mb4.",
		},
		Statement: statement,
		Last:      true,
		Fills:     fills,
		NotKept:   d.notKept,
		NotCompared: []string{
			"a table's storage engine, character set, collation, and partitions", "a column's character set, collation, ON UPDATE, and visibility",
			"a view's algorithm, SQL SECURITY, and check option",
		},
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
	if !makesProgram.MatchString(sql) || !strings.Contains(sql, ";") {
		return engine.Terminated(sql)
	}
	delimiter := "$$"
	for n := 1; strings.Contains(sql, delimiter); n++ {
		delimiter = fmt.Sprintf("$%d$", n)
	}
	return "DELIMITER " + delimiter + "\n" + sql + "\n" + delimiter + "\nDELIMITER ;\n"
}

var (
	// tableOption is an option of a table's that names one thing, and is written as it stands.
	tableOption = regexp.MustCompile(`^(?:ENGINE|CHARSET|COLLATE|ROW_FORMAT|KEY_BLOCK_SIZE)=[A-Za-z0-9_]+$`)
	// viewHead is what a view's definition says before its query.
	viewHead = regexp.MustCompile(`^CREATE (?:ALGORITHM=(UNDEFINED|MERGE|TEMPTABLE) )?(?:SQL SECURITY (DEFINER|INVOKER) )?VIEW `)
	viewTail = regexp.MustCompile(` WITH (CASCADED|LOCAL) CHECK OPTION;?$`)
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
// its table's, an ON UPDATE, INVISIBLE.
func extras(definition string, table []string) []string {
	words := attributes(definition)
	is := func(i int, word string) bool { return i < len(words) && strings.EqualFold(words[i], word) }
	var out []string
	for i := 1; i < len(words); i++ {
		switch {
		case is(i, "unsigned"), is(i, "zerofill"), is(i, "NULL"), is(i, "AUTO_INCREMENT"):
		case is(i, "NOT") && is(i+1, "NULL"), is(i, "DEFAULT"), is(i, "COMMENT"):
			i++
		case is(i, "GENERATED"):
			return out
		case is(i, "CHARACTER") && is(i+1, "SET") && i+2 < len(words):
			i += 2
			if !slices.Contains(table, "CHARSET="+words[i]) {
				out = append(out, "CHARACTER SET "+words[i])
			}
		case is(i, "COLLATE") && i+1 < len(words):
			i++
			if !slices.Contains(table, "COLLATE="+words[i]) {
				out = append(out, "COLLATE "+words[i])
			}
		case is(i, "ON") && is(i+1, "UPDATE") && i+2 < len(words):
			i += 2
			out = append(out, "ON UPDATE "+words[i])
		default:
			out = append(out, words[i])
		}
	}
	return out
}

func (d *MySQL) notKept(plan *engine.Blueprint, changes []*dbselectv1.SchemaChange) []string {
	var out, made []string
	column := func(table, name, line string, options []string) {
		if has := extras(line, options); len(has) > 0 {
			out = append(out, "The column "+name+" of "+table+" is made without what it had beyond its type and its default: "+strings.Join(has, " ")+".")
		}
	}
	for _, c := range changes {
		table, then := c.GetAlterTable().GetName(), c.GetAlterTable().GetChanges()
		if c.HasCreateTable() {
			table, then = c.GetCreateTable().GetName(), c.GetCreateTable().GetThen()
			definition := plan.Source(table).GetDefinition()
			kept, others := options(definition)
			if len(others) > 0 {
				out = append(out, "The table "+table+" is made without: "+strings.Join(others, " ")+".")
			}
			for _, spec := range c.GetCreateTable().GetTable().GetColumns() {
				line, _ := columnDefinition(definition, spec.GetName())
				column(table, spec.GetName(), line, kept)
			}
		}
		for _, change := range then {
			switch {
			case change.HasAddColumn():
				line, _ := columnDefinition(plan.Source(table).GetDefinition(), change.GetAddColumn().GetName())
				kept, _ := options(plan.Relation(table).GetDefinition())
				column(table, change.GetAddColumn().GetName(), line, kept)
			case change.HasSetViewQuery():
				made = append(made, "the view "+table)
			case change.HasAddTrigger(), change.HasReplaceTrigger():
				made = append(made, "a trigger on "+table)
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

// viewStatement makes a view as the schema the changes come from has it, but for its definer.
func (d *DB) viewStatement(create, schema, name, query string) string {
	definition := d.plan.Source(name).GetDefinition()
	head := viewHead.FindStringSubmatch(definition)
	if head != nil {
		if head[1] != "" {
			create += "ALGORITHM = " + head[1] + " "
		}
		if head[2] != "" {
			create += "SQL SECURITY " + head[2] + " "
		}
	}
	statement := create + "VIEW " + quote(schema, name) + " AS\n" + strings.TrimRight(strings.TrimSpace(query), ";")
	if tail := viewTail.FindStringSubmatch(definition); tail != nil {
		statement += "\nWITH " + tail[1] + " CHECK OPTION"
	}
	return statement
}

// versioned is an attribute SHOW CREATE TABLE writes for the servers that know it.
var versioned = regexp.MustCompile(`/\*M?!\d+ [A-Za-z0-9_ =]+\*/`)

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
