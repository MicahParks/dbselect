package clickhouse_test

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"os"
	"strconv"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/clickhouse"
	"github.com/MicahParks/dbselect/internal/session"
)

// The last statement of an import can end in an error with its rows in the table, which a materialized view reads
// after them, and a cancel within it must not be told as an import that kept nothing.
func TestImportEnd(t *testing.T) {
	raw := os.Getenv("DBSELECT_TEST_CLICKHOUSE_URL")
	if raw == "" {
		t.Skip("DBSELECT_TEST_CLICKHOUSE_URL is not set")
	}
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := sql.Open("clickhouse", raw)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = plain.Close() })
	row := func(n int) *dbselectv1.Row {
		cell := dbselectv1.Cell_builder{Text: proto.String(strconv.Itoa(n))}.Build()
		return dbselectv1.Row_builder{Cells: []*dbselectv1.Cell{cell, cell}}.Build()
	}
	for _, protocol := range []string{"native", "http"} {
		t.Run(protocol, func(t *testing.T) {
			at := *u
			if protocol == "http" {
				at.Host, at.RawQuery = u.Hostname()+":8124", "protocol=http"
			}
			db, err := clickhouse.Driver{}.Open(t.Context(), engine.Params{URL: at.String(), PoolSize: 4, ConnectTimeout: 10 * time.Second})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(db.Close)
			importer := db.(engine.Importer)
			exec := func(ctx context.Context, statements ...string) {
				t.Helper()
				for _, s := range statements {
					if _, err := plain.ExecContext(ctx, s); err != nil {
						t.Fatalf("%s: %v", s, err)
					}
				}
			}
			drop := []string{"DROP VIEW IF EXISTS import_end_view SYNC", "DROP TABLE IF EXISTS import_end_seen SYNC", "DROP TABLE IF EXISTS import_end SYNC"}
			t.Cleanup(func() { exec(context.Background(), drop...) })
			for name, c := range map[string]struct {
				view   string
				cancel time.Duration
				want   session.ImportEnd
			}{
				"a view that fails":               {"SELECT id, intDiv(1, v) AS v FROM import_end", 0, session.ImportEnd{Left: engine.RowRange{First: 1, Last: 1000}}},
				"a cancel while a slow view runs": {"SELECT id, v + sleepEachRow(0.001) AS v FROM import_end", 200 * time.Millisecond, session.ImportEnd{Committed: 1000}},
			} {
				t.Run(name, func(t *testing.T) {
					exec(t.Context(), drop...)
					exec(t.Context(),
						"CREATE TABLE import_end (id Int64, v Int64) ENGINE = MergeTree ORDER BY id",
						"CREATE TABLE import_end_seen (id Int64, v Int64) ENGINE = MergeTree ORDER BY id",
						"CREATE MATERIALIZED VIEW import_end_view TO import_end_seen AS "+c.view)
					conn := &session.Conn{DB: db}
					id, err := conn.BeginImport(func() (engine.Import, *dbselectv1.RelationDetails, error) {
						imp, err := importer.BeginImport(t.Context(), "dbselect", "import_end", []string{"id", "v"})
						return imp, nil, err
					})
					if err != nil {
						t.Fatal(err)
					}
					rows := make([]*dbselectv1.Row, 1000)
					for i := range rows {
						rows[i] = row(i)
					}
					if _, err := conn.ImportRows(t.Context(), id, rows); err != nil {
						t.Fatal(err)
					}
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					if c.cancel > 0 {
						time.AfterFunc(c.cancel, cancel)
					}
					err = commitOf(ctx, conn, id)
					if c.cancel > 0 && ctx.Err() == nil {
						t.Error("the commit ended before the cancel, which proves nothing")
					}
					if c.cancel == 0 && db.Describe(err) == nil {
						t.Errorf("err = %v", err)
					}
					if got := conn.CancelImport(id); got != c.want {
						t.Errorf("the import ended with %+v, want %+v (%v)", got, c.want, err)
					}
					var n int
					if err := plain.QueryRowContext(t.Context(), "SELECT count() FROM import_end").Scan(&n); err != nil || n != 1000 {
						t.Errorf("%d rows in the table, %v", n, err)
					}
				})
			}

			t.Run("a cancel before it", func(t *testing.T) {
				exec(t.Context(), drop...)
				exec(t.Context(), "CREATE TABLE import_end (id Int64, v Int64) ENGINE = MergeTree ORDER BY id")
				im, err := importer.BeginImport(t.Context(), "dbselect", "import_end", []string{"id", "v"})
				if err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithCancel(t.Context())
				cancel()
				if err := im.Insert(ctx, []*dbselectv1.Row{row(1)}); !errors.Is(err, context.Canceled) {
					t.Errorf("err = %v", err)
				}
				if left := im.(engine.Leaver).Left(); left != (engine.RowRange{}) {
					t.Errorf("rows %v are said to be left", left)
				}
			})
		})
	}
}

func commitOf(ctx context.Context, c *session.Conn, id string) error {
	_, _, err := c.CommitImport(ctx, id)
	return err
}
