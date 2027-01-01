package sqlserver

import (
	"cmp"
	"context"
	"database/sql"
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
)

// offline is a SQL Server database with no server: it plans, and does nothing else.
type offline struct{ *DB }

func (offline) Close() {}

func (Driver) Offline(_ context.Context, e dbselectv1.Engine, version string, plan *engine.Blueprint) (engine.Migrator, error) {
	return &offline{&DB{db: sqldb.NoServer(), plan: plan, info: engine.Info{Engine: e, ServerVersion: version}}}, nil
}

func (d *DB) Blueprint() *engine.Blueprint { return d.plan }

func (*DB) MigrationWords() engine.MigrationWords {
	return engine.MigrationWords{
		Before: []string{
			// What sqlcmd turns off, and an index on a view, on a computed column, or with a filter needs on.
			"SET ANSI_NULLS, ANSI_PADDING, ANSI_WARNINGS, ARITHABORT, CONCAT_NULL_YIELDS_NULL, QUOTED_IDENTIFIER, XACT_ABORT ON;",
			"SET NUMERIC_ROUNDABORT OFF;",
			"BEGIN TRANSACTION;",
			"GO",
		},
		After: []string{"COMMIT TRANSACTION;", "GO", "SET NOEXEC OFF;", "GO"},
		// A batch that follows a refused one would run by itself, the transaction gone.
		Statement: func(sql string) string {
			return strings.TrimSpace(sql) + "\nGO\nIF @@TRANCOUNT = 0 SET NOEXEC ON;\nGO\n"
		},
		Runs: []string{
			"It runs in one transaction: where the database refuses a statement, nothing of it stays.",
			"Run sqlcmd with -b, since it goes on after an error, with -x, since no $( in this is a variable, and with -f 65001, since this is UTF-8.",
		},
		Last:    true,
		Names:   engine.GivenName,
		NotKept: notKept,
		Refuses: refuses,
		NotCompared: []string{
			"a default's name, SPARSE, and a mask", "an index's fill factor and compression", "the ANSI_NULLS and QUOTED_IDENTIFIER a view, a trigger, or a routine was made with, both ON here",
		},
	}
}

func notKept(plan *engine.Blueprint, changes []*dbselectv1.SchemaChange) []string {
	var out []string
	key := func(table string, c *dbselectv1.Constraint) {
		method, usual := "", "nonclustered"
		if c.GetKind() == dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY {
			usual = "clustered"
		}
		for _, i := range plan.Source(table).GetIndexes() {
			if i.GetName() == c.GetName() {
				method = i.GetMethod()
			}
		}
		if method != "" && method != usual {
			out = append(out, "The key "+c.GetName()+" of "+table+" is made "+usual+", and is "+method+" where it comes from.")
		}
	}
	for _, c := range changes {
		table, then := c.GetAlterTable().GetName(), c.GetAlterTable().GetChanges()
		if c.HasCreateTable() {
			table = c.GetCreateTable().GetName()
			for _, has := range plan.Source(table).GetConstraints() {
				key(table, has)
			}
		}
		for _, change := range then {
			alter, add := change.GetAlterColumn(), change.GetAddConstraint()
			if alter.HasDataType() || alter.HasNullable() {
				out = append(out, "The column "+alter.GetName()+" of "+table+" is declared anew: a collation of its own, SPARSE, and a mask go, if it had them.")
			}
			for _, has := range plan.Source(table).GetConstraints() {
				if add != nil && has.GetKind() == add.GetKind() && slices.Equal(has.GetColumns(), add.GetColumns()) {
					key(table, has)
				}
			}
		}
	}
	return out
}

// refuses names each view bound to a table whose columns change.
func refuses(plan *engine.Blueprint, changes []*dbselectv1.SchemaChange) []string {
	var out []string
	for _, r := range plan.Now.Relations {
		if !sqlsplit.HasWord(viewOptions(r.GetDefinition()), sqlsplit.TSQL, "SCHEMABINDING") {
			continue
		}
		for _, c := range changes {
			table := c.GetAlterTable().GetName()
			reads := slices.ContainsFunc(sqlsplit.Tokens(r.GetViewQuery(), sqlsplit.TSQL), func(t sqlsplit.Token) bool { return strings.EqualFold(strings.Trim(t.Text, `[]"`), table) })
			if reads && slices.ContainsFunc(c.GetAlterTable().GetChanges(), func(change *dbselectv1.TableChange) bool {
				return change.HasAlterColumn() || change.HasDropColumn()
			}) {
				out = append(out, "The view "+r.GetName()+" is bound to "+table+": a change to a column it reads is refused while it is there.")
			}
		}
	}
	return out
}

// viewOptions are what a view's definition says between its name and its AS: its columns' names, and its options.
func viewOptions(definition string) string {
	head, _, found := sqlsplit.CutWord(definition, sqlsplit.TSQL, "AS")
	if !found {
		return ""
	}
	tokens := sqlsplit.Tokens(head, sqlsplit.TSQL)
	at := slices.IndexFunc(tokens, func(t sqlsplit.Token) bool { return strings.EqualFold(t.Text, "VIEW") })
	if at < 0 {
		return ""
	}
	runes := []rune(head)
	columns, options := "", ""
	for i := at + 1; i < len(tokens); i++ {
		switch t := tokens[i]; {
		case t.Text == "(" && t.Kind == sqlsplit.Mark && columns == "":
			var names []string
			for i++; i < len(tokens) && tokens[i].Text != ")"; i++ {
				if tokens[i].Text != "," {
					names = append(names, string(runes[tokens[i].Offset:tokens[i].End]))
				}
			}
			columns = " (" + strings.Join(names, ", ") + ")"
		case strings.EqualFold(t.Text, "WITH"):
			var words []string
			for _, option := range tokens[i+1:] {
				if word := strings.ToUpper(option.Text); slices.Contains([]string{"SCHEMABINDING", "VIEW_METADATA", "ENCRYPTION"}, word) {
					words = append(words, word)
				}
			}
			if len(words) > 0 {
				options = " WITH " + strings.Join(words, ", ")
			}
			return columns + options
		}
	}
	return columns
}

// named is the dialect with the names of a table's defaults, where they were given ones.
func (d *DB) named(table string) engine.Dialect {
	named := dialect
	if d.plan != nil {
		named.DefaultName = func(column string) string {
			return givenDefault(engine.ColumnOf(d.plan.Source(table), column))
		}
	}
	return named
}

func givenDefault(c *dbselectv1.ColumnDetails) string {
	if generatedName.MatchString(c.GetDefaultName()) {
		return ""
	}
	return c.GetDefaultName()
}

// plannedColumn is alteredColumn where no server is read.
func (d *DB) plannedColumn(table, column string) (*alteredColumn, error) {
	c := engine.ColumnOf(d.plan.Relation(table), column)
	if c == nil {
		return nil, sql.ErrNoRows
	}
	out := &alteredColumn{dataType: c.GetDataType(), nullable: c.GetNullable(), defaultValue: c.GetDefaultValue(), newName: givenDefault(engine.ColumnOf(d.plan.Source(table), column))}
	if out.defaultValue != "" {
		out.defaultName, out.defaultGenerated = cmp.Or(c.GetDefaultName(), "DF"), true
	}
	return out, nil
}

// dropDefault drops a column's default. A file finds it by its column: databases with one structure do not have one name
// for it.
func (d *DB) dropDefault(rel, column, name string) string {
	if d.plan == nil {
		return "ALTER TABLE " + rel + " DROP CONSTRAINT " + quote(name)
	}
	return found("ALTER TABLE "+rel+" DROP CONSTRAINT ", "sys.default_constraints k\n  WHERE k.parent_object_id = OBJECT_ID("+nLiteral(rel)+") AND COL_NAME(k.parent_object_id, k.parent_column_id) = "+nLiteral(column)) + "EXEC (@sql)"
}

// found declares @sql as text and the quoted name of what a query of the catalog finds, k.
func found(text, from string) string {
	return "DECLARE @sql nvarchar(max) = (\n  SELECT TOP (1) " + nLiteral(text) + " + QUOTENAME(k.name) FROM " + from + "\n);\n"
}

// lookedUp is a table's statements with each name SQL Server gave a constraint found as the file runs.
func (d *DB) lookedUp(schema, table string, stmts []engine.Statement) []engine.Statement {
	rel := quote(schema, table)
	for _, c := range d.plan.Relation(table).GetConstraints() {
		if !generatedName.MatchString(c.GetName()) {
			continue
		}
		drop, rename := "ALTER TABLE "+rel+" DROP CONSTRAINT ", "EXEC sp_rename "
		for i, st := range stmts {
			if st.SQL == drop+quote(c.GetName()) {
				stmts[i].SQL = found(drop, foundBy(rel, c)) + "EXEC (@sql)"
			} else if to, ok := strings.CutPrefix(st.SQL, rename+nLiteral(quote(schema, c.GetName()))+", "); ok {
				stmts[i].SQL = found(quote(schema)+".", foundBy(rel, c)) + rename + "@sql, " + to
			}
		}
	}
	return stmts
}

// foundBy is where a constraint is in the catalog, by what it is.
func foundBy(rel string, c *dbselectv1.Constraint) string {
	of := "WHERE k.parent_object_id = OBJECT_ID(" + nLiteral(rel) + ")"
	columns := nLiteral(dialect.Columns(c.GetColumns()))
	switch c.GetKind() {
	case dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY:
		return "sys.key_constraints k\n  " + of + " AND k.type = 'PK'"
	case dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE:
		return "sys.key_constraints k\n  " + of + " AND k.type = 'UQ' AND " + columns + " = (\n    " +
			"SELECT STRING_AGG(CAST(QUOTENAME(COL_NAME(i.object_id, i.column_id)) AS nvarchar(max)), N', ') WITHIN GROUP (ORDER BY i.key_ordinal)\n    " +
			"FROM sys.index_columns i WHERE i.object_id = k.parent_object_id AND i.index_id = k.unique_index_id AND i.is_included_column = 0)"
	case dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY:
		return "sys.foreign_keys k\n  " + of + " AND k.referenced_object_id = OBJECT_ID(" + nLiteral(quote(c.GetReferencedSchema(), c.GetReferencedTable())) + ") AND " + columns + " = (\n    " +
			"SELECT STRING_AGG(CAST(QUOTENAME(COL_NAME(f.parent_object_id, f.parent_column_id)) AS nvarchar(max)), N', ') WITHIN GROUP (ORDER BY f.constraint_column_id)\n    " +
			"FROM sys.foreign_key_columns f WHERE f.constraint_object_id = k.object_id)"
	}
	return "sys.check_constraints k\n  " + of + " AND k.definition = " + nLiteral(cmp.Or(c.GetCheck(), c.GetDefinition()))
}
