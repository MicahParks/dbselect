package mysql

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

const swapSchema = "dbselect_swaps"

// swapping makes a table with three triggers that fire one after another. The second is another login's, and was made in
// a session of its own sql_mode, character set, and collation.
func swapping(t *testing.T, env, schema string) (engine.DB, *sql.DB) {
	t.Helper()
	db := enginetest.OpenURL(t, Driver{}, asRoot(t, env))
	app := schema + "_app"
	drop := []string{"DROP DATABASE IF EXISTS " + schema, "DROP USER IF EXISTS '" + app + "'@'%'"}
	enginetest.Exec(t, db, drop...)
	t.Cleanup(func() { enginetest.Exec(t, db, drop...) })
	log := func(w string) string { return "INSERT INTO " + schema + ".log (w, id) VALUES ('" + w + "', NEW.id)" }
	enginetest.Exec(t, db,
		"CREATE DATABASE "+schema+" DEFAULT CHARACTER SET utf8mb4",
		"CREATE USER '"+app+"'@'%' IDENTIFIED BY 'swaps_App1'",
		"GRANT ALL ON "+schema+".* TO '"+app+"'@'%'",
		"CREATE TABLE "+schema+".t (id INT AUTO_INCREMENT PRIMARY KEY, note VARCHAR(40))",
		"CREATE TABLE "+schema+".other (id INT)",
		"CREATE TABLE "+schema+".log (n INT AUTO_INCREMENT PRIMARY KEY, w VARCHAR(40), id INT)",
		"CREATE TRIGGER "+schema+".one AFTER INSERT ON "+schema+".t FOR EACH ROW "+log("one"),
		"CREATE TRIGGER "+schema+".three AFTER INSERT ON "+schema+".t FOR EACH ROW "+log("three"),
		"SET SESSION sql_mode = 'ANSI_QUOTES,PIPES_AS_CONCAT', character_set_client = latin1, collation_connection = latin1_german1_ci",
		"CREATE DEFINER = '"+app+"'@'%' TRIGGER "+schema+".two AFTER INSERT ON "+schema+".t FOR EACH ROW FOLLOWS one "+log("t' || 'wo"),
	)
	return db, dbOf(db).db
}

// triggersOf is all that the server keeps of a table's triggers but when they were made, in the order they fire in.
func triggersOf(t *testing.T, db *sql.DB, schema string) []string {
	t.Helper()
	rows, err := db.QueryContext(context.WithoutCancel(t.Context()), `
SELECT CONCAT_WS(' | ', TRIGGER_NAME, ACTION_TIMING, EVENT_MANIPULATION, ACTION_STATEMENT, DEFINER, SQL_MODE, CHARACTER_SET_CLIENT, COLLATION_CONNECTION)
FROM information_schema.TRIGGERS WHERE EVENT_OBJECT_SCHEMA = ? AND EVENT_OBJECT_TABLE = 't' ORDER BY EVENT_MANIPULATION, ACTION_TIMING, ACTION_ORDER`, schema)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		out = append(out, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// edit replaces a trigger of t as the Structure tab does, and returns what was planned.
func edit(ctx context.Context, db engine.DB, schema, name, definition string) ([]engine.Statement, error) {
	change := dbselectv1.TableChange_builder{ReplaceTrigger: dbselectv1.TriggerReplacement_builder{Name: new(name), Definition: new(definition)}.Build()}.Build()
	stmts, err := db.(engine.TableAlterer).PlanAlter(ctx, schema, "t", []*dbselectv1.TableChange{change})
	if err != nil {
		return stmts, err
	}
	_, err = db.(engine.DDLApplier).ApplyDDL(ctx, stmts)
	return stmts, err
}

// compared is edit as Schema compare has it.
func compared(ctx context.Context, db engine.DB, schema, name, definition string) ([]engine.Statement, error) {
	change := dbselectv1.TableChange_builder{ReplaceTrigger: dbselectv1.TriggerReplacement_builder{Name: new(name), Definition: new(definition)}.Build()}.Build()
	alter := dbselectv1.TableChanges_builder{Name: new("t"), Changes: []*dbselectv1.TableChange{change}}.Build()
	stmts, err := engine.PlanSchema(ctx, db, schema, []*dbselectv1.SchemaChange{dbselectv1.SchemaChange_builder{AlterTable: alter}.Build()})
	if err != nil {
		return stmts, err
	}
	_, err = engine.ApplySchema(ctx, db, db.(engine.DDLApplier), stmts)
	return stmts, err
}

func TestReplacedTrigger(t *testing.T) {
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			db, raw := swapping(t, server.env, swapSchema)
			app := "| " + swapSchema + "_app@% | "
			create := func(rest string) string { return "CREATE TRIGGER " + swapSchema + ".two " + rest }
			after := "AFTER INSERT ON " + swapSchema + ".t FOR EACH ROW "
			was := triggersOf(t, raw, swapSchema)
			if len(was) != 3 || !strings.HasPrefix(was[1], "two |") || !strings.Contains(was[1], app) || !strings.HasSuffix(was[1], "| latin1 | latin1_german1_ci") {
				t.Fatalf("made %q", was)
			}
			for name, test := range map[string]struct {
				definition, refused string
				line                int
			}{
				"a syntax error":                      {create("\n" + after + "\nSELEKT 1"), "SQL syntax", 3},
				"a column that is not there":          {create(after + "INSERT INTO log (w) VALUES (NEW.gone)"), "Unknown column 'gone' in 'NEW'", 0},
				"a trigger that is not there":         {create(after + "FOLLOWS gone INSERT INTO log (w) VALUES ('x')"), "gone", 0},
				"a table that is not there":           {create("AFTER INSERT ON " + swapSchema + ".gone FOR EACH ROW INSERT INTO log (w) VALUES ('x')"), "gone", 0},
				"another statement in a body":         {create(after + "SET @x = 1; DROP TABLE " + swapSchema + ".other"), "a trigger is one", 0},
				"another statement in a code comment": {create(after + "SET @x = 1 /*! ; DROP TABLE " + swapSchema + ".other */"), "SQL syntax", 1},
				"a name that another has":             {"CREATE TRIGGER " + swapSchema + ".one " + after + "SET @x = 1", "one", 0},
				"a comment that never ends":           {create(after + "SET @x = 1 /* "), "", 0},
			} {
				refusal := func(t *testing.T, save func(context.Context, engine.DB, string, string, string) ([]engine.Statement, error)) {
					stmts, err := save(t.Context(), db, swapSchema, "two", test.definition)
					if err == nil || !strings.Contains(err.Error(), test.refused) {
						t.Errorf("refused by %v, want %q, of %v", err, test.refused, engine.Displays(stmts))
					}
					if refused, ok := errors.AsType[*engine.RoutineRefused](err); test.line > 0 && (!ok || refused.Line != test.line) {
						t.Errorf("refused at %v, want line %d", refused, test.line)
					}
					if now := triggersOf(t, raw, swapSchema); !slices.Equal(now, was) {
						t.Errorf("the triggers were\n%s\nand are\n%s", strings.Join(was, "\n"), strings.Join(now, "\n"))
					}
				}
				t.Run(name, func(t *testing.T) { refusal(t, edit) })
				t.Run(name+", compared", func(t *testing.T) { refusal(t, compared) })
			}

			t.Run("replaced", func(t *testing.T) {
				stmts, err := edit(t.Context(), db, swapSchema, "two", "-- grüße\n"+create("\n"+after+"BEGIN INSERT INTO log (w, id) VALUES ('tw' || 'o', NEW.id); END"))
				if err != nil {
					t.Fatalf("%v: %v", err, engine.Displays(stmts))
				}
				if warned := engine.Warnings(stmts); len(warned) > 0 {
					t.Errorf("it warned %q", warned)
				}
				want := slices.Clone(was)
				want[1] = strings.Replace(want[1], "INSERT INTO "+swapSchema+".log (w, id) VALUES ('t' || 'wo', NEW.id)", "BEGIN INSERT INTO log (w, id) VALUES ('tw' || 'o', NEW.id); END", 1)
				if now := triggersOf(t, raw, swapSchema); !slices.Equal(now, want) {
					t.Errorf("the triggers are\n%s\nwant\n%s", strings.Join(now, "\n"), strings.Join(want, "\n"))
				}
			})

			t.Run("a copy that a stopped server left", func(t *testing.T) {
				before := triggersOf(t, raw, swapSchema)
				enginetest.Exec(t, db, "CREATE TRIGGER "+swapSchema+"."+trialPrefix+"0a1b2c3d "+after+"SET @x = 1")
				for _, name := range [][2]string{{"three", "tres"}, {"tres", "three"}} {
					if _, err := edit(t.Context(), db, swapSchema, name[0], "CREATE TRIGGER "+swapSchema+"."+name[1]+" "+after+"INSERT INTO "+swapSchema+".log (w, id) VALUES ('three', NEW.id)"); err != nil {
						t.Fatal(err)
					}
				}
				if now := triggersOf(t, raw, swapSchema); len(now) != len(before) {
					t.Errorf("%d triggers were there, and now %q", len(before), now)
				}
			})

			t.Run("text that its character set lacks", func(t *testing.T) {
				if _, err := edit(t.Context(), db, swapSchema, "two", create(after+"INSERT INTO log (w, id) VALUES ('二', NEW.id)")); err != nil {
					t.Fatal(err)
				}
				now := triggersOf(t, raw, swapSchema)
				if len(now) != 3 || !strings.Contains(now[1], "VALUES ('二', NEW.id) "+app+"ANSI_QUOTES") && !strings.Contains(now[1], "VALUES ('二', NEW.id) "+app+"PIPES") || !strings.Contains(now[1], "| utf8mb4 | utf8mb4_") {
					t.Errorf("the triggers are %q", now)
				}
			})

			t.Run("another name and another event", func(t *testing.T) {
				if _, err := edit(t.Context(), db, swapSchema, "one", "CREATE TRIGGER "+swapSchema+".uno BEFORE INSERT ON "+swapSchema+".t FOR EACH ROW SET NEW.note = 'uno'"); err != nil {
					t.Fatal(err)
				}
				if _, err := edit(t.Context(), db, swapSchema, "two", "CREATE TRIGGER dos "+strings.Replace(after, swapSchema+".", "", 1)+"INSERT INTO log (w, id) VALUES ('dos', NEW.id)"); err != nil {
					t.Fatal(err)
				}
				var names []string
				for _, line := range triggersOf(t, raw, swapSchema) {
					names = append(names, strings.Join(strings.SplitN(line, " | ", 4)[:3], " "))
					if strings.Contains(line, ";") {
						t.Errorf("the statement grew: %q", line)
					}
				}
				slices.Sort(names)
				if want := []string{"dos AFTER INSERT", "three AFTER INSERT", "uno BEFORE INSERT"}; !slices.Equal(names, want) {
					t.Errorf("the triggers are %q, want %q", names, want)
				}
				enginetest.Exec(t, db, "INSERT INTO "+swapSchema+".t (note) VALUES ('x')")
				if fired := firedFor(t, raw, swapSchema, 1); fired != "dos three" {
					t.Errorf("fired %q", fired)
				}
			})
		})
	}
}

// firedFor is what fired for a row, in its order.
func firedFor(t *testing.T, db *sql.DB, schema string, id int) string {
	t.Helper()
	var fired sql.NullString
	if err := db.QueryRowContext(t.Context(), "SELECT GROUP_CONCAT(w ORDER BY n SEPARATOR ' ') FROM "+schema+".log WHERE id = ?", id).Scan(&fired); err != nil {
		t.Fatal(err)
	}
	return fired.String
}

// TestReplacedTriggerLogins replaces another login's trigger as one that may not name it, nor lock the table.
func TestReplacedTriggerLogins(t *testing.T) {
	const schema = "dbselect_swap_logins"
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			db, raw := swapping(t, server.env, schema)
			for grants, test := range map[string]struct {
				name     string
				warnings []string
			}{
				"SELECT, INSERT, TRIGGER, LOCK TABLES": {"two", []string{"it will run with those of " + schema + "_dev@%"}},
				"SELECT, INSERT, TRIGGER":              {"dos", []string{"it will run with those of " + schema + "_dev@%", "may not lock the table"}},
			} {
				t.Run(grants, func(t *testing.T) {
					drop := "DROP USER IF EXISTS '" + schema + "_dev'@'%'"
					enginetest.Exec(t, db, drop, "CREATE USER '"+schema+"_dev'@'%' IDENTIFIED BY 'swaps_Dev1'", "GRANT "+grants+" ON "+schema+".* TO '"+schema+"_dev'@'%'",
						"ALTER TABLE "+schema+".t COMMENT = ''", "DROP TRIGGER IF EXISTS "+schema+".dos", "DROP TRIGGER IF EXISTS "+schema+".two",
						"CREATE DEFINER = '"+schema+"_app'@'%' TRIGGER "+schema+".two AFTER INSERT ON "+schema+".t FOR EACH ROW FOLLOWS one SET @x = 1")
					t.Cleanup(func() { enginetest.Exec(t, db, drop) })
					at, err := url.Parse(enginetest.As(t, os.Getenv(server.env), schema+"_dev", "swaps_Dev1"))
					if err != nil {
						t.Fatal(err)
					}
					at.Path = "/" + schema
					dev := enginetest.OpenURL(t, Driver{}, at.String())
					stmts, err := edit(t.Context(), dev, schema, "two", "CREATE TRIGGER "+schema+"."+test.name+" AFTER INSERT ON "+schema+".t FOR EACH ROW SET @x = 2")
					if err != nil {
						t.Fatalf("%v: %v", err, engine.Displays(stmts))
					}
					warned := engine.Warnings(stmts)
					if len(warned) != len(test.warnings) {
						t.Errorf("it warned %q, want %q", warned, test.warnings)
					}
					for i, want := range test.warnings[:min(len(warned), len(test.warnings))] {
						if !strings.Contains(warned[i], want) {
							t.Errorf("it warned %q, want %q", warned[i], want)
						}
					}
					now := triggersOf(t, raw, schema)
					if len(now) != 3 || !strings.HasPrefix(now[1], test.name+" | AFTER | INSERT | SET @x = 2 | "+schema+"_dev@%") {
						t.Errorf("the triggers are %q", now)
					}
				})
			}
		})
	}
}

// TestReplacedViewDefiner replaces the query of a view, which runs with its definer's rights.
func TestReplacedViewDefiner(t *testing.T) {
	const schema = "dbselect_swap_views"
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			db, raw := swapping(t, server.env, schema)
			dev := schema + "_dev"
			drop := "DROP USER IF EXISTS '" + dev + "'@'%'"
			enginetest.Exec(t, db, drop, "CREATE USER '"+dev+"'@'%' IDENTIFIED BY 'swaps_Dev1'", "GRANT ALL ON "+schema+".* TO '"+dev+"'@'%'")
			t.Cleanup(func() { enginetest.Exec(t, db, drop) })
			at, err := url.Parse(enginetest.As(t, os.Getenv(server.env), dev, "swaps_Dev1"))
			if err != nil {
				t.Fatal(err)
			}
			at.Path = "/" + schema
			for _, test := range []struct {
				what, definer, want string
				db                  engine.DB
				warned              bool
			}{
				{"a login that may name it", schema + "_app@%", schema + "_app@%", db, false},
				{"its own", dev + "@%", dev + "@%", enginetest.OpenURL(t, Driver{}, at.String()), false},
				{"a login that may not", schema + "_app@%", dev + "@%", enginetest.OpenURL(t, Driver{}, at.String()), true},
			} {
				t.Run(test.what, func(t *testing.T) {
					account, _ := accountOf(test.definer)
					enginetest.Exec(t, db, "CREATE OR REPLACE ALGORITHM = MERGE DEFINER = "+account+" SQL SECURITY DEFINER VIEW "+schema+".v AS SELECT id FROM "+schema+".t WHERE id > 0 WITH LOCAL CHECK OPTION")
					change := dbselectv1.TableChange_builder{SetViewQuery: new("SELECT id FROM " + schema + ".t WHERE id > 1")}.Build()
					stmts, err := test.db.(engine.TableAlterer).PlanAlter(t.Context(), schema, "v", []*dbselectv1.TableChange{change})
					if err != nil {
						t.Fatal(err)
					}
					if _, err := test.db.(engine.DDLApplier).ApplyDDL(t.Context(), stmts); err != nil {
						t.Fatal(err)
					}
					if warned := engine.Warnings(stmts); len(warned) > 0 != test.warned {
						t.Errorf("it warned %q", warned)
					}
					var definer, security, check, definition string
					if err := raw.QueryRow("SELECT DEFINER, SECURITY_TYPE, CHECK_OPTION, VIEW_DEFINITION FROM information_schema.VIEWS WHERE TABLE_SCHEMA = ?", schema).Scan(&definer, &security, &check, &definition); err != nil {
						t.Fatal(err)
					}
					if definer != test.want || security != "DEFINER" || check != "LOCAL" || !strings.Contains(definition, "> 1") {
						t.Errorf("the view is of %s, want %s: %s, %s, %s", definer, test.want, security, check, definition)
					}
				})
			}
		})
	}
}

// TestNamesSystemUser asks as a login that may name others, and not the system's own.
func TestNamesSystemUser(t *testing.T) {
	const schema = "dbselect_swap_names"
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if strings.HasPrefix(name, "MariaDB") {
				t.Skip("MariaDB has no system users")
			}
			db, _ := swapping(t, server.env, schema)
			dev := schema + "_dev"
			drop := "DROP USER IF EXISTS '" + dev + "'@'%'"
			enginetest.Exec(t, db, drop, "CREATE USER '"+dev+"'@'%' IDENTIFIED BY 'swaps_Dev1'", "GRANT SUPER, SELECT ON *.* TO '"+dev+"'@'%'")
			t.Cleanup(func() { enginetest.Exec(t, db, drop) })
			at, err := url.Parse(enginetest.As(t, os.Getenv(server.env), dev, "swaps_Dev1"))
			if err != nil {
				t.Fatal(err)
			}
			at.Path = "/" + schema
			d := dbOf(enginetest.OpenURL(t, Driver{}, at.String()))
			conn, err := d.db.Conn(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = conn.Close() }()
			for definer, want := range map[string]bool{"root@%": false, schema + "_app@%": true, "nobody@nowhere": false} {
				if got, err := d.mayName(t.Context(), conn, definer); err != nil || got != want {
					t.Errorf("%s: %t, %v", definer, got, err)
				}
			}
		})
	}
}

// TestReplacedTriggerMisses writes rows all along while a trigger is replaced again and again: it fires once for each.
func TestReplacedTriggerMisses(t *testing.T) {
	const schema = "dbselect_swap_rows"
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			server.ends(t)
			db, raw := swapping(t, server.env, schema)
			for what, names := range map[string][]string{"in place": {"two", "two"}, "by another name": {"two", "dos"}} {
				ctx, stop := context.WithCancel(t.Context())
				var writers sync.WaitGroup
				for range 3 {
					writers.Go(func() {
						for ctx.Err() == nil {
							if _, err := raw.ExecContext(t.Context(), "INSERT INTO "+schema+".t (note) VALUES ('x')"); err != nil {
								t.Error(err)
								return
							}
						}
					})
				}
				for i := range 20 {
					definition := fmt.Sprintf("CREATE TRIGGER %s.%s AFTER INSERT ON %s.t FOR EACH ROW INSERT INTO log (w, id) VALUES ('two', NEW.id + 0 * %d)", schema, names[(i+1)%2], schema, i)
					if _, err := edit(t.Context(), db, schema, names[i%2], definition); err != nil {
						t.Error(err)
						break
					}
				}
				stop()
				writers.Wait()
				var rows, missed int
				if err := raw.QueryRowContext(t.Context(), "SELECT COUNT(*), COALESCE(SUM(n <> 1), 0) FROM (SELECT t.id, SUM(COALESCE(l.w, '') = 'two') AS n FROM "+schema+".t t LEFT JOIN "+schema+".log l ON l.id = t.id GROUP BY t.id) fired").Scan(&rows, &missed); err != nil {
					t.Fatal(err)
				}
				if rows < 20 || missed > 0 {
					t.Errorf("%s: of %d rows %d did not fire it once", what, rows, missed)
				}
			}
		})
	}
}

// swapChild is the environment of TestReplacedTriggerKilled's other process: the server's URL.
const swapChild = "DBSELECT_TEST_SWAP_CHILD"

// TestReplacedTriggerKilled kills the app at any moment of a trigger's replacement: the next to look finds the trigger.
func TestReplacedTriggerKilled(t *testing.T) {
	const schema = "dbselect_swap_kill"
	if raw := os.Getenv(swapChild); raw != "" {
		db := enginetest.OpenURL(t, Driver{}, raw)
		for i := 0; ; i++ {
			names := []string{"two", "dos"}
			definition := fmt.Sprintf("CREATE TRIGGER %s.%s AFTER INSERT ON %s.t FOR EACH ROW SET @x = %d", schema, names[(i+1)%2], schema, i)
			if _, err := edit(t.Context(), db, schema, names[i%2], definition); err != nil {
				t.Fatal(err)
			}
		}
	}
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			server.ends(t)
			db, raw := swapping(t, server.env, schema)
			for round := range 25 {
				enginetest.Exec(t, db, "DROP TRIGGER IF EXISTS "+schema+".dos", "DROP TRIGGER IF EXISTS "+schema+".two", "CREATE TRIGGER "+schema+".two AFTER INSERT ON "+schema+".t FOR EACH ROW SET @x = 1")
				kill(t, server.env, schema, raw)
				now := triggersOf(t, raw, schema)
				if !slices.ContainsFunc(now, func(line string) bool { return strings.HasPrefix(line, "two |") || strings.HasPrefix(line, "dos |") }) {
					t.Errorf("round %d: the app was killed and the table has %d triggers, neither the old one nor the new", round, len(now))
				}
			}
		})
	}
}

// TestReplacedTriggerCut ends the sessions that change a trigger, each at some statement: it must be there.
func TestReplacedTriggerCut(t *testing.T) {
	const schema = "dbselect_swap_cut"
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			server.ends(t)
			db, _ := swapping(t, server.env, schema)
			// A session of the other's pool may be ended late, in a later statement.
			raw := dbOf(enginetest.OpenURL(t, Driver{}, asRoot(t, server.env))).db
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan int)
			go func() {
				cut := 0
				defer func() { done <- cut }()
				for ctx.Err() == nil {
					var id int64
					if err := raw.QueryRowContext(ctx, "SELECT ID FROM information_schema.PROCESSLIST WHERE ID <> CONNECTION_ID() AND INFO LIKE '%CREATE%TRIGGER%"+schema+"%' AND INFO NOT LIKE '%PROCESSLIST%' AND INFO NOT LIKE '%information_schema.TRIGGERS%' LIMIT 1").Scan(&id); err != nil {
						continue
					}
					kind := "CONNECTION"
					if cut%2 == 1 {
						kind = "QUERY"
					}
					if _, err := raw.ExecContext(ctx, fmt.Sprintf("KILL %s %d", kind, id)); err == nil {
						cut++
					}
				}
			}()
			for i := range 60 {
				_, err := edit(t.Context(), db, schema, "two", fmt.Sprintf("CREATE TRIGGER %s.two AFTER INSERT ON %s.t FOR EACH ROW SET @x = %d", schema, schema, i))
				if _, lost := errors.AsType[*engine.RoutineLost](err); lost {
					t.Errorf("edit %d: %v", i, err)
				}
				names := ""
				for _, line := range triggersOf(t, raw, schema) {
					name, _, _ := strings.Cut(line, " ")
					names += name + " "
				}
				if names != "one two three " {
					t.Fatalf("edit %d: the triggers are %s after %v", i, names, err)
				}
			}
			cancel()
			t.Logf("%d sessions ended", <-done)
		})
	}
}

// beginIn is the server's URL for a login, with a schema to begin in.
func beginIn(t *testing.T, env, schema string) string {
	t.Helper()
	at, err := url.Parse(asRoot(t, env))
	if err != nil {
		t.Fatal(err)
	}
	at.Path = "/" + schema
	return at.String()
}

// kill runs this test in a process of its own, which changes the schema without end, and kills it at some moment. It
// returns once the server has run what it was sent.
func kill(t *testing.T, env, schema string, raw *sql.DB) {
	t.Helper()
	test, _, _ := strings.Cut(t.Name(), "/")
	child := exec.Command(os.Args[0], "-test.run=^"+test+"$")
	child.Env = append(os.Environ(), swapChild+"="+beginIn(t, env, schema))
	var said bytes.Buffer
	child.Stdout, child.Stderr = &said, &said
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Duration(300+rand.IntN(500)) * time.Millisecond)
	_ = child.Process.Kill()
	_ = child.Wait()
	if strings.Contains(said.String(), "FAIL") {
		t.Fatalf("the other process says %s", said.String())
	}
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		var running int
		if err := raw.QueryRow("SELECT COUNT(*) FROM information_schema.PROCESSLIST WHERE DB = ?", schema).Scan(&running); err != nil {
			t.Fatal(err)
		}
		if running == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d sessions of the process that was killed go on", running)
		}
	}
}

// TestAlterRoutineKilled kills the app while it changes a procedure: it must be there, with its grant.
func TestAlterRoutineKilled(t *testing.T) {
	const schema = "dbselect_swap_routine"
	if raw := os.Getenv(swapChild); raw != "" {
		db := enginetest.OpenURL(t, Driver{}, raw)
		for i := 0; ; i++ {
			change := func(source string) string {
				head, _, _ := strings.Cut(source, "SELECT")
				return head + fmt.Sprintf("SELECT %d; END", i)
			}
			if _, err := enginetest.SaveRoutine(t, db, schema, "PROCEDURE kept", routineSource, change); err != nil {
				t.Fatal(err)
			}
		}
	}
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			server.ends(t)
			db, raw := swapping(t, server.env, schema)
			login := "'" + schema + "'@'%'"
			enginetest.Exec(t, db, "DROP USER IF EXISTS "+login, "CREATE USER "+login+" IDENTIFIED BY 'dbselect'")
			t.Cleanup(func() { enginetest.Exec(t, db, "DROP USER IF EXISTS "+login) })
			for round := range 25 {
				enginetest.Exec(t, db, "DROP PROCEDURE IF EXISTS "+schema+".kept", "CREATE PROCEDURE "+schema+".kept() BEGIN SELECT 0; END", "GRANT EXECUTE ON PROCEDURE "+schema+".kept TO "+login)
				kill(t, server.env, schema, raw)
				var there, granted int
				if err := raw.QueryRow("SELECT (SELECT COUNT(*) FROM information_schema.ROUTINES WHERE ROUTINE_SCHEMA = ? AND ROUTINE_NAME = 'kept'), (SELECT COUNT(*) FROM mysql.procs_priv WHERE Db = ? AND Routine_name = 'kept')", schema, schema).Scan(&there, &granted); err != nil {
					t.Fatal(err)
				}
				if there != 1 || granted != 1 {
					t.Errorf("round %d: the app was killed and %d procedures and %d grants are left", round, there, granted)
				}
			}
		})
	}
}
