package postgres

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// TestCutChanges ends each change of what PostgreSQL and CockroachDB replace at each of its messages.
func TestCutChanges(t *testing.T) {
	const schema = "dbselect_cuts"
	const (
		primary = dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY
		unique  = dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE
		foreign = dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY
		check   = dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK
	)
	replaceTrigger := func(definition string) func(context.Context, engine.DB) error {
		return func(ctx context.Context, db engine.DB) error {
			return enginetest.AlterAs(ctx, db, schema, "t", dbselectv1.TableChange_builder{ReplaceTrigger: dbselectv1.TriggerReplacement_builder{Name: new("tr"), Definition: new(definition)}.Build()}.Build())
		}
	}
	changes := map[string]func(context.Context, engine.DB) error{
		"a unique key": func(ctx context.Context, db engine.DB) error {
			return enginetest.AlterAs(ctx, db, schema, "t", enginetest.Drops(unique, "t_u"), enginetest.Adds(dbselectv1.ConstraintSpec_builder{Name: new("t_u"), Kind: unique.Enum(), Columns: []string{"a", "b"}}))
		},
		"a check": func(ctx context.Context, db engine.DB) error {
			return enginetest.AlterAs(ctx, db, schema, "t", enginetest.Drops(check, "t_c"), enginetest.Adds(dbselectv1.ConstraintSpec_builder{Name: new("t_c"), Kind: check.Enum(), Check: new("a > 1")}))
		},
		"a foreign key": func(ctx context.Context, db engine.DB) error {
			return enginetest.AlterAs(ctx, db, schema, "t", enginetest.Drops(foreign, "t_f"), enginetest.Adds(dbselectv1.ConstraintSpec_builder{Name: new("t_f"), Kind: foreign.Enum(), Columns: []string{"b"},
				ReferencedSchema: new(schema), ReferencedTable: new("p"), ReferencedColumns: []string{"b"}, OnDelete: new("CASCADE")}))
		},
		"an index": func(ctx context.Context, db engine.DB) error {
			return enginetest.AlterAs(ctx, db, schema, "t", dbselectv1.TableChange_builder{DropIndex: new("t_i")}.Build(),
				dbselectv1.TableChange_builder{AddIndex: dbselectv1.IndexSpec_builder{Name: new("t_i"), Columns: []string{"note", "a"}}.Build()}.Build())
		},
		"a view": func(ctx context.Context, db engine.DB) error {
			return enginetest.AlterAs(ctx, db, schema, "v", dbselectv1.TableChange_builder{SetViewQuery: new("SELECT id, a FROM " + schema + ".t WHERE a > 2")}.Build())
		},
	}
	for name, server := range map[string]struct {
		env     string
		make    []string
		changes map[string]func(context.Context, engine.DB) error
		// beside is a server with no transaction for it, where the new one may be left beside the old, or in its place, by
		// the name of its own that it is made under.
		beside map[string]func(left string) bool
	}{
		"PostgreSQL": {"DBSELECT_TEST_DATABASE_URL", []string{
			"CREATE FUNCTION {s}.one() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN RETURN NEW; END$$",
			"CREATE TRIGGER tr AFTER INSERT ON {s}.t FOR EACH ROW EXECUTE FUNCTION {s}.one()",
			"CREATE FUNCTION {s}.fn(x int) RETURNS int LANGUAGE sql AS 'SELECT x + 1'",
			"REVOKE ALL ON FUNCTION {s}.fn(int) FROM PUBLIC", "GRANT EXECUTE ON FUNCTION {s}.fn(int) TO pg_monitor", "COMMENT ON FUNCTION {s}.fn(int) IS 'kept'",
			"GRANT SELECT ON {s}.v TO pg_monitor", "COMMENT ON VIEW {s}.v IS 'kept'",
		}, map[string]func(context.Context, engine.DB) error{
			"a trigger":           replaceTrigger("CREATE TRIGGER tr BEFORE INSERT ON " + schema + ".t FOR EACH ROW EXECUTE FUNCTION " + schema + ".one()"),
			"a trigger's name":    replaceTrigger("CREATE TRIGGER tr2 AFTER INSERT ON " + schema + ".t FOR EACH ROW EXECUTE FUNCTION " + schema + ".one()"),
			"a function's source": enginetest.SavesRoutine(schema, "fn(integer)", "x + 1", "x + 2"),
			"a function's type":   enginetest.SavesRoutine(schema, "fn(integer)", "RETURNS integer", "RETURNS bigint"),
			"a primary key": func(ctx context.Context, db engine.DB) error {
				return enginetest.AlterAs(ctx, db, schema, "t", enginetest.Drops(primary, "t_pkey"), enginetest.Adds(dbselectv1.ConstraintSpec_builder{Name: new("t_pkey"), Kind: primary.Enum(), Columns: []string{"id", "a"}}))
			},
		}, nil},
		"CockroachDB": {"DBSELECT_TEST_COCKROACHDB_URL", nil, nil, map[string]func(string) bool{
			"a unique key":  leftBeside("t_u_new ON "),
			"a check":       leftBeside("t_c_new CHECK"),
			"a foreign key": leftBeside("t_f_new FOREIGN KEY (b) REFERENCES dbselect_cuts.p(b) ON DELETE CASCADE"),
			"an index":      leftBeside("t_i_new ON "),
		}},
	} {
		t.Run(name, func(t *testing.T) {
			if server.beside != nil {
				enginetest.EveryVersion(t)
			}
			raw := os.Getenv(server.env)
			if raw == "" {
				t.Skipf("%s is not set", server.env)
			}
			raw += map[bool]string{true: "&", false: "?"}[strings.Contains(raw, "?")] + "sslmode=disable"
			raw = strings.Replace(raw, "sslmode=disable&sslmode=disable", "sslmode=disable", 1)
			direct := enginetest.OpenURL(t, Driver{}, raw)
			pool := poolOf(direct)
			drop := "DROP SCHEMA IF EXISTS " + schema + " CASCADE"
			run := func(t *testing.T, stmts ...string) {
				t.Helper()
				for _, st := range stmts {
					if _, err := pool.Exec(context.WithoutCancel(t.Context()), strings.ReplaceAll(st, "{s}", schema)); err != nil {
						t.Fatalf("%s: %v", st, err)
					}
				}
			}
			t.Cleanup(func() { run(t, drop) })
			all := map[string]func(context.Context, engine.DB) error{}
			for _, from := range []map[string]func(context.Context, engine.DB) error{changes, server.changes} {
				for name, change := range from {
					all[name] = change
				}
			}
			look := []string{
				"SELECT conname || ' ' || pg_get_constraintdef(c.oid) || ' ' || convalidated FROM pg_constraint c JOIN pg_namespace n ON n.oid = connamespace WHERE nspname = $1 ORDER BY 1",
				"SELECT indexdef FROM pg_indexes WHERE schemaname = $1 ORDER BY 1",
				"SELECT pg_get_viewdef(c.oid) || ' ' || COALESCE(relacl::text, '') || ' ' || COALESCE(obj_description(c.oid, 'pg_class'), '') FROM pg_class c JOIN pg_namespace n ON n.oid = relnamespace WHERE nspname = $1 AND relkind = 'v'",
			}
			if name == "PostgreSQL" {
				look = append(look,
					"SELECT pg_get_triggerdef(g.oid) || tgenabled::text FROM pg_trigger g JOIN pg_class c ON c.oid = tgrelid JOIN pg_namespace n ON n.oid = relnamespace WHERE nspname = $1 AND NOT tgisinternal ORDER BY 1",
					"SELECT pg_get_functiondef(p.oid) || COALESCE(proacl::text, '') || COALESCE(obj_description(p.oid, 'pg_proc'), '') || proowner::regrole FROM pg_proc p JOIN pg_namespace n ON n.oid = pronamespace WHERE nspname = $1 ORDER BY 1")
			}
			ended := "SELECT count(*) FROM pg_stat_activity WHERE application_name = 'dbselect/cut'"
			if name == "CockroachDB" {
				ended = "SELECT count(*) FROM crdb_internal.cluster_sessions WHERE application_name = 'dbselect/cut' AND status <> 'CLOSED'"
			}
			enginetest.CutAtEach(t, enginetest.Cuts{
				Driver: Driver{}, URL: raw, Changes: all, Between: server.beside,
				Make: func(t *testing.T) {
					run(t, drop, "CREATE SCHEMA {s}", "CREATE TABLE {s}.p (a int PRIMARY KEY, b int NOT NULL, CONSTRAINT p_b UNIQUE (b))",
						"CREATE TABLE {s}.t (id int NOT NULL, a int NOT NULL, b int NOT NULL, note varchar(40), CONSTRAINT t_pkey PRIMARY KEY (id), CONSTRAINT t_u UNIQUE (a), CONSTRAINT t_c CHECK (a > 0), CONSTRAINT t_f FOREIGN KEY (b) REFERENCES {s}.p (a) ON DELETE CASCADE)",
						"CREATE INDEX t_i ON {s}.t (note)", "INSERT INTO {s}.p VALUES (1, 1)", "INSERT INTO {s}.t VALUES (1, 2, 1, 'x')",
						"CREATE VIEW {s}.v AS SELECT id, a FROM {s}.t WHERE a > 1")
					run(t, server.make...)
				},
				Look: func(t *testing.T) string {
					var out []string
					for _, query := range look {
						rows, err := pool.Query(context.WithoutCancel(t.Context()), query, schema)
						if err != nil {
							t.Fatal(err)
						}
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
					}
					return strings.Join(out, "\n")
				},
				Ended: func(t *testing.T) {
					for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(5 * time.Millisecond) {
						var n int
						if err := pool.QueryRow(context.WithoutCancel(t.Context()), ended).Scan(&n); err != nil {
							t.Fatal(err)
						}
						if n == 0 {
							return
						}
						if time.Now().After(deadline) {
							t.Fatalf("%d sessions go on", n)
						}
					}
				},
			})
		})
	}
}

func leftBeside(whole string) func(string) bool {
	return func(left string) bool { return strings.Contains(left, whole) }
}

func poolOf(db engine.DB) *asking {
	if d, ok := db.(*Cockroach); ok {
		return d.pool
	}
	return db.(*PostgreSQL).pool
}
