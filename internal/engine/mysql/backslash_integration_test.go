package mysql

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// A session in NO_BACKSLASH_ESCAPES reads '\\' as two, and any other reads '\' as an escape.
const plainBackslash = "STRICT_TRANS_TABLES,NO_BACKSLASH_ESCAPES"

var backslashed = []enginetest.Sought{
	{Type: "VARCHAR(40)", Value: `'C:\temp\it''s\'`, Other: `'C:\\temp\\it''s\\'`},
	{Type: "VARCHAR(20) CHARACTER SET latin1", Value: `'é\'`, Other: "'é'"},
	{Type: "TEXT", Value: `_utf8mb4 x'615c0062'`, Other: `'a'`},
	{Type: "TEXT", Value: `_utf8mb4 x'610d0a62'`, Other: `_utf8mb4 x'610a62'`},
	{Type: `ENUM('a\b','a')`, Value: `'a\b'`, Other: "'a'"},
	{Type: "JSON", Value: `'{"a": "x\n\"y\" \\"}'`, Other: `'{"a": "x"}'`},
	{Type: "VARBINARY(9)", Value: "x'5c00'", Other: "x'5c'"},
}

// Not parallel, since TestCopies and TestConditions make tables of the same names.
func TestBackslashCopies(t *testing.T) {
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			db := openMode(t, server.env, plainBackslash)
			enginetest.Copies(t, enginetest.Copied{
				DB: db, Schema: schema, Sought: backslashed,
				Stored: func(string) string { return "HEX(c)" },
			})
			t.Run("anywhere", func(t *testing.T) {
				const drop = "DROP TABLE IF EXISTS copied_from, copied_to"
				enginetest.Exec(t, db, drop, `CREATE TABLE copied_from (id INT, c VARCHAR(40))`, "CREATE TABLE copied_to LIKE copied_from", `INSERT INTO copied_from VALUES (1, 'C:\temp\')`)
				defer enginetest.Exec(t, db, drop)
				enginetest.CopiesRows(t, db, schema, "copied_from", "SELECT * FROM copied_from", func(_ *dbselectv1.Row, insert string) {
					if refused := enginetest.Refused(t, open(t, server.env, false).wrap(), insert); refused != nil {
						t.Errorf("%s: %s", insert, refused.GetMessage())
					}
				})
				if n, err := db.Count(t.Context(), schema, "copied_to", nil, "HEX(c) = HEX(_utf8mb4 x'433a5c74656d705c')"); err != nil || n != 4 {
					t.Errorf("%d of 4 rows hold the value: %v", n, err)
				}
			})
		})
	}
}

func TestBackslashConditions(t *testing.T) {
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			enginetest.Conditions(t, enginetest.Conditioned{DB: openMode(t, server.env, plainBackslash), Schema: schema, Sought: backslashed})
		})
	}
}

// A column declared again for a change of one thing keeps the rest: the server writes a definition's strings with
// backslashes that escape, which a session in NO_BACKSLASH_ESCAPES reads as two.
func TestBackslashAlter(t *testing.T) {
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			db := openMode(t, server.env, plainBackslash)
			const drop, described = "DROP TABLE IF EXISTS backslash_alter", "SELECT GROUP_CONCAT(CONCAT_WS('|', COLUMN_TYPE, COLUMN_DEFAULT, COLUMN_COMMENT) ORDER BY COLUMN_NAME) FROM information_schema.COLUMNS WHERE TABLE_NAME = 'backslash_alter'"
			enginetest.Exec(t, db, drop, `CREATE TABLE backslash_alter (c ENUM('a\b','it''s') NOT NULL DEFAULT 'a\b' COMMENT 'x\y', d VARCHAR(20) NOT NULL DEFAULT 'q\''r' COMMENT 'one''s\', e VARCHAR(20) NOT NULL DEFAULT 'C:\old' COMMENT 'C:\old')`, `INSERT INTO backslash_alter (c) VALUES ('a\b')`)
			defer enginetest.Exec(t, db, drop)
			before := enginetest.Answer(t, db, described)
			relation, err := db.Relation(t.Context(), schema, "backslash_alter")
			if err != nil {
				t.Fatal(err)
			}
			if labels := relation.GetColumns()[0].GetEnumLabels(); !slices.Equal(labels, []string{`a\b`, "it's"}) {
				t.Errorf("the labels are %q", labels)
			}
			var changes []*dbselectv1.TableChange
			for _, column := range []string{"c", "d"} {
				changes = append(changes, dbselectv1.TableChange_builder{AlterColumn: dbselectv1.AlterColumn_builder{Name: new(column), Nullable: new(true)}.Build()}.Build())
			}
			// What the customer types is read as the server's sessions read it.
			changes = append(changes,
				dbselectv1.TableChange_builder{AlterColumn: dbselectv1.AlterColumn_builder{Name: new("e"), Nullable: new(true), DefaultValue: new(`'C:\new'`)}.Build()}.Build(),
				dbselectv1.TableChange_builder{SetColumnComment: dbselectv1.ColumnComment_builder{Name: new("e"), Comment: new(`C:\new`)}.Build()}.Build(),
			)
			stmts, err := engine.PlanAlterAround(t.Context(), db.(engine.TableAlterer), schema, "backslash_alter", changes, nil)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.(engine.DDLApplier).ApplyDDL(t.Context(), stmts); err != nil {
				t.Errorf("%v: %v", engine.Displays(stmts), err)
			}
			if after := enginetest.Answer(t, db, described); after != strings.ReplaceAll(before, "old", "new") {
				t.Errorf("the columns were\n%q\nand are\n%q", before, after)
			}
		})
	}
}

// A statement that the app writes for the server to run holds the text it is given, whatever a session's backslash is.
func TestBackslashDefinitions(t *testing.T) {
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			for mode, set := range map[string]string{"itself": plainBackslash, "an escape": "STRICT_TRANS_TABLES"} {
				t.Run(mode, func(t *testing.T) {
					db := openMode(t, server.env, set)
					const text = `C:\temp\`
					target, err := db.(engine.Converter).Convert(t.Context(), schema)
					if err != nil {
						t.Fatal(err)
					}
					enginetest.Exec(t, db, "DROP TABLE IF EXISTS backslash_default", "CREATE TABLE backslash_default (id INT, c VARCHAR(40) DEFAULT "+target.Expressions.Text(text)+")", "INSERT INTO backslash_default (id) VALUES (1)")
					defer enginetest.Exec(t, db, "DROP TABLE backslash_default")
					if n, err := db.Count(t.Context(), schema, "backslash_default", nil, "HEX(c) = '433A5C74656D705C'"); err != nil || n != 1 {
						t.Errorf("the default is not %s: %v", strings.TrimSpace(text), err)
					}
				})
			}
		})
	}
}

// A compare of two servers, or a snapshot of one, holds the same text for a definition whatever each one's backslash is,
// and what it makes is the source's.
func TestBackslashCompare(t *testing.T) {
	const source, target = "backslash_source", "backslash_target"
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			root := asRoot(t, server.env)
			escapes, itself := openModeAt(t, root, "STRICT_TRANS_TABLES"), openModeAt(t, root, plainBackslash)
			drop := []string{"DROP DATABASE IF EXISTS " + source, "DROP DATABASE IF EXISTS " + target}
			enginetest.Exec(t, itself, drop...)
			defer enginetest.Exec(t, itself, drop...)
			column := func(name string) string {
				return name + ` ENUM('a\b','it''s') NOT NULL DEFAULT 'a\b' COMMENT 'x\y'`
			}
			enginetest.Exec(t, itself,
				"CREATE DATABASE "+source, "CREATE DATABASE "+target,
				"CREATE TABLE "+source+".kept ("+column("c")+", "+column("added")+`, changed VARCHAR(20) DEFAULT 'C:\new', CONSTRAINT back_check CHECK (changed <> 'q\'))`,
				"CREATE TABLE "+target+".kept ("+column("c")+", changed VARCHAR(20) DEFAULT 'old')",
				"CREATE TABLE "+source+".made ("+column("c")+`, n INT, CONSTRAINT made_check CHECK (c <> '\n'))`,
			)
			for name, pair := range map[string][2]engine.DB{"to one that escapes": {itself, escapes}, "from one that escapes": {escapes, itself}, "alike": {itself, itself}} {
				enginetest.Exec(t, itself, "DROP TABLE "+target+".kept", "DROP TABLE IF EXISTS "+target+".made", "CREATE TABLE "+target+".kept ("+column("c")+", changed VARCHAR(20) DEFAULT 'old')")
				compared := func() (out []string, changes []*dbselectv1.SchemaChange) {
					var sides [2]*engine.SchemaSnapshot
					for i, schema := range []string{source, target} {
						_, s, err := engine.ReadCompared(t.Context(), pair[i], schema)
						if err != nil {
							t.Fatal(err)
						}
						sides[i] = s
					}
					for _, d := range engine.Compare(sides[0], sides[1], pair[1].(engine.SchemaComparer).Comparison()) {
						out, changes = append(out, strings.TrimSpace(d.GetObject()+" "+d.GetPart())), append(changes, d.GetChange())
					}
					return out, changes
				}
				differences, changes := compared()
				slices.Sort(differences)
				if want := []string{"kept check back_check", "kept column added", "kept column changed", "kept comment on column added", "made"}; !slices.Equal(differences, want) {
					t.Errorf("%s: the differences are %q, want %q", name, differences, want)
				}
				stmts, err := engine.PlanSchema(t.Context(), pair[1], target, changes)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := engine.ApplySchema(t.Context(), pair[1], pair[1].(engine.DDLApplier), stmts); err != nil {
					t.Errorf("%s: %v: %v", name, engine.Displays(stmts), err)
				}
				if left, _ := compared(); len(left) > 0 {
					t.Errorf("%s: after %q the differences are %q", name, engine.Displays(stmts), left)
				}
				described := "SELECT GROUP_CONCAT(CONCAT_WS('|', TABLE_NAME, COLUMN_NAME, COLUMN_TYPE, COLUMN_DEFAULT, COLUMN_COMMENT) ORDER BY TABLE_NAME, COLUMN_NAME) FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = "
				if got, want := enginetest.Answer(t, itself, described+"'"+target+"'"), enginetest.Answer(t, itself, described+"'"+source+"'"); got != want {
					t.Errorf("%s: made\n%s\nwant\n%s", name, got, want)
				}
			}
		})
	}
}

// Any ALTER TABLE in a session of NO_BACKSLASH_ESCAPES has MySQL double the backslashes in the table's checks, generated
// columns, and default expressions.
func TestBackslashExpressions(t *testing.T) {
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			escapes, itself := openMode(t, server.env, "STRICT_TRANS_TABLES"), openMode(t, server.env, plainBackslash)
			const drop, row = "DROP TABLE IF EXISTS backslash_expressions", "INSERT INTO backslash_expressions (id, c) VALUES (%d, 'a')"
			enginetest.Exec(t, escapes, drop, `CREATE TABLE backslash_expressions (id INT PRIMARY KEY, c VARCHAR(20), g VARCHAR(20) AS (CONCAT(c, '\\')) STORED, d VARCHAR(20) DEFAULT (CONCAT('x', '\\')), CONSTRAINT backslash_checked CHECK (c <> '\\'))`, fmt.Sprintf(row, 1))
			defer enginetest.Exec(t, escapes, drop)
			stmts, err := engine.PlanAlterAround(t.Context(), itself.(engine.TableAlterer), schema, "backslash_expressions", []*dbselectv1.TableChange{
				dbselectv1.TableChange_builder{SetComment: new(`C:\new`)}.Build(),
				dbselectv1.TableChange_builder{AddColumn: dbselectv1.ColumnSpec_builder{Name: new("added"), DataType: new("VARCHAR(20)"), DefaultValue: new(`'a\'`)}.Build()}.Build(),
				dbselectv1.TableChange_builder{AddIndex: dbselectv1.IndexSpec_builder{Name: new("by_c"), Columns: []string{"c"}}.Build()}.Build(),
			}, nil)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := itself.(engine.DDLApplier).ApplyDDL(t.Context(), stmts); err != nil {
				t.Fatalf("%v: %v", engine.Displays(stmts), err)
			}
			if got := enginetest.Answer(t, itself, "SELECT @@SESSION.sql_mode LIKE '%NO_BACKSLASH_ESCAPES%'"); got != "1" {
				t.Errorf("the session kept the mode of the change")
			}
			// A write in such a session has MySQL read the expressions as the ALTER does.
			enginetest.Exec(t, escapes, fmt.Sprintf(row, 2))
			if got, want := enginetest.Answer(t, itself, "SELECT GROUP_CONCAT(CONCAT_WS(' ', g, d, added) ORDER BY id) FROM backslash_expressions"), `a\ x\ a\,a\ x\ a\`; got != want {
				t.Errorf("after %q the rows are %s, want %s", engine.Displays(stmts), got, want)
			}
			if got, want := enginetest.Answer(t, itself, "SELECT TABLE_COMMENT FROM information_schema.TABLES WHERE TABLE_NAME = 'backslash_expressions'"), `C:\new`; got != want {
				t.Errorf("the comment is %s, want %s", got, want)
			}
			if err := enginetest.Refused(t, escapes, `INSERT INTO backslash_expressions (id, c) VALUES (3, '\\')`); err == nil {
				t.Errorf("after %q the check lets a backslash in", engine.Displays(stmts))
			}
		})
	}
}

// A migration file's strings hold what they held where it was made, whatever the sql_mode of the session that runs it.
func TestBackslashMigration(t *testing.T) {
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			itself := openMode(t, server.env, plainBackslash)
			const drop = "DROP TABLE IF EXISTS backslash_file"
			enginetest.Exec(t, itself, drop, "CREATE TABLE backslash_file (c VARCHAR(20))")
			defer enginetest.Exec(t, itself, drop)
			file, err := Driver{}.Offline(t.Context(), server.want, "", &engine.Blueprint{})
			if err != nil {
				t.Fatal(err)
			}
			stmts, err := file.(engine.SessionSetter).SetSession(t.Context(), []engine.Statement{
				engine.DDL(`ALTER TABLE backslash_file ALTER COLUMN c SET DEFAULT 'C:\\new'`),
				engine.DDL(`CREATE TRIGGER backslash_fires BEFORE UPDATE ON backslash_file FOR EACH ROW SET NEW.c = 'x\'`),
				engine.DDL(`ALTER TABLE backslash_file ADD COLUMN e ENUM('a\\b') NOT NULL DEFAULT 'a\\b'`),
			})
			if err != nil {
				t.Fatal(err)
			}
			var script []string
			for _, st := range stmts {
				script = append(script, st.SQL)
			}
			enginetest.Exec(t, itself, append(script, "INSERT INTO backslash_file () VALUES ()")...)
			if got, want := enginetest.Answer(t, itself, "SELECT CONCAT(c, ' ', e) FROM backslash_file"), `C:\new a\b`; got != want {
				t.Errorf("after %q the row is %s, want %s", script, got, want)
			}
			if got := enginetest.Answer(t, itself, "SELECT CONCAT(ACTION_STATEMENT, ' ', SQL_MODE LIKE '%NO_BACKSLASH_ESCAPES%') FROM information_schema.TRIGGERS WHERE TRIGGER_NAME = 'backslash_fires'"); got != `SET NEW.c = 'x\' 1` {
				t.Errorf("the trigger is %s", got)
			}
			if got := enginetest.Answer(t, itself, "SELECT @@SESSION.sql_mode LIKE '%NO_BACKSLASH_ESCAPES%'"); got != "1" {
				t.Errorf("the session kept the mode of the file")
			}
		})
	}
}
