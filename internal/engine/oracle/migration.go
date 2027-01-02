package oracle

import (
	"cmp"
	"context"
	"strconv"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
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

func (d *DB) MigrationWords() engine.MigrationWords {
	return engine.MigrationWords{
		Frame: func(stmts []engine.Statement) (before []string, within []engine.Statement, after []string) {
			return plusSettings, checked(d.plan.Now.Schema, stmts), nil
		},
		Statement: plusStatement,
		Runs: []string{
			"The database keeps each statement as it runs: where one is refused, those before it stay, so mend it and run the file from there.",
			"It is for SQL*Plus and SQLcl, and ends their session at the first refusal. SQL*Plus reads this, which is UTF-8, by NLS_LANG: set it to .AL32UTF8.",
		},
		Last:  true,
		Names: engine.GivenName,
		Refuses: func(plan *engine.Blueprint, changes []*dbselectv1.SchemaChange) []string {
			return append(refuses(plan, changes), engine.Held(plan, changes, engine.Holding{Generated: true})...)
		},
		NotCompared: []string{
			"how a table or an index is partitioned", "an index's visibility, compression, and PARALLEL", "a column's encryption", "annotations",
			"where an identity starts, and whether it fills in an explicit NULL",
		},
	}
}

// columnLine is a column's line of a table's definition.
func columnLine(definition, column string) string {
	for line := range strings.Lines(definition) {
		if line = strings.TrimLeft(strings.TrimSpace(line), "(\t "); strings.HasPrefix(line, quote(column)+" ") {
			return line
		}
	}
	return ""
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
	return viewOf(create, schema, name, d.plan.Source(name), query)
}

func viewOf(create, schema, name string, r *dbselectv1.RelationDetails, query string) string {
	columns := ""
	if len(r.GetColumns()) > 0 {
		// Its own names are in its query's order, which an invisible one's place in its columns is not.
		names := r.GetViewColumns()
		if len(names) == 0 {
			for _, c := range r.GetColumns() {
				names = append(names, c.GetName())
			}
		}
		columns = viewColumns(names, r.GetOptions())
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
	run := engine.Literal(before) + " || '\"' || name || '\"'"
	if after != "" {
		run += " || " + engine.Literal(after)
	}
	return "DECLARE\n  name VARCHAR2(128);\nBEGIN\n  SELECT MIN(c.constraint_name) INTO name FROM sys.all_constraints c\n  WHERE " + foundWhere(schema, table, c) + ";\n  EXECUTE IMMEDIATE " + run + ";\nEND;"
}

// foundWhere finds a constraint c of a table's by what it is.
func foundWhere(schema, table string, c *dbselectv1.Constraint) string {
	where := "c.owner = " + engine.Literal(schema) + " AND c.table_name = " + engine.Literal(table) + " AND c.constraint_type = "
	columns := " AND " + engine.Literal(dialect.Columns(c.GetColumns())) + " = (\n    " +
		"SELECT LISTAGG('\"' || k.column_name || '\"', ', ') WITHIN GROUP (ORDER BY k.position)\n    " +
		"FROM sys.all_cons_columns k WHERE k.owner = c.owner AND k.constraint_name = c.constraint_name)"
	switch c.GetKind() {
	case dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY:
		where += "'P'"
	case dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE:
		where += "'U'" + columns
	case dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY:
		where += "'R'" + columns + "\n    AND (c.r_owner, c.r_constraint_name) IN (SELECT r.owner, r.constraint_name FROM sys.all_constraints r\n    WHERE r.owner = " +
			engine.Literal(c.GetReferencedSchema()) + " AND r.table_name = " + engine.Literal(c.GetReferencedTable()) + ")"
	default:
		where += "'C' AND c.search_condition_vc = " + engine.Literal(cmp.Or(c.GetCheck(), c.GetDefinition()))
	}
	return where
}
