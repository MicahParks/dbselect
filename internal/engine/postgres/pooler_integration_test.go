package postgres

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// TestPooler is what a connection through a pooler in transaction mode does that a direct one does not, on the
// compose PgBouncers and, for the hint without the option, Supavisor: the suite's own tests run through all three
// too (servers).
func TestPooler(t *testing.T) {
	url := os.Getenv("DBSELECT_TEST_PGBOUNCER_URL")
	if url == "" {
		t.Skip("DBSELECT_TEST_PGBOUNCER_URL is not set")
	}
	db := testDB(t, url)
	ctx := t.Context()

	t.Run("refuses what a session would hold past its transaction", func(t *testing.T) {
		console, err := db.Console(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer console.Close()
		got := collectOn(t, console, engine.ExecParams{SQL: "SELECT 1; SELECT pg_advisory_lock(4206); SELECT 2", MaxRows: 10})
		if got.kinds() != "started columns rows done started failed finished" {
			t.Fatalf("events = %s: %v", got.kinds(), got)
		}
		refused := got[5].GetFailed().GetError()
		if !strings.HasPrefix(refused.GetMessage(), "through a connection pooler, pg_advisory_lock") || refused.GetHint() == "" {
			t.Fatalf("refusal = %v", refused)
		}
		var held bool
		if err := db.pool.QueryRow(ctx, "SELECT EXISTS (SELECT FROM pg_locks WHERE locktype = 'advisory' AND objid = 4206)").Scan(&held); err != nil || held {
			t.Fatalf("the refused lock is held: %v, %v", held, err)
		}
		if got := collect(t, db, ctx, engine.ExecParams{SQL: "SET search_path = pg_catalog", MaxRows: 1, ReadOnly: true}); got.kinds() != "started failed finished" {
			t.Fatalf("an AI client's SET: %s: %v", got.kinds(), got)
		}
	})

	t.Run("runs what its transaction holds", func(t *testing.T) {
		console, err := db.Console(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer console.Close()
		enginetest.Run(t, console, "BEGIN")
		for _, sql := range []string{
			"SET LOCAL search_path = pgtest",
			"SELECT pg_advisory_xact_lock(4207)",
			"CREATE TEMP TABLE pooled_kept (id int) ON COMMIT DROP",
			"INSERT INTO pooled_kept VALUES (1)",
			"DECLARE kept CURSOR FOR SELECT id FROM people",
		} {
			enginetest.Run(t, console, sql)
		}
		got := collectOn(t, console, engine.ExecParams{SQL: "SELECT (SELECT count(*) FROM pooled_kept), current_setting('search_path')", MaxRows: 1})
		if cells := got[2].GetRows().GetRows()[0].GetCells(); cells[0].GetText() != "1" || cells[1].GetText() != "pgtest" {
			t.Fatalf("the transaction's own = %v", cells)
		}
		if err := console.(engine.Transactor).Commit(ctx); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("refuses a read-only session", func(t *testing.T) {
		if _, err := openParams(ctx, nil, engine.Params{URL: url, Pooler: true, ReadOnly: true, ConnectTimeout: 10 * time.Second}, ""); !errors.Is(err, engine.ErrPooledReadOnly) {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("edits rows by typed keys", func(t *testing.T) {
		if _, err := db.pool.Exec(ctx, `
CREATE TABLE pgtest.typed (id uuid PRIMARY KEY, n bigint, doc json, tags int[], at timestamptz);
CREATE TABLE pgtest.counted (id integer PRIMARY KEY, at timestamp);
INSERT INTO pgtest.typed VALUES ('7d0e6b1e-2f0c-4d8f-9a3b-5f1c2e4d6a7b', 1, '{"a": 1}', '{1,2}', '2026-11-26 10:00:00+00');
INSERT INTO pgtest.counted VALUES (1, '2026-11-26 10:00:00')`); err != nil {
			t.Fatal(err)
		}
		row := func(values map[string]string) *dbselectv1.NewRow {
			var cells []*dbselectv1.CellChange
			for column, text := range values {
				cells = append(cells, dbselectv1.CellChange_builder{Column: proto.String(column), Value: cell(text)}.Build())
			}
			return dbselectv1.NewRow_builder{Values: cells}.Build()
		}
		uuidKey := key("7d0e6b1e-2f0c-4d8f-9a3b-5f1c2e4d6a7b")
		changes := map[string]engine.Changes{
			"typed": {
				Updates: []*dbselectv1.RowUpdate{set(uuidKey, "doc", cell(`{"a": 2}`)), set(uuidKey, "tags", cell("{3,4}")), set(uuidKey, "at", cell("2026-11-27 11:30:00+00"))},
				Inserts: []*dbselectv1.NewRow{row(map[string]string{"id": "0b9e8c3a-1d2f-4e5a-8b6c-7d8e9f0a1b2c", "n": "9007199254740993", "doc": "[]", "tags": "{}", "at": "2026-01-01 00:00:00+00"})},
			},
			"counted": {
				Updates: []*dbselectv1.RowUpdate{set(key("1"), "at", cell("2026-11-27 12:00:00"))},
				Inserts: []*dbselectv1.NewRow{row(map[string]string{"id": "2"})},
			},
		}
		for table, c := range changes {
			if _, _, err := commit(ctx, db, table, c); err != nil {
				t.Fatalf("%s: %v", table, err)
			}
		}
		got := collect(t, db, ctx, engine.ExecParams{SQL: "SELECT doc::text, tags::text, at = '2026-11-27 11:30:00+00', (SELECT n FROM pgtest.typed WHERE id = '0b9e8c3a-1d2f-4e5a-8b6c-7d8e9f0a1b2c'), (SELECT at FROM pgtest.counted WHERE id = 1) FROM pgtest.typed WHERE n = 1", MaxRows: 1})
		if cells := got[2].GetRows().GetRows()[0].GetCells(); cells[0].GetText() != `{"a": 2}` || cells[1].GetText() != "{3,4}" || cells[2].GetText() != "t" || cells[3].GetText() != "9007199254740993" || cells[4].GetText() != "2026-11-27 12:00:00" {
			t.Fatalf("rows after the edits = %v", cells)
		}
		for table, keys := range map[string][]*dbselectv1.RowKey{"typed": {uuidKey}, "counted": {key("1"), key("2")}} {
			if _, _, err := commit(ctx, db, table, engine.Changes{Deletes: keys}); err != nil {
				t.Fatalf("delete from %s: %v", table, err)
			}
		}
	})

	t.Run("without the option, says to turn it on", func(t *testing.T) {
		for _, env := range []string{"DBSELECT_TEST_PGBOUNCER_URL", "DBSELECT_TEST_SUPAVISOR_URL"} {
			pooled := os.Getenv(env)
			if pooled == "" {
				continue
			}
			var described *dbselectv1.QueryError
			for range 3 {
				if described = unpooled(t, pooled); described != nil {
					break
				}
			}
			if described == nil || (described.GetCode() != "26000" && described.GetCode() != "42P05") || described.GetHint() != unpooledHint {
				t.Fatalf("%s: described = %v", env, described)
			}
		}
	})

	t.Run("keeping prepared statements, needs no option for them", func(t *testing.T) {
		prepared := os.Getenv("DBSELECT_TEST_PGBOUNCER_PREPARED_URL")
		if prepared == "" {
			t.Skip("DBSELECT_TEST_PGBOUNCER_PREPARED_URL is not set")
		}
		if described := unpooled(t, prepared); described != nil {
			t.Fatalf("described = %v", described)
		}
	})

	t.Run("refuses CockroachDB", func(t *testing.T) {
		cockroach := os.Getenv("DBSELECT_TEST_COCKROACHDB_URL")
		if cockroach == "" {
			t.Skip("DBSELECT_TEST_COCKROACHDB_URL is not set")
		}
		if _, err := openParams(ctx, nil, engine.Params{URL: cockroach, Pooler: true, ConnectTimeout: 10 * time.Second}, ""); !errors.Is(err, engine.ErrUnsupported) {
			t.Fatalf("err = %v", err)
		}
	})
}

// unpooled opens url three times without the option and reads each one's catalog in turn, five times: how the
// first failure is described, nil where none failed.
func unpooled(t *testing.T, url string) *dbselectv1.QueryError {
	t.Helper()
	ctx := t.Context()
	var dbs []*DB
	for range 3 {
		db, err := openParams(ctx, nil, engine.Params{URL: url, PoolSize: 2, ConnectTimeout: 10 * time.Second}, "")
		if err != nil {
			return describe(err)
		}
		t.Cleanup(db.Close)
		dbs = append(dbs, db)
	}
	for range 5 {
		for _, db := range dbs {
			if _, err := db.Catalog(context.WithoutCancel(ctx), false); err != nil {
				return describe(err)
			}
		}
	}
	return nil
}
