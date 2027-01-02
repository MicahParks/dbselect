package mysql

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func lines(t *testing.T, db *sql.DB, query string, args ...any) []string {
	t.Helper()
	rows, err := db.QueryContext(context.WithoutCancel(t.Context()), query, args...)
	if err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	defer func() { _ = rows.Close() }()
	columns, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for rows.Next() {
		values, into := make([]sql.NullString, len(columns)), make([]any, len(columns))
		for i := range values {
			into[i] = &values[i]
		}
		if err := rows.Scan(into...); err != nil {
			t.Fatal(err)
		}
		parts := make([]string, len(values))
		for i, v := range values {
			parts[i] = v.String
		}
		out = append(out, strings.Join(parts, " | "))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// TestCutChanges ends each change of what MySQL drops to replace at each of its messages.
func TestCutChanges(t *testing.T) {
	enginetest.EveryVersion(t)
	// The sessions of a login of their own are told from every other test's.
	const schema, cutter = "dbselect_cuts", "dbselect_cutter"
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			raw := asRoot(t, server.env)
			db := enginetest.OpenURL(t, Driver{}, raw)
			direct := dbOf(db).db
			login := "'" + schema + "'@'%'"
			drop := []string{"DROP DATABASE IF EXISTS " + schema, "DROP USER IF EXISTS " + login}
			t.Cleanup(func() { enginetest.Exec(t, db, append(drop, "DROP USER IF EXISTS "+cutter)...) })
			enginetest.Exec(t, db, "DROP USER IF EXISTS "+cutter, "CREATE USER "+cutter+" IDENTIFIED BY 'Cuts_App1'", "GRANT ALL ON *.* TO "+cutter+" WITH GRANT OPTION")
			t4 := func(rest string) string { return strings.ReplaceAll(rest, "{s}", schema) }
			const (
				primary = dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY
				unique  = dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE
				foreign = dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY
				check   = dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK
			)
			change := func(name string, changes ...*dbselectv1.TableChange) func(context.Context, engine.DB) error {
				return func(ctx context.Context, db engine.DB) error {
					return enginetest.AlterAs(ctx, db, schema, name, changes...)
				}
			}
			trigger := func(definition string) func(context.Context, engine.DB) error {
				return func(ctx context.Context, db engine.DB) error {
					_, err := edit(ctx, db, schema, "two", definition)
					return err
				}
			}
			enginetest.CutAtEach(t, enginetest.Cuts{
				Driver: Driver{}, URL: enginetest.As(t, raw, cutter, "Cuts_App1"),
				Make: func(t *testing.T) {
					stmts := slices.Concat(drop, []string{
						"CREATE DATABASE {s}", "CREATE USER " + login + " IDENTIFIED BY 'Cuts_App1'",
						"CREATE TABLE {s}.p (a INT NOT NULL PRIMARY KEY, b INT NOT NULL, UNIQUE KEY p_b (b))",
						"CREATE TABLE {s}.t (id INT NOT NULL AUTO_INCREMENT, a INT NOT NULL, b INT NOT NULL, note VARCHAR(40), PRIMARY KEY (id), UNIQUE KEY t_u (a), KEY t_i (note), KEY t_b (b), CONSTRAINT t_c CHECK (a > 0), CONSTRAINT t_f FOREIGN KEY (b) REFERENCES {s}.p (a) ON DELETE CASCADE)",
						"CREATE TRIGGER {s}.one AFTER INSERT ON {s}.t FOR EACH ROW SET @one = 1",
						"CREATE DEFINER = " + login + " TRIGGER {s}.two AFTER INSERT ON {s}.t FOR EACH ROW SET @two = 1",
						"CREATE TRIGGER {s}.three AFTER INSERT ON {s}.t FOR EACH ROW SET @three = 1",
						"CREATE DEFINER = " + login + " SQL SECURITY DEFINER VIEW {s}.v AS SELECT id, a FROM {s}.t WHERE a > 1",
						"GRANT SELECT ON {s}.v TO " + login,
						"CREATE DEFINER = " + login + " PROCEDURE {s}.pr() COMMENT 'kept' BEGIN SELECT 1; END",
						"GRANT EXECUTE ON PROCEDURE {s}.pr TO " + login + " WITH GRANT OPTION",
						"CREATE FUNCTION {s}.fn(x INT) RETURNS INT DETERMINISTIC RETURN x + 1",
						"GRANT EXECUTE ON FUNCTION {s}.fn TO " + login,
					})
					for i := range stmts {
						stmts[i] = t4(stmts[i])
					}
					for _, st := range stmts {
						if _, err := direct.ExecContext(context.WithoutCancel(t.Context()), st); err != nil {
							t.Fatalf("%s: %v", st, err)
						}
					}
				},
				Look: func(t *testing.T) string {
					out := slices.Concat(
						lines(t, direct, t4("SHOW CREATE TABLE {s}.t")), lines(t, direct, t4("SHOW CREATE TABLE {s}.p")),
						lines(t, direct, t4("SHOW CREATE VIEW {s}.v")),
						lines(t, direct, "SELECT TRIGGER_NAME, ACTION_TIMING, EVENT_MANIPULATION, ACTION_STATEMENT, DEFINER, SQL_MODE, CHARACTER_SET_CLIENT, COLLATION_CONNECTION FROM information_schema.TRIGGERS WHERE TRIGGER_SCHEMA = ? AND TRIGGER_NAME NOT LIKE 'dbselect\\_try\\_%' ORDER BY ACTION_ORDER", schema),
						lines(t, direct, "SELECT ROUTINE_TYPE, ROUTINE_NAME, ROUTINE_DEFINITION, DEFINER, SQL_MODE, IS_DETERMINISTIC, ROUTINE_COMMENT, CHARACTER_SET_CLIENT, COLLATION_CONNECTION FROM information_schema.ROUTINES WHERE ROUTINE_SCHEMA = ? AND ROUTINE_NAME NOT LIKE 'dbselect\\_try\\_%' ORDER BY 1, 2", schema),
						lines(t, direct, "SELECT User, Host, Routine_name, Routine_type, Proc_priv FROM mysql.procs_priv WHERE Db = ? AND Routine_name NOT LIKE 'dbselect\\_try\\_%' ORDER BY 1, 2, 3, 4", schema),
						lines(t, direct, "SELECT User, Host, Table_name, Table_priv FROM mysql.tables_priv WHERE Db = ? ORDER BY 1, 2, 3", schema),
					)
					return strings.Join(out, "\n")
				},
				Ended: func(t *testing.T) {
					for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(5 * time.Millisecond) {
						if n := lines(t, direct, "SELECT COUNT(*) FROM information_schema.PROCESSLIST WHERE USER = ?", cutter); n[0] == "0" {
							return
						} else if time.Now().After(deadline) {
							t.Fatalf("%v sessions go on: %v", n, lines(t, direct, "SHOW FULL PROCESSLIST"))
						}
					}
				},
				Between: map[string]func(string) bool{
					// Neither server takes the new one under the name of the one it drops.
					"a foreign key": func(left string) bool {
						return strings.Contains(left, "CONSTRAINT `t_f_new` FOREIGN KEY (`b`) REFERENCES `p` (`b`) ON DELETE CASCADE")
					},
					// MySQL's DROP takes the grants, which the copy beside the routine then holds.
					"a function": func(left string) bool {
						return strings.Contains(left, "x + 2") && len(lines(t, direct, "SELECT User FROM mysql.procs_priv WHERE Db = ? AND Routine_name LIKE 'dbselect\\_try\\_%' AND User = ?", schema, schema)) == 1
					},
				},
				Changes: map[string]func(context.Context, engine.DB) error{
					"a trigger":        trigger(t4("CREATE TRIGGER {s}.two AFTER INSERT ON {s}.t FOR EACH ROW SET @two = 2")),
					"a trigger's name": trigger(t4("CREATE TRIGGER {s}.dos AFTER INSERT ON {s}.t FOR EACH ROW SET @two = 2")),
					"a procedure":      enginetest.SavesRoutine(schema, "PROCEDURE pr", "SELECT 1", "SELECT 2"),
					"a function":       enginetest.SavesRoutine(schema, "FUNCTION fn", "x + 1", "x + 2"),
					"a view":           change("v", dbselectv1.TableChange_builder{SetViewQuery: new(t4("SELECT id, a FROM {s}.t WHERE a > 2"))}.Build()),
					"a primary key":    change("t", enginetest.Drops(primary, "PRIMARY"), enginetest.Adds(dbselectv1.ConstraintSpec_builder{Name: new(""), Kind: primary.Enum(), Columns: []string{"id", "a"}})),
					"a unique key":     change("t", enginetest.Drops(unique, "t_u"), enginetest.Adds(dbselectv1.ConstraintSpec_builder{Name: new("t_u"), Kind: unique.Enum(), Columns: []string{"a", "b"}})),
					"a check":          change("t", enginetest.Drops(check, "t_c"), enginetest.Adds(dbselectv1.ConstraintSpec_builder{Name: new("t_c"), Kind: check.Enum(), Check: new("a > 1")})),
					"a foreign key": change("t", enginetest.Drops(foreign, "t_f"), enginetest.Adds(dbselectv1.ConstraintSpec_builder{Name: new("t_f"), Kind: foreign.Enum(), Columns: []string{"b"},
						ReferencedSchema: new(schema), ReferencedTable: new("p"), ReferencedColumns: []string{"b"}, OnDelete: new("CASCADE")})),
					"an index": change("t", dbselectv1.TableChange_builder{DropIndex: new("t_i")}.Build(),
						dbselectv1.TableChange_builder{AddIndex: dbselectv1.IndexSpec_builder{Name: new("t_i"), Columns: []string{"note", "a"}}.Build()}.Build()),
				},
			})
		})
	}
}

// TestSilentTrigger has the network go silent as a trigger changes: the change ends, and the trigger is there.
func TestSilentTrigger(t *testing.T) {
	const schema = "dbselect_silent"
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			server.ends(t)
			raw := asRoot(t, server.env)
			messages := []int{29, 30, 31, 32, 33}
			if strings.HasPrefix(name, "MariaDB") {
				messages = []int{15, 16}
			}
			enginetest.SilentAtEach(t, Driver{}, raw, 75*time.Second, messages, func(t *testing.T, place int) (func() string, func(context.Context, engine.DB) error) {
				own := fmt.Sprintf("%s_%d", schema, place)
				_, direct := swapping(t, server.env, own)
				look := func() string {
					now := triggersOf(t, direct, own)
					if len(now) != 3 || !strings.HasPrefix(now[1], "two |") {
						t.Errorf("the triggers are %q", now)
					}
					return strings.Join(now, "\n")
				}
				return look, func(ctx context.Context, db engine.DB) error {
					_, err := edit(ctx, db, own, "two", "CREATE TRIGGER "+own+".two AFTER INSERT ON "+own+".t FOR EACH ROW SET @two = 2")
					return err
				}
			})
		})
	}
}
