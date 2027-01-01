package mysql

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// TestKeyChanges applies every difference of two databases, and looks at what is left where the server refuses one.
func TestKeyChanges(t *testing.T) {
	t.Parallel()
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			server.ends(t)
			raw := os.Getenv(server.env)
			if raw == "" {
				t.Skipf("%s is not set", server.env)
			}
			db := enginetest.OpenURL(t, Driver{}, enginetest.As(t, raw, "root", "dbselect"))
			for name, test := range map[string]struct {
				source, target []string
				// refused is part of what the server refuses it with, or planned of what the plan does, and keeps the keys and
				// indexes of the table t that are left.
				refused, planned string
				keeps            string
			}{
				"a primary key that rows repeat": {
					source:  []string{"CREATE TABLE {schema}.t (a int NOT NULL, b int NOT NULL, PRIMARY KEY (a))"},
					target:  []string{"CREATE TABLE {schema}.t (a int NOT NULL, b int NOT NULL, PRIMARY KEY (a, b))", "INSERT INTO {schema}.t VALUES (1, 1), (1, 2)"},
					refused: "1062", keeps: "PRIMARY(a,b)",
				},
				"a primary key in another order": {
					source: []string{"CREATE TABLE {schema}.t (a int NOT NULL, b int NOT NULL, PRIMARY KEY (b, a))"},
					target: []string{"CREATE TABLE {schema}.t (a int NOT NULL, b int NOT NULL, PRIMARY KEY (a))"},
				},
				"a primary key where there is none": {
					source: []string{"CREATE TABLE {schema}.t (a int NOT NULL, PRIMARY KEY (a))"},
					target: []string{"CREATE TABLE {schema}.t (a int NOT NULL)"},
				},
				"a primary key that counts": {
					source: []string{"CREATE TABLE {schema}.t (id int NOT NULL AUTO_INCREMENT, b int NOT NULL, PRIMARY KEY (id, b))"},
					target: []string{"CREATE TABLE {schema}.t (id int NOT NULL AUTO_INCREMENT, b int NOT NULL, PRIMARY KEY (id))"},
				},
				"a primary key on a column that is new": {
					source: []string{"CREATE TABLE {schema}.t (a int NOT NULL, b int NOT NULL, PRIMARY KEY (a, b))"},
					target: []string{"CREATE TABLE {schema}.t (a int NOT NULL, PRIMARY KEY (a))", "INSERT INTO {schema}.t VALUES (1), (2)"},
				},
				"a primary key from a column that takes NULL then to one that did": {
					source: []string{"CREATE TABLE {schema}.t (a int, b int NOT NULL, c bigint, PRIMARY KEY (b))"},
					target: []string{"CREATE TABLE {schema}.t (a int NOT NULL, b int, c int, PRIMARY KEY (a))", "INSERT INTO {schema}.t VALUES (1, 2, 3)"},
				},
				"an index a foreign key needs": {
					source: []string{"CREATE TABLE {schema}.p (id int PRIMARY KEY)", "CREATE TABLE {schema}.t (p_id int, b int, KEY k (p_id, b), CONSTRAINT t_p FOREIGN KEY (p_id) REFERENCES {schema}.p (id))"},
					target: []string{"CREATE TABLE {schema}.p (id int PRIMARY KEY)", "CREATE TABLE {schema}.t (p_id int, b int, KEY k (p_id), CONSTRAINT t_p FOREIGN KEY (p_id) REFERENCES {schema}.p (id))"},
				},
				"an index a foreign key needs, by another name": {
					source: []string{"CREATE TABLE {schema}.p (id int PRIMARY KEY)", "CREATE TABLE {schema}.t (p_id int, b int, KEY k2 (p_id, b), CONSTRAINT t_p FOREIGN KEY (p_id) REFERENCES {schema}.p (id))"},
					target: []string{"CREATE TABLE {schema}.p (id int PRIMARY KEY)", "CREATE TABLE {schema}.t (p_id int, b int, KEY k (p_id), CONSTRAINT t_p FOREIGN KEY (p_id) REFERENCES {schema}.p (id))"},
				},
				"a unique key that is an index": {
					source: []string{"CREATE TABLE {schema}.t (a int, b int, UNIQUE KEY k (a), KEY j (b))"},
					target: []string{"CREATE TABLE {schema}.t (a int, b int, KEY k (a), UNIQUE KEY j (b))"},
				},
				"an index whose column becomes too long for it": {
					source: []string{"CREATE TABLE {schema}.t (a text, b int, KEY k (b))"},
					target: []string{"CREATE TABLE {schema}.t (a varchar(20), b int, KEY k (a))"},
				},
				"a check that a row breaks": {
					source:  []string{"CREATE TABLE {schema}.t (a int, CONSTRAINT t_a CHECK (a > 5))"},
					target:  []string{"CREATE TABLE {schema}.t (a int, CONSTRAINT t_a CHECK (a > 0))", "INSERT INTO {schema}.t VALUES (1)"},
					refused: "t_a", keeps: "t_a(a > 0)",
				},
				"a foreign key whose columns take another type": {
					source: []string{"CREATE TABLE {schema}.p (id bigint PRIMARY KEY, up bigint, CONSTRAINT p_up FOREIGN KEY (up) REFERENCES {schema}.p (id))", "CREATE TABLE {schema}.t (p_id bigint NOT NULL, UNIQUE KEY k (p_id), CONSTRAINT t_p FOREIGN KEY (p_id) REFERENCES {schema}.p (id) ON DELETE CASCADE ON UPDATE CASCADE)"},
					target: []string{"CREATE TABLE {schema}.p (id int PRIMARY KEY, up int, CONSTRAINT p_up FOREIGN KEY (up) REFERENCES {schema}.p (id))", "CREATE TABLE {schema}.t (p_id int NOT NULL, KEY k (p_id), CONSTRAINT t_p FOREIGN KEY (p_id) REFERENCES {schema}.p (id) ON DELETE CASCADE ON UPDATE CASCADE)",
						"INSERT INTO {schema}.p VALUES (1, 1)", "INSERT INTO {schema}.t VALUES (1)"},
				},
				"a type that a dropped table's foreign key holds": {
					source: []string{"CREATE TABLE {schema}.t (id bigint PRIMARY KEY)"},
					target: []string{"CREATE TABLE {schema}.t (id int PRIMARY KEY)", "CREATE TABLE {schema}.u (t_id int, CONSTRAINT u_t FOREIGN KEY (t_id) REFERENCES {schema}.t (id))"},
				},
				"a type that one side of a foreign key keeps": {
					source: []string{"CREATE TABLE {schema}.p (id bigint PRIMARY KEY)", "CREATE TABLE {schema}.t (a int PRIMARY KEY, p_id int, KEY k (p_id, a))"},
					target: []string{"CREATE TABLE {schema}.p (id int PRIMARY KEY)", "CREATE TABLE {schema}.t (a int, p_id int, KEY k (p_id), CONSTRAINT t_p FOREIGN KEY (p_id) REFERENCES {schema}.p (id))"},
					// Its drop is not chosen.
					planned: "the foreign key t_p holds t.p_id to the type of p.id", keeps: "k(p_id) t_p(p)",
				},
			} {
				t.Run(name, func(t *testing.T) {
					a, b := "dbselect_keys_a", "dbselect_keys_b"
					drop := []string{"DROP DATABASE IF EXISTS " + a, "DROP DATABASE IF EXISTS " + b}
					enginetest.Exec(t, db, append(drop, "CREATE DATABASE "+a, "CREATE DATABASE "+b)...)
					t.Cleanup(func() { enginetest.Exec(t, db, drop...) })
					for schema, statements := range map[string][]string{a: test.source, b: test.target} {
						for _, s := range statements {
							enginetest.Exec(t, db, strings.ReplaceAll(s, "{schema}", schema))
						}
					}
					differences := func() []*dbselectv1.SchemaDifference {
						source, err := engine.ReadSchema(t.Context(), db, a)
						if err != nil {
							t.Fatal(err)
						}
						target, err := engine.ReadSchema(t.Context(), db, b)
						if err != nil {
							t.Fatal(err)
						}
						return engine.Compare(source, target, db.(engine.SchemaComparer).Comparison())
					}
					var changes []*dbselectv1.SchemaChange
					for _, d := range differences() {
						if !d.HasChange() {
							t.Fatalf("by hand: %v", d)
						}
						if test.planned == "" || d.GetAction() != dbselectv1.DifferenceAction_DIFFERENCE_ACTION_DROP {
							changes = append(changes, d.GetChange())
						}
					}
					stmts, err := engine.PlanSchema(t.Context(), db, b, changes)
					if err == nil {
						_, err = db.(engine.DDLApplier).ApplyDDL(t.Context(), stmts)
					}
					plan := strings.Join(engine.Displays(stmts), "\n")
					if test.refused == "" && test.planned == "" {
						if err != nil {
							t.Fatalf("%v:\n%s", err, plan)
						}
						if left := differences(); len(left) > 0 {
							t.Errorf("left %v after:\n%s", left, plan)
						}
						return
					}
					if err == nil || !strings.Contains(err.Error(), test.refused+test.planned) {
						t.Errorf("refused by %v, want %s:\n%s", err, test.refused+test.planned, plan)
					}
					if got := keysOf(t.Context(), t, db, b); got != test.keeps {
						t.Errorf("t keeps %q, want %q, after:\n%s", got, test.keeps, plan)
					}
				})
			}
		})
	}
}

// keysOf are the indexes, the checks, and the foreign keys of a schema's table t.
func keysOf(ctx context.Context, t *testing.T, db engine.DB, schema string) string {
	t.Helper()
	r, err := db.Relation(ctx, schema, "t")
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, i := range r.GetIndexes() {
		out = append(out, i.GetName()+"("+strings.Join(i.GetColumns(), ",")+")")
	}
	for _, c := range r.GetConstraints() {
		switch c.GetKind() {
		case dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY:
			out = append(out, c.GetName()+"("+c.GetReferencedTable()+")")
		case dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK:
			out = append(out, c.GetName()+"("+strings.Trim(strings.ReplaceAll(c.GetCheck(), "`", ""), "()")+")")
		}
	}
	return strings.Join(slices.Compact(out), " ")
}
