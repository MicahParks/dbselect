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
			t.Parallel()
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
				"a foreign key that rows break": {
					source:  []string{"CREATE TABLE {schema}.p (id int PRIMARY KEY)", "CREATE TABLE {schema}.q (id int PRIMARY KEY)", "CREATE TABLE {schema}.t (a int, b int, KEY k (a), CONSTRAINT t_p FOREIGN KEY (a) REFERENCES {schema}.q (id))"},
					target:  []string{"CREATE TABLE {schema}.p (id int PRIMARY KEY)", "CREATE TABLE {schema}.q (id int PRIMARY KEY)", "CREATE TABLE {schema}.t (a int, b int, KEY k (a), CONSTRAINT t_p FOREIGN KEY (a) REFERENCES {schema}.p (id))", "INSERT INTO {schema}.p VALUES (1), (2)", "INSERT INTO {schema}.t VALUES (1, 2)"},
					refused: "1452", keeps: "k(a) t_p(p)",
				},
				"a foreign key that rows break, on another column and its index": {
					source:  []string{"CREATE TABLE {schema}.p (id int PRIMARY KEY)", "CREATE TABLE {schema}.q (id int PRIMARY KEY)", "CREATE TABLE {schema}.t (a int, b int, CONSTRAINT t_p FOREIGN KEY (b) REFERENCES {schema}.q (id))"},
					target:  []string{"CREATE TABLE {schema}.p (id int PRIMARY KEY)", "CREATE TABLE {schema}.q (id int PRIMARY KEY)", "CREATE TABLE {schema}.t (a int, b int, CONSTRAINT t_p FOREIGN KEY (a) REFERENCES {schema}.p (id))", "INSERT INTO {schema}.p VALUES (1), (2)", "INSERT INTO {schema}.t VALUES (1, 2)"},
					refused: "1452", keeps: "t_p(a) t_p(p)",
				},
				"a foreign key with another rule": {
					source: []string{"CREATE TABLE {schema}.p (id int PRIMARY KEY)", "CREATE TABLE {schema}.q (id int PRIMARY KEY)", "CREATE TABLE {schema}.t (a int, b int, KEY k (a), CONSTRAINT t_p FOREIGN KEY (a) REFERENCES {schema}.p (id) ON DELETE CASCADE)"},
					target: []string{"CREATE TABLE {schema}.p (id int PRIMARY KEY)", "CREATE TABLE {schema}.q (id int PRIMARY KEY)", "CREATE TABLE {schema}.t (a int, b int, KEY k (a), CONSTRAINT t_p FOREIGN KEY (a) REFERENCES {schema}.p (id))", "INSERT INTO {schema}.p VALUES (1), (2)", "INSERT INTO {schema}.t VALUES (1, 2)"},
				},
				"foreign keys that trade their columns": {
					source: []string{"CREATE TABLE {schema}.p (id int PRIMARY KEY)", "CREATE TABLE {schema}.q (id int PRIMARY KEY)", "CREATE TABLE {schema}.t (a int, b int, KEY i (a), KEY j (b), CONSTRAINT one FOREIGN KEY (b) REFERENCES {schema}.p (id), CONSTRAINT two FOREIGN KEY (a) REFERENCES {schema}.p (id) ON DELETE CASCADE)"},
					target: []string{"CREATE TABLE {schema}.p (id int PRIMARY KEY)", "CREATE TABLE {schema}.q (id int PRIMARY KEY)", "CREATE TABLE {schema}.t (a int, b int, KEY i (a), KEY j (b), CONSTRAINT one FOREIGN KEY (a) REFERENCES {schema}.p (id), CONSTRAINT two FOREIGN KEY (b) REFERENCES {schema}.p (id) ON DELETE CASCADE)", "INSERT INTO {schema}.p VALUES (1), (2)", "INSERT INTO {schema}.t VALUES (1, 2)"},
				},
				"a foreign key with a new name": {
					source: []string{"CREATE TABLE {schema}.p (id int PRIMARY KEY)", "CREATE TABLE {schema}.q (id int PRIMARY KEY)", "CREATE TABLE {schema}.t (a int, b int, KEY k (a), CONSTRAINT t_to_p FOREIGN KEY (a) REFERENCES {schema}.p (id))"},
					target: []string{"CREATE TABLE {schema}.p (id int PRIMARY KEY)", "CREATE TABLE {schema}.q (id int PRIMARY KEY)", "CREATE TABLE {schema}.t (a int, b int, KEY k (a), CONSTRAINT t_p FOREIGN KEY (a) REFERENCES {schema}.p (id))", "INSERT INTO {schema}.p VALUES (1), (2)", "INSERT INTO {schema}.t VALUES (1, 2)"},
				},
				"a foreign key whose next name another table's has": {
					source: []string{"CREATE TABLE {schema}.p (id int PRIMARY KEY)", "CREATE TABLE {schema}.q (id int PRIMARY KEY)", "CREATE TABLE {schema}.t (a int, b int, KEY k (a), CONSTRAINT t_p FOREIGN KEY (a) REFERENCES {schema}.p (id) ON DELETE CASCADE)", "CREATE TABLE {schema}.u (a int, CONSTRAINT t_p_new FOREIGN KEY (a) REFERENCES {schema}.p (id))"},
					target: []string{"CREATE TABLE {schema}.p (id int PRIMARY KEY)", "CREATE TABLE {schema}.q (id int PRIMARY KEY)", "CREATE TABLE {schema}.t (a int, b int, KEY k (a), CONSTRAINT t_p FOREIGN KEY (a) REFERENCES {schema}.q (id))", "CREATE TABLE {schema}.u (a int, CONSTRAINT t_p_new FOREIGN KEY (a) REFERENCES {schema}.p (id))", "INSERT INTO {schema}.p VALUES (1), (2)", "INSERT INTO {schema}.q VALUES (1), (2)", "INSERT INTO {schema}.t VALUES (1, 2)"},
				},
				"an index that the server made for a foreign key, beside a wider one that is new": {
					source: []string{"CREATE TABLE {schema}.p (id int PRIMARY KEY)", "CREATE TABLE {schema}.q (id int PRIMARY KEY)", "CREATE TABLE {schema}.t (a int, b int, KEY wide (a, b), CONSTRAINT t_p FOREIGN KEY (a) REFERENCES {schema}.p (id))"},
					target: []string{"CREATE TABLE {schema}.p (id int PRIMARY KEY)", "CREATE TABLE {schema}.q (id int PRIMARY KEY)", "CREATE TABLE {schema}.t (a int, b int, CONSTRAINT t_p FOREIGN KEY (a) REFERENCES {schema}.p (id))", "INSERT INTO {schema}.p VALUES (1), (2)", "INSERT INTO {schema}.q VALUES (1), (2)", "INSERT INTO {schema}.t VALUES (1, 2)"},
				},
				"the same of a foreign key that changes": {
					source: []string{"CREATE TABLE {schema}.p (id int PRIMARY KEY)", "CREATE TABLE {schema}.q (id int PRIMARY KEY)", "CREATE TABLE {schema}.t (a int, b int, KEY wide (a, b), CONSTRAINT t_p FOREIGN KEY (a) REFERENCES {schema}.p (id) ON DELETE CASCADE)"},
					target: []string{"CREATE TABLE {schema}.p (id int PRIMARY KEY)", "CREATE TABLE {schema}.q (id int PRIMARY KEY)", "CREATE TABLE {schema}.t (a int, b int, CONSTRAINT t_p FOREIGN KEY (a) REFERENCES {schema}.p (id))", "INSERT INTO {schema}.p VALUES (1), (2)", "INSERT INTO {schema}.q VALUES (1), (2)", "INSERT INTO {schema}.t VALUES (1, 2)"},
				},
				"the same of two foreign keys that change": {
					source: []string{"CREATE TABLE {schema}.p (id int PRIMARY KEY)", "CREATE TABLE {schema}.q (id int PRIMARY KEY)", "CREATE TABLE {schema}.t (a int, b int, KEY wide (a, b), KEY broad (b, a), CONSTRAINT one FOREIGN KEY (a) REFERENCES {schema}.p (id) ON DELETE CASCADE, CONSTRAINT two FOREIGN KEY (b) REFERENCES {schema}.q (id) ON DELETE CASCADE)"},
					target: []string{"CREATE TABLE {schema}.p (id int PRIMARY KEY)", "CREATE TABLE {schema}.q (id int PRIMARY KEY)", "CREATE TABLE {schema}.t (a int, b int, CONSTRAINT one FOREIGN KEY (a) REFERENCES {schema}.p (id), CONSTRAINT two FOREIGN KEY (b) REFERENCES {schema}.q (id))", "INSERT INTO {schema}.p VALUES (1), (2)", "INSERT INTO {schema}.q VALUES (1), (2)", "INSERT INTO {schema}.t VALUES (1, 2)"},
				},
				"indexes that trade names": {
					source: []string{"CREATE TABLE {schema}.p (id int PRIMARY KEY)", "CREATE TABLE {schema}.q (id int PRIMARY KEY)", "CREATE TABLE {schema}.t (a int, b int, KEY i (b), KEY j (a))"},
					target: []string{"CREATE TABLE {schema}.p (id int PRIMARY KEY)", "CREATE TABLE {schema}.q (id int PRIMARY KEY)", "CREATE TABLE {schema}.t (a int, b int, KEY i (a), KEY j (b))", "INSERT INTO {schema}.p VALUES (1), (2)", "INSERT INTO {schema}.q VALUES (1), (2)", "INSERT INTO {schema}.t VALUES (1, 2)"},
				},
				"an index that takes the name of one that goes": {
					source: []string{"CREATE TABLE {schema}.p (id int PRIMARY KEY)", "CREATE TABLE {schema}.q (id int PRIMARY KEY)", "CREATE TABLE {schema}.t (a int, b int, KEY i (b))"},
					target: []string{"CREATE TABLE {schema}.p (id int PRIMARY KEY)", "CREATE TABLE {schema}.q (id int PRIMARY KEY)", "CREATE TABLE {schema}.t (a int, b int, KEY i (a), KEY j (b))", "INSERT INTO {schema}.p VALUES (1), (2)", "INSERT INTO {schema}.q VALUES (1), (2)", "INSERT INTO {schema}.t VALUES (1, 2)"},
				},
				"an index that takes the name that a foreign key's leaves": {
					source: []string{"CREATE TABLE {schema}.p (id int PRIMARY KEY)", "CREATE TABLE {schema}.q (id int PRIMARY KEY)", "CREATE TABLE {schema}.t (a int, b int, CONSTRAINT one FOREIGN KEY (b) REFERENCES {schema}.p (id), CONSTRAINT two FOREIGN KEY (a) REFERENCES {schema}.q (id))"},
					target: []string{"CREATE TABLE {schema}.p (id int PRIMARY KEY)", "CREATE TABLE {schema}.q (id int PRIMARY KEY)", "CREATE TABLE {schema}.t (a int, b int, CONSTRAINT one FOREIGN KEY (a) REFERENCES {schema}.q (id), KEY more (b, a), CONSTRAINT two FOREIGN KEY (b) REFERENCES {schema}.p (id) ON DELETE CASCADE)", "INSERT INTO {schema}.p VALUES (1), (2)", "INSERT INTO {schema}.q VALUES (1), (2)", "INSERT INTO {schema}.t VALUES (1, 2)"},
				},
				"foreign keys that change, each with an index of a name that another's has": {
					source: []string{"CREATE TABLE {schema}.p (id int PRIMARY KEY)", "CREATE TABLE {schema}.q (id int PRIMARY KEY)", "CREATE TABLE {schema}.t (a int, b int, c int, CONSTRAINT one FOREIGN KEY (b) REFERENCES {schema}.p (id), CONSTRAINT two FOREIGN KEY (c) REFERENCES {schema}.p (id))"},
					target: []string{"CREATE TABLE {schema}.p (id int PRIMARY KEY)", "CREATE TABLE {schema}.q (id int PRIMARY KEY)", "CREATE TABLE {schema}.t (a int, b int, c int, KEY more (b, a), CONSTRAINT two FOREIGN KEY (a) REFERENCES {schema}.p (id), CONSTRAINT one FOREIGN KEY (c) REFERENCES {schema}.q (id))",
						"INSERT INTO {schema}.p VALUES (1), (2), (3)", "INSERT INTO {schema}.q VALUES (1), (2), (3)", "INSERT INTO {schema}.t VALUES (1, 2, 3)"},
				},
				"a foreign key to a key that is new": {
					source: []string{"CREATE TABLE {schema}.p (id int PRIMARY KEY, c int, UNIQUE KEY c (c))", "CREATE TABLE {schema}.t (a int, KEY k (a), CONSTRAINT t_p FOREIGN KEY (a) REFERENCES {schema}.p (c))"},
					target: []string{"CREATE TABLE {schema}.p (id int PRIMARY KEY, c int)", "CREATE TABLE {schema}.t (a int, KEY k (a), CONSTRAINT t_p FOREIGN KEY (a) REFERENCES {schema}.p (id))", "INSERT INTO {schema}.p VALUES (1, 1)", "INSERT INTO {schema}.t VALUES (1)"},
				},
				"a foreign key from a key that goes": {
					source: []string{"CREATE TABLE {schema}.p (id int PRIMARY KEY, c int NOT NULL, UNIQUE KEY d (c, id))", "CREATE TABLE {schema}.t (a int, KEY k (a), CONSTRAINT t_p FOREIGN KEY (a) REFERENCES {schema}.p (id))"},
					target: []string{"CREATE TABLE {schema}.p (id int PRIMARY KEY, c int NOT NULL, UNIQUE KEY c (c))", "CREATE TABLE {schema}.t (a int, KEY k (a), CONSTRAINT t_p FOREIGN KEY (a) REFERENCES {schema}.p (c))", "INSERT INTO {schema}.p VALUES (1, 1)", "INSERT INTO {schema}.t VALUES (1)"},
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
				run := func(t *testing.T, listed bool) {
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
					if listed {
						if len(changes) != 1 || !changes[0].HasAlterTable() {
							t.Skip("another table changes too")
						}
						alter := changes[0].GetAlterTable()
						if slices.ContainsFunc(alter.GetChanges(), func(c *dbselectv1.TableChange) bool {
							return c.HasRenameConstraint() || c.HasRenameIndex()
						}) {
							t.Skip("the tab renames no key and no index")
						}
						stmts, err = engine.PlanAlterAround(t.Context(), db.(engine.TableAlterer), b, alter.GetName(), asListed(alter.GetChanges()), nil)
					}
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
				}
				t.Run(name, func(t *testing.T) { run(t, false) })
				t.Run(name+", by its Structure tab", func(t *testing.T) { run(t, true) })
			}
		})
	}
}

// asListed is a table's changes in the order its Structure tab sends them.
func asListed(changes []*dbselectv1.TableChange) []*dbselectv1.TableChange {
	order := []func(*dbselectv1.TableChange) bool{
		(*dbselectv1.TableChange).HasDropConstraint, (*dbselectv1.TableChange).HasDropIndex, (*dbselectv1.TableChange).HasDropColumn,
		(*dbselectv1.TableChange).HasAlterColumn, (*dbselectv1.TableChange).HasRenameColumn, (*dbselectv1.TableChange).HasAddColumn,
		(*dbselectv1.TableChange).HasAddConstraint, (*dbselectv1.TableChange).HasAddIndex,
	}
	out := slices.Clone(changes)
	slices.SortStableFunc(out, func(a, b *dbselectv1.TableChange) int {
		at := func(c *dbselectv1.TableChange) int {
			return slices.IndexFunc(order, func(has func(*dbselectv1.TableChange) bool) bool { return has(c) })
		}
		return at(a) - at(b)
	})
	return out
}

// TestForeignKeyMoves moves a foreign key to a column with no index, which the server would make under the key's name,
// and the old one's index has it.
func TestForeignKeyMoves(t *testing.T) {
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			raw := os.Getenv(server.env)
			if raw == "" {
				t.Skipf("%s is not set", server.env)
			}
			db := enginetest.OpenURL(t, Driver{}, enginetest.As(t, raw, "root", "dbselect"))
			const schema = "dbselect_key_moves"
			enginetest.Exec(t, db, "DROP DATABASE IF EXISTS "+schema, "CREATE DATABASE "+schema, "CREATE TABLE "+schema+".p (id int PRIMARY KEY)",
				"CREATE TABLE "+schema+".t (a int, b int, t_p_new int, CONSTRAINT t_p FOREIGN KEY (a) REFERENCES "+schema+".p (id))",
				"INSERT INTO "+schema+".p VALUES (1)", "INSERT INTO "+schema+".t VALUES (1, 2, 3)")
			t.Cleanup(func() { enginetest.Exec(t, db, "DROP DATABASE IF EXISTS "+schema) })
			kind := dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY
			move := func(listed bool) error {
				changes := []*dbselectv1.TableChange{
					dbselectv1.TableChange_builder{DropConstraint: dbselectv1.DropConstraint_builder{Name: new("t_p"), Kind: &kind}.Build()}.Build(),
					dbselectv1.TableChange_builder{AddConstraint: dbselectv1.ConstraintSpec_builder{Name: new("t_p"), Kind: &kind, Columns: []string{"b"},
						ReferencedSchema: new(schema), ReferencedTable: new("p"), ReferencedColumns: []string{"id"}}.Build()}.Build(),
				}
				stmts, err := engine.PlanSchema(t.Context(), db, schema, []*dbselectv1.SchemaChange{dbselectv1.SchemaChange_builder{AlterTable: dbselectv1.TableChanges_builder{Name: new("t"), Changes: changes}.Build()}.Build()})
				if listed {
					stmts, err = engine.PlanAlterAround(t.Context(), db.(engine.TableAlterer), schema, "t", changes, nil)
				}
				if err != nil {
					t.Fatal(err)
				}
				_, err = db.(engine.DDLApplier).ApplyDDL(t.Context(), stmts)
				return err
			}
			for _, listed := range []bool{true, false} {
				if err := move(listed); err == nil || !strings.Contains(err.Error(), "1452") {
					t.Errorf("refused by %v", err)
				}
				if got := keysOf(t.Context(), t, db, schema); got != "t_p(a) t_p(p)" {
					t.Errorf("t keeps %q where its row breaks the new key", got)
				}
			}
			enginetest.Exec(t, db, "UPDATE "+schema+".t SET b = 1")
			for _, listed := range []bool{true, false} {
				if err := move(listed); err != nil {
					t.Fatal(err)
				}
				if got := keysOf(t.Context(), t, db, schema); got != "t_p(a) t_p_2(b) t_p(p)" {
					t.Errorf("t has %q", got)
				}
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
