package clickhouse

import (
	"bytes"
	"context"
	"os"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestAloneHeard(t *testing.T) {
	raw := os.Getenv(env)
	if raw == "" {
		t.Skip(env + " is not set")
	}
	t.Run("a schema change", func(t *testing.T) {
		enginetest.AloneHeard(t, enginetest.AloneDDL(Driver{}, raw, "dbselect", "CREATE TABLE %s (id Int64) ENGINE = MergeTree ORDER BY id", func(name string) string { return name }))
	})
	t.Run("an edit", func(t *testing.T) {
		db := enginetest.OpenURL(t, Driver{}, raw)
		const drop = "DROP TABLE IF EXISTS alone_heard"
		enginetest.Exec(t, db, drop, "CREATE TABLE alone_heard (name String) ENGINE = MergeTree ORDER BY name")
		t.Cleanup(func() { enginetest.Exec(t, db, drop) })
		enginetest.AloneHeard(t, enginetest.Alone{Driver: Driver{}, URL: raw,
			Run: func(ctx context.Context, db engine.DB, name string) error {
				value := dbselectv1.CellChange_builder{Column: new("name"), Value: dbselectv1.Cell_builder{Text: new(name)}.Build()}.Build()
				stmts, err := db.(engine.Editor).Plan(ctx, "dbselect", "alone_heard", engine.Changes{Inserts: []*dbselectv1.NewRow{dbselectv1.NewRow_builder{Values: []*dbselectv1.CellChange{value}}.Build()}})
				if err != nil {
					t.Fatal(err)
				}
				return db.(engine.Editor).Apply(ctx, stmts)
			},
			There: func(t *testing.T, direct engine.DB, name string) bool {
				n, err := direct.Count(context.WithoutCancel(t.Context()), "dbselect", "alone_heard", nil, "name = '"+name+"'")
				if err != nil {
					t.Fatal(err)
				}
				return n > 0
			},
			Sent: func(sent []byte, name string) bool {
				return bytes.Contains(sent, []byte("INSERT INTO")) && bytes.Contains(sent, []byte(name))
			},
		})
	})
}
