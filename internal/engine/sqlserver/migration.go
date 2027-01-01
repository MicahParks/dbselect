package sqlserver

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"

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

var (
	opening = []string{
		// What sqlcmd turns off, and an index on a view, on a computed column, or with a filter needs on.
		"SET ANSI_NULLS, ANSI_PADDING, ANSI_WARNINGS, ARITHABORT, CONCAT_NULL_YIELDS_NULL, QUOTED_IDENTIFIER, XACT_ABORT ON;",
		"SET NUMERIC_ROUNDABORT OFF;",
		"BEGIN TRANSACTION;",
		"GO",
	}
	closing = []string{"COMMIT TRANSACTION;", "GO", "SET NOEXEC OFF;", "GO"}
)

// readsUTF8 refuses a client that would make a name or a comment of other characters than the file has.
const readsUTF8 = "IF UNICODE(N'é') <> 233 RAISERROR(N'This file is UTF-8, and the client does not read it so: run sqlcmd with -f 65001.', 16, 1);"

func (*DB) MigrationWords() engine.MigrationWords {
	return engine.MigrationWords{
		Frame: func(stmts []engine.Statement) (before []string, within []engine.Statement, after []string) {
			if slices.ContainsFunc(stmts, func(st engine.Statement) bool {
				return strings.ContainsFunc(st.SQL, func(r rune) bool { return r > unicode.MaxASCII })
			}) {
				stmts = slices.Insert(slices.Clone(stmts), 0, engine.DDL(readsUTF8))
			}
			return opening, stmts, closing
		},
		// A batch that does not compile leaves the transaction open, and one that follows a refused batch would run by
		// itself, the transaction gone.
		Statement: func(sql string) string {
			return batch(sql) + "\nGO\nIF @@ERROR <> 0 AND @@TRANCOUNT > 0 ROLLBACK;\nIF @@TRANCOUNT = 0 SET NOEXEC ON;\nGO\n"
		},
		Runs: []string{
			"It runs in one transaction: where the database refuses a statement, nothing of it stays.",
			"Run sqlcmd with -b, since it goes on after an error and says nothing of one as it ends, with -x, since no $( in this is a variable, and with -f 65001 before -i, since this is UTF-8. The sqlcmd written in Go has no -f and needs none.",
		},
		Last:  true,
		Names: engine.GivenName,
		Refuses: func(plan *engine.Blueprint, changes []*dbselectv1.SchemaChange) []string {
			return append(refuses(plan, changes), engine.Held(plan, changes, engine.Holding{Generated: true, Indexed: true})...)
		},
		NotCompared: []string{
			"a default's name", "the database's collation", "a table's compression and filegroup, and how long its history is kept", "an index's fill factor and compression, and whether it is disabled",
			"whether a foreign key's or a check's rows were ever checked", "the ANSI_NULLS and QUOTED_IDENTIFIER a view, a trigger, or a routine was made with, both ON here",
		},
	}
}

// commands begin a line that sqlcmd or Management Studio takes for its own wherever it stands, in a comment or a string
// for some, or are a variable's.
var commands = regexp.MustCompile(`(?im)\n[ \t]*(?::|!!|(?:GO|EXIT|QUIT|RESET|ED|LIST)\b)|\$\(`)

// dropped is a line break that SQL Server leaves out of a literal, with the backslash before it.
var dropped = regexp.MustCompile(`\\(\r?\n)`)

// wholeLiteral is a Unicode string literal of text, each such break written so that it stays.
func wholeLiteral(text string) string {
	return "N" + dropped.ReplaceAllString(engine.Literal(text), `\\$1$1`)
}

// batch is a statement as a batch of a file. One with a line of a client's own is run from its text, each line after
// the first beginning with what ends the literal of the line before it.
func batch(sql string) string {
	sql = strings.TrimSpace(sql)
	if !commands.MatchString(sql) {
		return sql
	}
	return "EXEC (" + strings.NewReplacer("\n", "\n' + N'", "$(", "$' + N'(").Replace(wholeLiteral(sql)) + ");"
}

var (
	// madeClauses are the properties a new column is made with, after its type: an identity's first number and step,
	// SPARSE, and a mask.
	madeClauses = regexp.MustCompile(`^(?:\(-?\d+, -?\d+\)|SPARSE|(?:SPARSE )?` + maskClause + `)$`)
	mask        = regexp.MustCompile(maskClause)
)

const maskClause = `MASKED WITH \(FUNCTION = '((?:[^']|'')+)'\)`

// clustering is whether a key's index holds the table's rows, after the words that make it a key.
func clustering(clause, beyond string) (string, bool) {
	if beyond != "CLUSTERED" && beyond != "NONCLUSTERED" {
		return "", false
	}
	head, columns, _ := strings.Cut(clause, " (")
	return head + " " + beyond + " (" + columns, true
}

// refuses names each view bound to a table whose columns change.
func refuses(plan *engine.Blueprint, changes []*dbselectv1.SchemaChange) []string {
	var out []string
	for _, r := range plan.Now.Relations {
		if _, options := viewParts(r.GetDefinition()); !strings.Contains(options, "SCHEMABINDING") {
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

// viewWords are the options of a view.
var viewWords = []string{"SCHEMABINDING", "VIEW_METADATA", "ENCRYPTION"}

// viewParts are what a view's definition says between its name and its AS: its columns' names, and its options.
func viewParts(definition string) (columns []string, options string) {
	head, _, found := sqlsplit.CutWord(definition, sqlsplit.TSQL, "AS")
	if !found {
		return nil, ""
	}
	tokens := sqlsplit.Tokens(head, sqlsplit.TSQL)
	at := slices.IndexFunc(tokens, func(t sqlsplit.Token) bool { return strings.EqualFold(t.Text, "VIEW") })
	if at < 0 {
		return nil, ""
	}
	for i := at + 1; i < len(tokens); i++ {
		switch t := tokens[i]; {
		case t.Text == "(" && t.Kind == sqlsplit.Mark && columns == nil:
			for i++; i < len(tokens) && tokens[i].Text != ")"; i++ {
				if tokens[i].Text != "," {
					columns = append(columns, unquoted(tokens[i].Text))
				}
			}
		case strings.EqualFold(t.Text, "WITH"):
			var words []string
			for _, option := range tokens[i+1:] {
				if word := strings.ToUpper(option.Text); slices.Contains(viewWords, word) {
					words = append(words, word)
				}
			}
			return columns, strings.Join(words, ", ")
		}
	}
	return columns, ""
}

// viewHead is what viewParts reads, as a statement has it.
func viewHead(columns []string, options string) (string, error) {
	if options == "" {
		return dialect.ViewColumns(columns), nil
	}
	for word := range strings.SplitSeq(options, ", ") {
		if !slices.Contains(viewWords, word) {
			return "", fmt.Errorf("%q is not an option of a view's", word)
		}
	}
	return dialect.ViewColumns(columns) + " WITH " + options, nil
}

// unquoted is a name without its quotes.
func unquoted(name string) string {
	switch {
	case len(name) < 2:
	case name[0] == '[' && name[len(name)-1] == ']':
		return strings.ReplaceAll(name[1:len(name)-1], "]]", "]")
	case name[0] == '"' && name[len(name)-1] == '"':
		return strings.ReplaceAll(name[1:len(name)-1], `""`, `"`)
	}
	return name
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
	out.collation = strings.TrimPrefix(c.GetCollation(), "COLLATE ")
	out.sparse = strings.HasPrefix(c.GetBeyond(), "SPARSE")
	if masked := mask.FindStringSubmatch(c.GetBeyond()); masked != nil {
		out.mask = masked[1]
	}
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
