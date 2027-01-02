package mongodb

import (
	"bytes"
	"context"
	"errors"
	"net/url"
	"os"
	"testing"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// inserting is the plan of an insert of one document, by its _id.
func inserting(t *testing.T, db engine.DB, name, id string) []engine.Statement {
	t.Helper()
	stmts, err := db.(engine.Editor).Plan(t.Context(), "dbselect", name, engine.Changes{Inserts: []*dbselectv1.NewRow{dbselectv1.NewRow_builder{Values: []*dbselectv1.CellChange{
		dbselectv1.CellChange_builder{Column: new("_id"), Value: dbselectv1.Cell_builder{Text: new(id)}.Build()}.Build(),
	}}.Build()}})
	if err != nil {
		t.Fatal(err)
	}
	return stmts
}

func TestAloneHeard(t *testing.T) {
	const env = "DBSELECT_TEST_MONGODB_STANDALONE_URL"
	raw := os.Getenv(env)
	if raw == "" {
		t.Skipf("%s is not set", env)
	}
	db := enginetest.OpenURL(t, Driver{}, raw)
	const drop = "db.alone_heard.drop()"
	enginetest.Exec(t, db, drop, `db.createCollection("alone_heard")`)
	t.Cleanup(func() { enginetest.Exec(t, db, drop) })
	t.Run("an edit", func(t *testing.T) {
		enginetest.AloneHeard(t, enginetest.Alone{Driver: Driver{}, URL: raw,
			Run: func(ctx context.Context, db engine.DB, name string) error {
				return db.(engine.Editor).Apply(ctx, inserting(t, db, "alone_heard", name))
			},
			There: func(t *testing.T, direct engine.DB, name string) bool {
				err := direct.(engine.Editor).Apply(context.WithoutCancel(t.Context()), inserting(t, direct, "alone_heard", name))
				if err != nil && direct.Describe(err) == nil {
					t.Fatal(err)
				}
				return err != nil
			},
			Sent: func(sent []byte, name string) bool {
				return bytes.Contains(sent, []byte("insert")) && bytes.Contains(sent, []byte(name))
			},
		})
	})
	t.Run("a drop", func(t *testing.T) {
		enginetest.AloneHeard(t, enginetest.Alone{Driver: Driver{}, URL: raw,
			Run: func(ctx context.Context, far engine.DB, name string) error {
				enginetest.Exec(t, db, `db.createCollection("dropped_`+name+`")`)
				stmts, err := far.(engine.TableDropper).PlanDrop("dbselect", "dropped_"+name)
				if err != nil {
					t.Fatal(err)
				}
				_, err = far.(engine.DDLApplier).ApplyDDL(ctx, stmts)
				return err
			},
			There: func(t *testing.T, direct engine.DB, name string) bool {
				_, err := direct.Relation(context.WithoutCancel(t.Context()), "dbselect", "dropped_"+name)
				if err != nil && !errors.Is(err, engine.ErrRelationNotFound) {
					t.Fatal(err)
				}
				return err != nil
			},
			Sent: func(sent []byte, name string) bool {
				return bytes.Contains(sent, []byte("drop\x00")) && bytes.Contains(sent, []byte("dropped_"+name))
			},
		})
	})
}

// A write concern that the set can't meet is refused after the transaction is kept.
func TestCommitConcern(t *testing.T) {
	raw := os.Getenv(env)
	if raw == "" {
		t.Skipf("%s is not set", env)
	}
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	direct := enginetest.OpenURL(t, Driver{}, raw)
	const drop = "db.commit_concern.drop()"
	enginetest.Exec(t, direct, drop, `db.createCollection("commit_concern")`)
	t.Cleanup(func() { enginetest.Exec(t, direct, drop) })
	for w, options := range map[string]string{"more than the set has": "5", "a tag that none has": "nowhere"} {
		t.Run(w, func(t *testing.T) {
			settings := u.Query()
			settings.Set("w", options)
			far := *u
			far.RawQuery = settings.Encode()
			db := enginetest.OpenURL(t, Driver{}, far.String())
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			err := db.(engine.Editor).Apply(ctx, inserting(t, db, "commit_concern", options))
			again := direct.(engine.Editor).Apply(t.Context(), inserting(t, direct, "commit_concern", options))
			t.Logf("%v; again %v", err, again)
			if (again != nil) != (err == nil || errors.Is(err, engine.ErrCommitUnheard)) {
				t.Errorf("the commit: %v, and it is there %v", err, again != nil)
			}
		})
	}
}
