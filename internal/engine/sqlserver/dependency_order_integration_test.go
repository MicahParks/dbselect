package sqlserver

import (
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// TestDependencyOrder holds an index's definition to the order it keeps each column in.
func TestDependencyOrder(t *testing.T) {
	eachOwned(t, func(t *testing.T, _, url string) {
		db := openAs(t, url, "dbselect")
		drop := []string{"DROP TABLE IF EXISTS deps5.runs", "DROP SCHEMA IF EXISTS deps5"}
		enginetest.Try(t, db, drop...)
		t.Cleanup(func() { enginetest.Try(t, db, drop...) })
		enginetest.Exec(t, db, "CREATE SCHEMA deps5",
			"CREATE TABLE deps5.runs (id INT NOT NULL, job INT NOT NULL, at DATE NOT NULL, CONSTRAINT runs_pk PRIMARY KEY (job, id DESC), CONSTRAINT runs_at UNIQUE (at DESC, id))",
			"CREATE INDEX runs_last ON deps5.runs (job, at DESC) INCLUDE (id)")
		level, err := engine.ListDependencies(t.Context(), db, engine.DependencyQuery{
			Object: enginetest.Object(aTable, "deps5", "runs"), Direction: dbselectv1.DependencyDirection_DEPENDENCY_DIRECTION_USED_BY,
		})
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]string{}
		for _, d := range level.GetDependencies() {
			got[d.GetObject().GetName()] = d.GetSource()
		}
		for name, want := range map[string]string{
			"runs_pk":   "PRIMARY KEY ([job], [id] DESC)",
			"runs_at":   "UNIQUE ([at] DESC, [id])",
			"runs_last": "CREATE NONCLUSTERED INDEX [runs_last] ON [deps5].[runs] ([job], [at] DESC) INCLUDE ([id])",
		} {
			if got[name] != want {
				t.Errorf("%s is %q, not %q", name, got[name], want)
			}
		}
	})
}
