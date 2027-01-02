package oracle

import (
	"slices"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// TestIndexLoses: what an index made again can't keep of the old one is said before the change, and the rest is kept.
func TestIndexLoses(t *testing.T) {
	eachServer(t, func(t *testing.T, s server) {
		db := open(t, s)
		drop := []string{"DROP TABLE loses_t PURGE", "DROP TABLE loses_p PURGE"}
		enginetest.Try(t, db, drop...)
		t.Cleanup(func() { enginetest.Exec(t, db, drop...) })
		enginetest.ExecCommitted(t, db,
			// Oracle has a key take an index that is there on its columns in any order, so no two cases have the same.
			"CREATE TABLE loses_t (id NUMBER(10), a NUMBER(10), b NUMBER(10), c NUMBER(10), d NUMBER(10), e NUMBER(10))",
			"ALTER TABLE loses_t ADD CONSTRAINT loses_pk PRIMARY KEY (id)", "ALTER INDEX loses_pk PARALLEL 3",
			"ALTER TABLE loses_t ADD CONSTRAINT loses_u UNIQUE (a)", "ALTER INDEX loses_u PARALLEL",
			"ALTER TABLE loses_t ADD CONSTRAINT loses_o UNIQUE (c) USING INDEX (CREATE UNIQUE INDEX loses_own ON loses_t (c) NOLOGGING PARALLEL 2)",
			"CREATE INDEX loses_r ON loses_t (a, b) GLOBAL PARTITION BY RANGE (a) (PARTITION VALUES LESS THAN (10), PARTITION VALUES LESS THAN (MAXVALUE))",
			"CREATE INDEX loses_h ON loses_t (b) GLOBAL PARTITION BY HASH (b) PARTITIONS 2",
			"CREATE TABLE loses_p (id NUMBER(10), a NUMBER(10)) PARTITION BY HASH (id) PARTITIONS 2",
			"CREATE UNIQUE INDEX loses_l ON loses_p (id) LOCAL",
		)
		for name, c := range map[string]struct {
			table   string
			changes []*dbselectv1.TableChange
			// index is the one there is after, its parallelism, whether it is logged, and whether it is divided.
			index string
			// loses are in the warnings, each in one of its own.
			loses []string
		}{
			"a primary key":                        {"LOSES_T", []*dbselectv1.TableChange{drops("LOSES_PK", ofPrimary), adds("LOSES_PK", ofPrimary, "", "ID", "D")}, "LOSES_PK 3 YES NO", nil},
			"a unique key":                         {"LOSES_T", []*dbselectv1.TableChange{drops("LOSES_U", ofUnique), adds("LOSES_U", ofUnique, "", "A", "D")}, "LOSES_U DEFAULT YES NO", nil},
			"a key whose index has its name":       {"LOSES_T", []*dbselectv1.TableChange{drops("LOSES_O", ofUnique), adds("LOSES_O", ofUnique, "", "C", "D")}, "LOSES_O 2 NO NO", nil},
			"an index divided by range":            {"LOSES_T", []*dbselectv1.TableChange{dropsIndex("LOSES_R"), addsIndex("LOSES_R", false, "A", "E")}, "LOSES_R 1 YES NO", []string{"LOSES_R"}},
			"an index divided by hash":             {"LOSES_T", []*dbselectv1.TableChange{dropsIndex("LOSES_H"), addsIndex("LOSES_H", false, "B", "E")}, "LOSES_H 1 YES NO", []string{"LOSES_H"}},
			"a unique one divided as its table is": {"LOSES_P", []*dbselectv1.TableChange{dropsIndex("LOSES_L"), addsIndex("LOSES_L", true, "A")}, "LOSES_L 1 YES NO", []string{"LOSES_L"}},
		} {
			t.Run(name, func(t *testing.T) {
				stmts, err := engine.PlanAlterAround(t.Context(), db, schema, c.table, c.changes, nil)
				if err != nil {
					t.Fatal(err)
				}
				warnings := engine.Warnings(stmts)
				if len(warnings) != len(c.loses) || slices.ContainsFunc(c.loses, func(name string) bool {
					return !slices.ContainsFunc(warnings, func(w string) bool { return strings.Contains(w, name) })
				}) {
					t.Errorf("the plan warns %q", warnings)
				}
				if _, err := db.ApplyDDL(t.Context(), stmts); err != nil {
					t.Fatal(err)
				}
				index, _, _ := strings.Cut(c.index, " ")
				if got := read(t, db, "SELECT MAX(index_name || ' ' || TRIM(degree) || ' ' || logging || ' ' || partitioned) FROM user_indexes WHERE index_name = '"+index+"'"); got != c.index {
					t.Errorf("the index is %q, want %q", got, c.index)
				}
			})
		}
	})
}
