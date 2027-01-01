package postgres

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func narrowDB(t *testing.T, url string, size int32) *DB {
	t.Helper()
	db, err := openParams(t.Context(), nil, engine.Params{URL: url, Pooler: serverOf(url).pooler, PoolSize: size, ApplicationName: "dbselect/test", ConnectTimeout: 10 * time.Second}, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	return db
}

func TestOneConnection(t *testing.T) {
	eachServer(t, func(t *testing.T, url string) {
		enginetest.OneConnection(t, enginetest.Narrow{DB: narrowDB(t, url, 1).wrap(), Schema: "public"})
	})
}

// It runs beside no other test: CockroachDB ends a transaction that makes a temporary table, as a cascade does, where
// another session changed a table meanwhile.
func TestCockroachOneConnection(t *testing.T) {
	for name, raw := range cockroachServers(t) {
		t.Run(name, func(t *testing.T) {
			enginetest.OneConnection(t, enginetest.Narrow{DB: narrowDB(t, raw, 1).wrap(), Schema: "public"})
		})
	}
}

// A view in the way of a change is described on the connection that holds it, and made again with one beside the pool.
func TestOneConnectionViews(t *testing.T) {
	eachServer(t, func(t *testing.T, url string) {
		remadeDB(t, url)
		db := narrowDB(t, url, 1).wrap().(*PostgreSQL)
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()
		changes := []*dbselectv1.SchemaChange{retype("orders", "total", "numeric(14, 2)")}
		remake, err := engine.RemakeViews(ctx, db, "remade", changes, refs(blockingViews(t, db)))
		if err != nil {
			t.Fatal(err)
		}
		stmts, err := engine.PlanSchemaAround(ctx, db, "remade", changes, remake)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := remake.Applier.ApplyDDL(ctx, stmts); err != nil {
			t.Error(err)
		}
		// What else uses a view is named on that connection too.
		view := blockingViews(t, db)[0]
		enginetest.Exec(t, db, "CREATE FUNCTION remade.takes("+ident(view.GetSchema(), view.GetName())+") RETURNS integer LANGUAGE sql AS 'SELECT 1'")
		views, err := db.BlockingViews(ctx, "remade", "orders", []string{"total"})
		if err != nil || !strings.Contains(views[0].GetByHand(), "takes") {
			t.Errorf("%v, %v", views, err)
		}
	})
}

// As many first reads at once as the pool has connections, of types it has not met: none may wait for a connection
// that the others hold.
func TestFirstReadsAtOnce(t *testing.T) {
	const size = 4
	eachServer(t, func(t *testing.T, url string) {
		wide := openDB(t, url)
		const drop = "DROP SCHEMA IF EXISTS first_reads CASCADE"
		enginetest.Exec(t, wide.wrap(), drop, "CREATE SCHEMA first_reads")
		defer enginetest.Exec(t, wide.wrap(), drop)
		for i := range size {
			enginetest.Exec(t, wide.wrap(),
				fmt.Sprintf("CREATE TYPE first_reads.kind%d AS ENUM ('a')", i),
				fmt.Sprintf("CREATE TABLE first_reads.t%d (kind first_reads.kind%d)", i, i))
		}
		for range 5 {
			db := narrowDB(t, url, size)
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			var wg sync.WaitGroup
			start := make(chan struct{})
			for i := range size {
				wg.Go(func() {
					<-start
					result, _, err := db.Rows(ctx, engine.RowsParams{Schema: "first_reads", Name: fmt.Sprintf("t%d", i), Limit: 10})
					if want := fmt.Sprintf("first_reads.kind%d", i); err != nil || result.GetColumns()[0].GetDataType() != want {
						t.Errorf("table %d: %v, %v", i, result.GetColumns(), err)
					}
				})
			}
			close(start)
			wg.Wait()
			cancel()
			db.Close()
		}
	})
}
