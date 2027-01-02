package mysql

import (
	"database/sql"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// A session that is not strict cuts a value to fit a column's new type. A structure change refuses it there, a file's
// too, and leaves the session, and the sql_mode a trigger keeps, as they were.
func TestChangeLoose(t *testing.T) {
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			server.ends(t)
			raw := os.Getenv(server.env)
			if raw == "" {
				t.Skipf("%s is not set", server.env)
			}
			// One connection, so that the session a change runs in is the one set here.
			opened, err := Driver{}.Open(t.Context(), engine.Params{URL: raw, PoolSize: 1, ConnectTimeout: 10 * time.Second})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(opened.Close)
			db := opened.(interface {
				engine.SchemaComparer
				engine.DB
				pool() *sql.DB
			})
			exec := func(statements ...string) {
				t.Helper()
				for _, s := range statements {
					if _, err := db.pool().ExecContext(t.Context(), s); err != nil {
						t.Fatalf("%s: %v", s, err)
					}
				}
			}
			read := func(query string) string {
				t.Helper()
				var out sql.NullString
				if err := db.pool().QueryRowContext(t.Context(), query).Scan(&out); err != nil {
					t.Fatalf("%s: %v", query, err)
				}
				return out.String
			}
			exec("SET SESSION sql_mode = ''")
			t.Cleanup(func() { enginetest.Try(t, opened, "DROP TABLE IF EXISTS change_loose") })
			reset := func() {
				t.Helper()
				exec("DROP TABLE IF EXISTS change_loose", "CREATE TABLE change_loose (id int, n int, v varchar(20), missing int)", "INSERT INTO change_loose VALUES (1, 300, 'longer than three', NULL)")
			}
			alter := func(c *dbselectv1.AlterColumn) *dbselectv1.TableChange {
				return dbselectv1.TableChange_builder{AlterColumn: c}.Build()
			}
			trigger := dbselectv1.TableChange_builder{AddTrigger: new("CREATE TRIGGER change_loose_t BEFORE INSERT ON change_loose FOR EACH ROW SET NEW.id = 2")}.Build()
			for what, test := range map[string]struct {
				change  *dbselectv1.AlterColumn
				refused string
			}{
				"a number past its new type": {dbselectv1.AlterColumn_builder{Name: new("n"), DataType: new("tinyint")}.Build(), "'n'"},
				"text past its new length":   {dbselectv1.AlterColumn_builder{Name: new("v"), DataType: new("varchar(3)")}.Build(), "'v'"},
				"a NULL":                     {dbselectv1.AlterColumn_builder{Name: new("missing"), Nullable: new(false)}.Build(), ""},
				"a value that fits":          {dbselectv1.AlterColumn_builder{Name: new("n"), DataType: new("smallint")}.Build(), "none"},
			} {
				changes := []*dbselectv1.TableChange{alter(test.change), trigger}
				schemaChanges := []*dbselectv1.SchemaChange{dbselectv1.SchemaChange_builder{AlterTable: dbselectv1.TableChanges_builder{Name: new("change_loose"), Changes: changes}.Build()}.Build()}
				for way, run := range map[string]func(t *testing.T) ([]engine.Statement, error){
					"structure": func(t *testing.T) ([]engine.Statement, error) {
						stmts, err := engine.PlanAlterAround(t.Context(), db, schema, "change_loose", changes, nil)
						if err != nil {
							t.Fatal(err)
						}
						applied, err := db.ApplyDDL(t.Context(), stmts)
						if err != nil && engine.StaysApplied(stmts, applied) != 0 {
							t.Errorf("%d statements are said to stay", applied)
						}
						return stmts, err
					},
					"compare": func(t *testing.T) ([]engine.Statement, error) {
						stmts, err := engine.PlanSchema(t.Context(), db, schema, schemaChanges)
						if err != nil {
							t.Fatal(err)
						}
						_, err = engine.ApplySchema(t.Context(), db, db, stmts)
						return stmts, err
					},
					"file": func(t *testing.T) ([]engine.Statement, error) {
						r, err := db.Relation(t.Context(), schema, "change_loose")
						if err != nil {
							t.Fatal(err)
						}
						now := &engine.SchemaSnapshot{Schema: schema, Relations: []*dbselectv1.RelationDetails{r}}
						offline, err := Driver{}.Offline(t.Context(), db.Info().Engine, db.Info().ServerVersion, &engine.Blueprint{Now: now, Becomes: now})
						if err != nil {
							t.Fatal(err)
						}
						stmts, err := engine.PlanSchema(t.Context(), offline, schema, schemaChanges)
						if err != nil {
							t.Fatal(err)
						}
						for _, st := range stmts {
							if _, err := db.pool().ExecContext(t.Context(), st.SQL); err != nil {
								exec(restoreModes)
								return stmts, err
							}
						}
						return stmts, nil
					},
				} {
					t.Run(what+", "+way, func(t *testing.T) {
						reset()
						stmts, err := run(t)
						var plan []string
						for _, st := range stmts {
							plan = append(plan, st.SQL)
						}
						if !slices.Contains(plan, strictModes) && !slices.Contains(plan, fileModes) {
							t.Errorf("the session is not made strict by %q", plan)
						}
						if test.refused == "none" {
							if err != nil {
								t.Fatalf("%v by %q", err, plan)
							}
							if mode := read("SELECT SQL_MODE FROM information_schema.TRIGGERS WHERE TRIGGER_SCHEMA = DATABASE() AND TRIGGER_NAME = 'change_loose_t'"); mode != "" {
								t.Errorf("the trigger keeps the sql_mode %q", mode)
							}
						} else if err == nil || !strings.Contains(err.Error(), test.refused) {
							t.Errorf("refused by %v, want %s, by %q", err, test.refused, plan)
						}
						if got := read("SELECT CONCAT_WS(',', n, v, missing IS NULL) FROM change_loose"); got != "300,longer than three,1" {
							t.Errorf("the row is now %q", got)
						}
						if mode := read("SELECT @@SESSION.sql_mode"); mode != "" {
							t.Errorf("the session's sql_mode is now %q", mode)
						}
					})
				}
			}
		})
	}
}
