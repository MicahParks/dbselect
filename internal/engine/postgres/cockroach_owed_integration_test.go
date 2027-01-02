package postgres

import (
	"context"
	"errors"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// TestCockroachCutShort refuses a statement after one that took something, which has to be there again, or be named with
// what makes it again. It runs beside no other test, as TestCockroachReplaces.
func TestCockroachCutShort(t *testing.T) {
	raw, ok := cockroachServers(t)["insecure"]
	if !ok {
		t.Skip("the insecure server is not set")
	}
	db := cockroachOpen(t, raw)
	run := func(statements ...string) {
		t.Helper()
		for _, sql := range statements {
			if _, err := db.pool.Exec(t.Context(), sql); err != nil {
				t.Fatalf("%s: %v", sql, err)
			}
		}
	}
	drop := "DROP SCHEMA IF EXISTS crowed CASCADE"
	t.Cleanup(func() {
		if _, err := db.pool.Exec(context.Background(), drop); err != nil {
			t.Error(err)
		}
	})
	cockroach := db.wrap().(*Cockroach)
	foreign := func(column string) *dbselectv1.ConstraintSpec {
		return dbselectv1.ConstraintSpec_builder{Name: new("fk"), Kind: dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY.Enum(), Columns: []string{"x"}, ReferencedSchema: new("crowed"),
			ReferencedTable: new("t"), ReferencedColumns: []string{column}}.Build()
	}
	replaces := engine.Replacement{Was: dbselectv1.Constraint_builder{Name: new("fk"), Kind: foreign("a").GetKind().Enum(), Columns: []string{"x"}}.Build(), Again: foreign("a"), New: foreign("b")}
	owed := cockroach.Owes("crowed", "r", replaces)
	lost := owed
	lost.Back, lost.Next = []string{"ALTER TABLE crowed.r ADD CONSTRAINT fk FOREIGN KEY (x) REFERENCES crowed.gone (a)"}, nil
	takes, gives := "ALTER TABLE crowed.r DROP CONSTRAINT fk", owed.Next[0]
	for name, tt := range map[string]struct {
		stmts []engine.Statement
		stays int
		there int
		says  []string
		left  bool
	}{
		"put back":                  {stmts: []engine.Statement{{SQL: takes, Owed: []engine.Owed{owed}}, {SQL: gives, Owed: []engine.Owed{owed}, Follows: true}}, stays: 1, there: 1, says: []string{"no unique constraint"}},
		"refused once more":         {stmts: []engine.Statement{{SQL: takes, Owed: []engine.Owed{lost}}, {SQL: gives, Owed: []engine.Owed{lost}, Follows: true}}, stays: 1, says: []string{"the foreign key fk of r", lost.Back[0]}, left: true},
		"a drop refused":            {stmts: []engine.Statement{{SQL: "SELECT 1"}, {SQL: "ALTER TABLE crowed.r DROP CONSTRAINT gone", Owed: []engine.Owed{owed}, Follows: true}}, stays: 1, there: 1, says: []string{"gone"}},
		"a drop canceled":           {stmts: []engine.Statement{{SQL: "DO $$ BEGIN RAISE EXCEPTION 'canceled' USING ERRCODE = '57014'; END $$", Owed: []engine.Owed{owed}}}, there: 1, says: []string{"may be without the foreign key fk of r", owed.Back[0]}, left: true},
		"a connection lost between": {stmts: []engine.Statement{{SQL: takes, Owed: []engine.Owed{owed}}, {SQL: "CANCEL SESSIONS (WITH s AS (SHOW session_id) SELECT session_id FROM s)", Owed: []engine.Owed{owed}, Follows: true}, {SQL: gives, Owed: []engine.Owed{owed}, Follows: true}}, stays: 1, says: []string{"may be without the foreign key fk of r", owed.Back[0]}, left: true},
		"the new one stays":         {stmts: []engine.Statement{{SQL: "ALTER TABLE crowed.r ADD CONSTRAINT c CHECK (x > 0)", Back: "ALTER TABLE crowed.r DROP CONSTRAINT nowhere"}, {SQL: "ALTER TABLE crowed.r DROP CONSTRAINT gone"}}, stays: 1, there: 1, says: []string{"the new one stays beside it", "DROP CONSTRAINT nowhere"}},
		"the new one is taken":      {stmts: []engine.Statement{{SQL: "ALTER TABLE crowed.r ADD CONSTRAINT c CHECK (x > 0)", Back: "ALTER TABLE crowed.r DROP CONSTRAINT c"}, {SQL: "ALTER TABLE crowed.r DROP CONSTRAINT gone"}}, there: 1, says: []string{"gone"}},
	} {
		t.Run(name, func(t *testing.T) {
			run(drop, "CREATE SCHEMA crowed", "CREATE TABLE crowed.t (id INT8 PRIMARY KEY, a INT8 NOT NULL, b INT8 NOT NULL, CONSTRAINT u UNIQUE (a))",
				"CREATE TABLE crowed.r (x INT8 PRIMARY KEY, CONSTRAINT fk FOREIGN KEY (x) REFERENCES crowed.t (a))")
			n, err := db.cockroachApplyDDL(t.Context(), tt.stmts)
			if err == nil || n != tt.stays {
				t.Fatalf("%d stay after %v, not %d", n, err, tt.stays)
			}
			for _, say := range tt.says {
				if !strings.Contains(err.Error(), say) {
					t.Errorf("%q does not say %q", err, say)
				}
			}
			if _, left := errors.AsType[*engine.LeftOut](err); left != tt.left {
				t.Errorf("left out %v: %v", left, err)
			}
			var there int
			if err := db.pool.QueryRow(t.Context(), "SELECT count(*) FROM pg_catalog.pg_constraint WHERE conrelid = 'crowed.r'::regclass AND conname = 'fk'").Scan(&there); err != nil || there != tt.there {
				t.Errorf("the foreign key is there %d times, not %d: %v", there, tt.there, err)
			}
		})
	}
}

// TestCockroachWhole has no plan take a foreign key away in one statement and give it back in another: a schema's changes
// together are refused, and so is a key with the foreign keys that change along.
func TestCockroachWhole(t *testing.T) {
	t.Parallel()
	raw, ok := cockroachServers(t)["insecure"]
	if !ok {
		t.Skip("the insecure server is not set")
	}
	cockroach := cockroachOpen(t, raw).wrap().(*Cockroach)
	unique := dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE
	drop := dbselectv1.TableChange_builder{DropConstraint: dbselectv1.DropConstraint_builder{Name: new("u"), Kind: unique.Enum()}.Build()}.Build()
	key := dbselectv1.ConstraintSpec_builder{Name: new("u"), Kind: unique.Enum(), Columns: []string{"a", "b"}}.Build()
	changes := []*dbselectv1.SchemaChange{dbselectv1.SchemaChange_builder{AlterTable: dbselectv1.TableChanges_builder{Name: new("t"),
		Changes: []*dbselectv1.TableChange{drop, dbselectv1.TableChange_builder{AddConstraint: key}.Build()}}.Build()}.Build()}
	if stmts, err := engine.PlanSchema(t.Context(), cockroach, "crwhole", changes); !errors.Is(err, engine.ErrUnsupported) {
		t.Errorf("planned %v, %v", engine.Displays(stmts), err)
	}
	was := dbselectv1.Constraint_builder{Name: new("u"), Kind: unique.Enum(), Columns: []string{"a"}}.Build()
	held := []engine.HeldKey{{Table: "r", Was: dbselectv1.Constraint_builder{Name: new("fk")}.Build()}}
	if stmts, err := cockroach.PlanReplace(t.Context(), "crwhole", "t", engine.Replacement{Was: was, New: key, Held: held}); err == nil || !strings.Contains(err.Error(), `"fk"`) {
		t.Errorf("planned %v, %v", engine.Displays(stmts), err)
	}
}
