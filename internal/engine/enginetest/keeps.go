package enginetest

import (
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// Kept is a change to a column, and what the database says of the column after it.
type Kept struct {
	Column  string
	Changes []*dbselectv1.TableChange
	Want    string
	// Shows is what a statement of the plan says.
	Shows string
}

// Keeps checks what a changed column keeps of what its change does not name, each case on a table made again by setup.
func Keeps(t *testing.T, db engine.DB, schema, table string, setup []string, read func(t *testing.T, column string) string, cases map[string]Kept) {
	t.Helper()
	for name, tt := range cases {
		t.Run(name, func(t *testing.T) {
			ExecCommitted(t, db, setup...)
			alterer := db.(engine.TableAlterer)
			stmts, err := alterer.PlanAlter(t.Context(), schema, table, tt.Changes)
			if err != nil {
				t.Fatal(err)
			}
			plan := strings.Join(engine.Displays(stmts), "\n")
			if n, err := alterer.ApplyDDL(t.Context(), stmts); err != nil {
				t.Fatalf("%d applied: %v\n%s", n, err, plan)
			}
			if got := read(t, tt.Column); got != tt.Want {
				t.Errorf("got  %s\nwant %s\nby %s", got, tt.Want, plan)
			}
			if !strings.Contains(plan, tt.Shows) {
				t.Errorf("the plan does not say %s:\n%s", tt.Shows, plan)
			}
		})
	}
}
