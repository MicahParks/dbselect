package firebird

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// TestCutChanges ends each change of what Firebird replaces at each of its messages.
func TestCutChanges(t *testing.T) {
	enginetest.EveryVersion(t)
	raw := os.Getenv(env)
	if raw == "" {
		t.Skipf("%s is not set", env)
	}
	const (
		primary = dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY
		unique  = dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE
		foreign = dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY
		check   = dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK
	)
	direct := enginetest.OpenURL(t, Driver{}, raw).(*DB)
	drop := []string{"DROP TABLE CUTS_T", "DROP TABLE CUTS_P"}
	t.Cleanup(func() { enginetest.Try(t, direct, drop...) })
	lines := func(t *testing.T, query string) []string {
		t.Helper()
		rows, err := direct.db.QueryContext(context.WithoutCancel(t.Context()), query)
		if err != nil {
			t.Fatalf("%s: %v", query, err)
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
		// Firebird orders by a blob, which LIST is, as it was stored and not by its text.
		slices.Sort(out)
		return out
	}
	alter := func(changes ...*dbselectv1.TableChange) func(context.Context, engine.DB) error {
		return func(ctx context.Context, db engine.DB) error {
			return enginetest.AlterAs(ctx, db, db.Info().DefaultSchema, "CUTS_T", changes...)
		}
	}
	enginetest.CutAtEach(t, enginetest.Cuts{
		Driver: Driver{}, URL: raw,
		Make: func(t *testing.T) {
			for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(50 * time.Millisecond) {
				direct.db.SetMaxIdleConns(0)
				direct.db.SetMaxIdleConns(idleConns)
				enginetest.Try(t, direct, drop...)
				if left := lines(t, "SELECT TRIM(RDB$RELATION_NAME) FROM RDB$RELATIONS WHERE RDB$RELATION_NAME STARTING WITH 'CUTS_'"); len(left) == 0 {
					break
				} else if time.Now().After(deadline) {
					t.Fatalf("%q can't be dropped", left)
				}
			}
			enginetest.Exec(t, direct, "CREATE TABLE cuts_p (a INT NOT NULL CONSTRAINT cuts_p_k PRIMARY KEY, b INT NOT NULL CONSTRAINT cuts_p_b UNIQUE)",
				"CREATE TABLE cuts_t (id INT NOT NULL CONSTRAINT cuts_k PRIMARY KEY, a INT NOT NULL CONSTRAINT cuts_u UNIQUE, b INT NOT NULL, note VARCHAR(40), CONSTRAINT cuts_c CHECK (a > 0), CONSTRAINT cuts_f FOREIGN KEY (b) REFERENCES cuts_p (a) ON DELETE CASCADE)",
				"CREATE INDEX cuts_i ON cuts_t (note)", "COMMENT ON INDEX cuts_i IS 'it''s the index'", "INSERT INTO cuts_p VALUES (1, 1)", "INSERT INTO cuts_t VALUES (1, 2, 1, 'x')")
		},
		Look: func(t *testing.T) string {
			return strings.Join(append(
				lines(t, "SELECT TRIM(c.RDB$CONSTRAINT_NAME) || ' ' || TRIM(c.RDB$CONSTRAINT_TYPE) || ' ' || COALESCE((SELECT LIST(TRIM(s.RDB$FIELD_NAME)) FROM RDB$INDEX_SEGMENTS s WHERE s.RDB$INDEX_NAME = c.RDB$INDEX_NAME), '') || ' ' || COALESCE((SELECT FIRST 1 CAST(g.RDB$TRIGGER_SOURCE AS VARCHAR(200)) FROM RDB$CHECK_CONSTRAINTS k JOIN RDB$TRIGGERS g ON g.RDB$TRIGGER_NAME = k.RDB$TRIGGER_NAME WHERE k.RDB$CONSTRAINT_NAME = c.RDB$CONSTRAINT_NAME), '') || ' ' || COALESCE((SELECT TRIM(r.RDB$CONST_NAME_UQ) || TRIM(r.RDB$DELETE_RULE) FROM RDB$REF_CONSTRAINTS r WHERE r.RDB$CONSTRAINT_NAME = c.RDB$CONSTRAINT_NAME), '') FROM RDB$RELATION_CONSTRAINTS c WHERE c.RDB$RELATION_NAME = 'CUTS_T' AND c.RDB$CONSTRAINT_NAME STARTING WITH 'CUTS'"),
				lines(t, "SELECT TRIM(i.RDB$INDEX_NAME) || ' ' || (SELECT LIST(TRIM(s.RDB$FIELD_NAME)) FROM RDB$INDEX_SEGMENTS s WHERE s.RDB$INDEX_NAME = i.RDB$INDEX_NAME) || COALESCE(' ' || CAST(i.RDB$DESCRIPTION AS VARCHAR(40)), '') FROM RDB$INDICES i WHERE i.RDB$RELATION_NAME = 'CUTS_T'")...), "\n")
		},
		Ended: func(t *testing.T) {
			for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(10 * time.Millisecond) {
				if n := lines(t, "SELECT CAST(COUNT(*) AS VARCHAR(20)) FROM MON$ATTACHMENTS WHERE MON$REMOTE_PROCESS = 'dbselect/cut'"); n[0] == "0" {
					return
				} else if time.Now().After(deadline) {
					t.Fatalf("%s attachments go on", n[0])
				}
			}
		},
		Changes: map[string]func(context.Context, engine.DB) error{
			"a primary key": alter(enginetest.Drops(primary, "CUTS_K"), enginetest.Adds(dbselectv1.ConstraintSpec_builder{Name: new("CUTS_K"), Kind: primary.Enum(), Columns: []string{"ID", "A"}})),
			"a unique key":  alter(enginetest.Drops(unique, "CUTS_U"), enginetest.Adds(dbselectv1.ConstraintSpec_builder{Name: new("CUTS_U"), Kind: unique.Enum(), Columns: []string{"A", "B"}})),
			"a check":       alter(enginetest.Drops(check, "CUTS_C"), enginetest.Adds(dbselectv1.ConstraintSpec_builder{Name: new("CUTS_C"), Kind: check.Enum(), Check: new("a > 1")})),
			"a foreign key": alter(enginetest.Drops(foreign, "CUTS_F"), enginetest.Adds(dbselectv1.ConstraintSpec_builder{Name: new("CUTS_F"), Kind: foreign.Enum(), Columns: []string{"B"},
				ReferencedSchema: new(direct.Info().DefaultSchema), ReferencedTable: new("CUTS_P"), ReferencedColumns: []string{"B"}, OnDelete: new("CASCADE")})),
			"an index": alter(dbselectv1.TableChange_builder{DropIndex: new("CUTS_I")}.Build(),
				dbselectv1.TableChange_builder{AddIndex: dbselectv1.IndexSpec_builder{Name: new("CUTS_I"), Columns: []string{"NOTE", "A"}}.Build()}.Build()),
		},
	})
}

// TestIndexComment: an index that is dropped and added under its name keeps its comment, and one of another name has none.
func TestIndexComment(t *testing.T) {
	raw := os.Getenv(env)
	if raw == "" {
		t.Skipf("%s is not set", env)
	}
	db := enginetest.OpenURL(t, Driver{}, raw).(*DB)
	drop := "DROP TABLE NOTED_T"
	enginetest.Try(t, db, drop)
	t.Cleanup(func() { enginetest.Try(t, db, drop) })
	enginetest.Exec(t, db, "CREATE TABLE noted_t (a INT, b INT)", "CREATE INDEX noted_i ON noted_t (a)", "CREATE INDEX noted_j ON noted_t (b)",
		"COMMENT ON INDEX noted_i IS 'it''s ünïcode'", "COMMENT ON INDEX noted_j IS 'goes'")
	add := func(name string, columns ...string) *dbselectv1.TableChange {
		return dbselectv1.TableChange_builder{AddIndex: dbselectv1.IndexSpec_builder{Name: new(name), Columns: columns}.Build()}.Build()
	}
	if err := enginetest.AlterAs(t.Context(), db, db.Info().DefaultSchema, "NOTED_T", dbselectv1.TableChange_builder{DropIndex: new("NOTED_I")}.Build(), add("NOTED_I", "A", "B"),
		dbselectv1.TableChange_builder{DropIndex: new("NOTED_J")}.Build(), add("NOTED_K", "B", "A")); err != nil {
		t.Fatal(err)
	}
	for index, want := range map[string]string{"NOTED_I": "it's ünïcode", "NOTED_K": ""} {
		var got string
		if err := db.db.QueryRowContext(t.Context(), indexCommentSQL, "NOTED_T", index).Scan(&got); err != nil || got != want {
			t.Errorf("%s: %q, %v, want %q", index, got, err, want)
		}
	}
}
