package oracle

import (
	"cmp"
	"context"
	"regexp"
	"strconv"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

var (
	_ engine.OfflineDriver = Driver{}
	_ engine.Migrator      = (*offline)(nil)
)

// offline is an Oracle database with no server: it plans, and does nothing else.
type offline struct{ *DB }

func (offline) Close() {}

func (Driver) Offline(_ context.Context, e dbselectv1.Engine, version string, plan *engine.Blueprint) (engine.Migrator, error) {
	db := &DB{db: sqldb.NoServer(), plan: plan, info: engine.Info{Engine: e, ServerVersion: version}}
	db.major, _ = strconv.Atoi(engine.VersionNumbers(version, 1))
	return &offline{db}, nil
}

func (d *DB) Blueprint() *engine.Blueprint { return d.plan }

func (*DB) MigrationWords() engine.MigrationWords {
	return engine.MigrationWords{
		Statement: func(sql string) string {
			// A PL/SQL unit's semicolons are its own, and a slash on a line of its own ends it.
			if blocks, err := sqlsplit.Split(sql+";\nSELECT 1 FROM dual", sqlsplit.Oracle); err == nil && len(blocks) == 1 {
				return strings.TrimSpace(sql) + "\n/\n"
			}
			return engine.Terminated(sql)
		},
		Runs: []string{
			"The database keeps each statement as it runs: where one is refused, those before it stay, so mend it and run the file from there.",
			"In SQL*Plus and SQLcl, run SET DEFINE OFF, SET SQLBLANKLINES ON, and WHENEVER SQLERROR EXIT first: they read an ampersand as a variable, end a statement at an empty line, and go on after an error. SQL*Plus reads this, which is UTF-8, by NLS_LANG: set it to .AL32UTF8.",
		},
		Last:    true,
		Names:   engine.GivenName,
		NotKept: notKept,
		Refuses: refuses,
		NotCompared: []string{
			"an invisible column", "a column's collation, and its DEFAULT ON NULL", "a table's partitions, and whether it is temporary or an index",
			"whether a key is deferrable, or disabled",
		},
	}
}

// attributes is what DBMS_METADATA says of a column that the app does not make it with.
var attributes = regexp.MustCompile(` (COLLATE "[^"]+"|DEFAULT ON NULL(?: FOR INSERT(?: AND UPDATE| ONLY)?)?)(?: |,|$)`)

// hidden begins a column's line of a table's definition whose column no query shows unless it is named.
var hidden = regexp.MustCompile(`(?m)^[(\t ]*("[^"\n]+") [^\n]* INVISIBLE\b`)

// columnLine is a column's line of a table's definition.
func columnLine(definition, column string) string {
	for line := range strings.Lines(definition) {
		if line = strings.TrimLeft(strings.TrimSpace(line), "(\t "); strings.HasPrefix(line, quote(column)+" ") {
			return line
		}
	}
	return ""
}

// tail is what a table's definition says after its columns and keys, on one line.
func tail(definition string) string {
	_, tail, _ := strings.Cut(definition, "\n   )")
	tail = strings.Join(strings.Fields(strings.TrimSuffix(strings.TrimSpace(tail), ";")), " ")
	if strings.Contains(definition, "CREATE GLOBAL TEMPORARY") {
		tail = strings.TrimSpace("GLOBAL TEMPORARY " + tail)
	}
	if r := []rune(tail); len(r) > 200 {
		tail = string(r[:200]) + "…"
	}
	return tail
}

func notKept(plan *engine.Blueprint, changes []*dbselectv1.SchemaChange) []string {
	var out []string
	column := func(table, name string) {
		var has []string
		for _, found := range attributes.FindAllStringSubmatch(columnLine(plan.Source(table).GetDefinition(), name), -1) {
			has = append(has, found[1])
		}
		if len(has) > 0 {
			out = append(out, "The column "+name+" of "+table+" is made without what it had beyond its type and its default: "+strings.Join(has, " ")+".")
		}
	}
	for _, c := range changes {
		if c.HasCreateTable() {
			table := c.GetCreateTable().GetName()
			if has := tail(plan.Source(table).GetDefinition()); has != "" {
				out = append(out, "The table "+table+" is made without: "+has+".")
			}
			for _, found := range hidden.FindAllStringSubmatch(plan.Source(table).GetDefinition(), -1) {
				out = append(out, "The table "+table+" is made without its invisible column "+found[1]+", which is not read.")
			}
			for _, spec := range c.GetCreateTable().GetTable().GetColumns() {
				column(table, spec.GetName())
			}
		}
		for _, change := range c.GetAlterTable().GetChanges() {
			if change.HasAddColumn() {
				column(c.GetAlterTable().GetName(), change.GetAddColumn().GetName())
			}
		}
	}
	return out
}

func refuses(_ *engine.Blueprint, changes []*dbselectv1.SchemaChange) []string {
	var out []string
	for _, c := range changes {
		for _, change := range c.GetAlterTable().GetChanges() {
			if alter := change.GetAlterColumn(); alter.HasDataType() {
				out = append(out, "Making the column "+alter.GetName()+" of "+c.GetAlterTable().GetName()+" "+alter.GetDataType()+" is refused while a row has a value there, where that is another kind of type, or fewer digits.")
			}
		}
	}
	return out
}

// plannedColumn is alteredColumn where no server is read.
func (d *DB) plannedColumn(table, column string) (alteredColumn, bool) {
	c := engine.ColumnOf(d.plan.Relation(table), column)
	if c == nil {
		return alteredColumn{}, false
	}
	out := alteredColumn{nullable: c.GetNullable(), defaultValue: c.GetDefaultValue()}
	line := columnLine(d.plan.Relation(table).GetDefinition(), column)
	switch {
	case !strings.Contains(line, " DEFAULT ON NULL ") || c.GetIdentity() != "":
	case strings.Contains(line, " DEFAULT ON NULL FOR INSERT AND UPDATE "):
		out.onNull = "DEFAULT ON NULL FOR INSERT AND UPDATE "
	default:
		out.onNull = "DEFAULT ON NULL "
	}
	return out, true
}

// plannedView makes a view with the names its columns have, which its query need not give them.
func (d *DB) plannedView(create, schema, name, query string) string {
	columns := ""
	if r := d.plan.Source(name); len(r.GetColumns()) > 0 {
		names := make([]string, len(r.GetColumns()))
		for i, c := range r.GetColumns() {
			names[i] = c.GetName()
		}
		columns = " (" + dialect.Columns(names) + ")"
	}
	return create + "VIEW " + quote(schema, name) + columns + " AS\n" + strings.TrimRight(strings.TrimSpace(query), ";")
}

// lookedUp is a table's statements with each name Oracle gave a constraint found as the file runs: databases with one
// structure do not have one name for it.
func (d *DB) lookedUp(schema, table string, stmts []engine.Statement) []engine.Statement {
	alter := "ALTER TABLE " + quote(schema, table) + " "
	for _, c := range d.plan.Relation(table).GetConstraints() {
		if !generatedName.MatchString(c.GetName()) {
			continue
		}
		drop, rename := alter+"DROP CONSTRAINT ", alter+"RENAME CONSTRAINT "
		for i, st := range stmts {
			if st.SQL == drop+quote(c.GetName()) {
				stmts[i].SQL = foundBy(schema, table, c, drop, "")
			} else if to, ok := strings.CutPrefix(st.SQL, rename+quote(c.GetName())); ok {
				stmts[i].SQL = foundBy(schema, table, c, rename, to)
			}
		}
	}
	return stmts
}

// foundBy is a block that runs a statement on a constraint found by what it is, its name between before and after.
func foundBy(schema, table string, c *dbselectv1.Constraint, before, after string) string {
	where := "c.owner = " + engine.Literal(schema) + " AND c.table_name = " + engine.Literal(table) + " AND c.constraint_type = "
	columns := " AND " + engine.Literal(dialect.Columns(c.GetColumns())) + " = (\n    " +
		"SELECT LISTAGG('\"' || k.column_name || '\"', ', ') WITHIN GROUP (ORDER BY k.position)\n    " +
		"FROM all_cons_columns k WHERE k.owner = c.owner AND k.constraint_name = c.constraint_name)"
	switch c.GetKind() {
	case dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY:
		where += "'P'"
	case dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE:
		where += "'U'" + columns
	case dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY:
		where += "'R'" + columns + "\n    AND (c.r_owner, c.r_constraint_name) IN (SELECT r.owner, r.constraint_name FROM all_constraints r\n    WHERE r.owner = " +
			engine.Literal(c.GetReferencedSchema()) + " AND r.table_name = " + engine.Literal(c.GetReferencedTable()) + ")"
	default:
		where += "'C' AND c.search_condition_vc = " + engine.Literal(cmp.Or(c.GetCheck(), c.GetDefinition()))
	}
	run := engine.Literal(before) + " || '\"' || name || '\"'"
	if after != "" {
		run += " || " + engine.Literal(after)
	}
	return "DECLARE\n  name VARCHAR2(128);\nBEGIN\n  SELECT MIN(c.constraint_name) INTO name FROM all_constraints c\n  WHERE " + where + ";\n  EXECUTE IMMEDIATE " + run + ";\nEND;"
}
