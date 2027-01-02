package redis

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
	for env := range servers {
		t.Run(env, func(t *testing.T) {
			if os.Getenv(env) == "" {
				t.Skip(env + " is not set")
			}
			enginetest.AloneHeard(t, enginetest.Alone{Driver: Driver{}, URL: at(os.Getenv(env), suiteDB),
				// The key is watched by its name before it is made.
				Sent: func(sent []byte, _ string) bool { return bytes.Contains(bytes.ToLower(sent), []byte("exec")) },
				Run: func(ctx context.Context, db engine.DB, name string) error {
					stmts, err := db.(engine.Editor).Plan(ctx, suiteDB, table, engine.Changes{Inserts: []*dbselectv1.NewRow{dbselectv1.NewRow_builder{Values: []*dbselectv1.CellChange{
						change("key", cell("alone:"+name)), change("type", cell("string")), change("value", cell("1")),
					}}.Build()}})
					if err != nil {
						t.Fatal(err)
					}
					return db.(engine.Editor).Apply(ctx, stmts)
				},
				There: func(t *testing.T, direct engine.DB, name string) bool {
					n, err := direct.(*DB).client(9).Del(context.WithoutCancel(t.Context()), "alone:"+name).Result()
					if err != nil {
						t.Fatal(err)
					}
					return n == 1
				},
			})
		})
	}
}
