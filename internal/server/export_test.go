package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/config"
)

const (
	// exportRows is more rows than one batch of a result holds.
	exportRows = 3000
	// endlessSQL returns rows until it is stopped.
	endlessSQL = "WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n) SELECT i FROM n"
)

var numberedSQL = fmt.Sprintf("WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < %d) SELECT i AS id, 'row ' || i AS name, NULL AS note FROM n", exportRows)

type exported struct {
	progress []*dbselectv1.ExportProgress
	done     *dbselectv1.ExportDone
}

// export runs an export to its end.
func (b *browser) export(ctx context.Context, req *dbselectv1.ExportQueryRequest) (exported, error) {
	var out exported
	stream, err := b.db.ExportQuery(ctx, req)
	if err != nil {
		return out, err
	}
	defer func() { _ = stream.Close() }()
	for {
		event, err := stream.Receive()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return out, err
		}
		if event.HasProgress() {
			out.progress = append(out.progress, event.GetProgress())
		}
		if event.HasDone() {
			out.done = event.GetDone()
		}
	}
}

// postgresBrowser is a browser connected to the test PostgreSQL server, where the test's environment names one.
func postgresBrowser(t *testing.T) (*browser, string) {
	t.Helper()
	return postgresPool(t, config.Default().PoolSize)
}

// postgresPool is a browser whose connection holds so many of the server's for the app's own reads and writes.
func postgresPool(t *testing.T, size int32) (*browser, string) {
	t.Helper()
	url := os.Getenv("DBSELECT_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set DBSELECT_TEST_DATABASE_URL to run")
	}
	cfg := config.Default()
	cfg.PoolSize = size
	cfg.Connections = []config.Connection{{Name: "postgres", URL: url}}
	b := start(t, cfg).browser(t)
	return b, b.connect(t, saved("postgres")).GetId()
}

func sqliteBrowser(t *testing.T) (*browser, string) {
	t.Helper()
	_, b, id := seeded(t)
	return b, id
}

func TestExportQuery(t *testing.T) {
	engines := map[string]struct {
		open func(t *testing.T) (*browser, string)
		// noResult is a statement that returns no result set.
		noResult string
		// one is the number 1 as the engine's INSERT has it.
		one string
	}{
		"SQLite":     {open: sqliteBrowser, noResult: "CREATE TABLE made (v TEXT)", one: "1"},
		"PostgreSQL": {open: postgresBrowser, noResult: "SET application_name = 'export'", one: "'1'"},
	}
	for name, e := range engines {
		t.Run(name, func(t *testing.T) {
			b, id := e.open(t)
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			request := func(sql, path string, format dbselectv1.ExportFormat) dbselectv1.ExportQueryRequest_builder {
				return dbselectv1.ExportQueryRequest_builder{
					ConnectionId: proto.String(id),
					QueryId:      proto.String("export"),
					Sql:          proto.String(sql),
					Path:         proto.String(path),
					Format:       format.Enum(),
				}
			}
			gone := func(t *testing.T, path string) {
				t.Helper()
				for _, file := range []string{path, path + ".part"} {
					if _, err := os.Stat(file); !errors.Is(err, os.ErrNotExist) {
						t.Errorf("%s is left behind: %v", file, err)
					}
				}
			}

			t.Run("every row is written, in each format", func(t *testing.T) {
				var csv strings.Builder
				csv.WriteString("id,name,note\r\n")
				for i := 1; i <= exportRows; i++ {
					fmt.Fprintf(&csv, "%d,row %d,\r\n", i, i)
				}
				formats := map[string]struct {
					format dbselectv1.ExportFormat
					check  func(t *testing.T, file string)
				}{
					"CSV": {format: dbselectv1.ExportFormat_EXPORT_FORMAT_CSV, check: func(t *testing.T, file string) {
						if file != csv.String() {
							t.Errorf("the file is not the result's rows: %d bytes, want %d", len(file), csv.Len())
						}
					}},
					"JSON": {format: dbselectv1.ExportFormat_EXPORT_FORMAT_JSON, check: func(t *testing.T, file string) {
						var rows []map[string]*string
						if err := json.Unmarshal([]byte(file), &rows); err != nil {
							t.Fatal(err)
						}
						last := rows[len(rows)-1]
						if len(rows) != exportRows || *last["id"] != fmt.Sprint(exportRows) || *last["name"] != fmt.Sprintf("row %d", exportRows) || last["note"] != nil {
							t.Errorf("%d rows, the last %v", len(rows), last)
						}
					}},
					"SQL": {format: dbselectv1.ExportFormat_EXPORT_FORMAT_SQL, check: func(t *testing.T, file string) {
						lines := strings.Split(file, "\n")
						if len(lines) != exportRows+1 || lines[0] != `INSERT INTO "shop"."copies" ("id", "name", "note") VALUES (`+e.one+`, 'row 1', NULL);` || lines[exportRows] != "" {
							t.Errorf("%d lines, the first %q", len(lines), lines[0])
						}
					}},
				}
				for name, f := range formats {
					t.Run(name, func(t *testing.T) {
						path := filepath.Join(t.TempDir(), "rows")
						req := request(numberedSQL, path, f.format)
						req.Table = proto.String(`"shop"."copies"`)
						got, err := b.export(ctx, req.Build())
						if err != nil {
							t.Fatal(err)
						}
						file, err := os.ReadFile(path)
						if err != nil {
							t.Fatal(err)
						}
						f.check(t, string(file))
						if got.done.GetRows() != exportRows || got.done.GetBytes() != uint64(len(file)) || got.done.GetPath() != path {
							t.Errorf("done = %v, of a file of %d bytes at %s", got.done, len(file), path)
						}
						if len(got.progress) == 0 {
							t.Fatal("no progress was sent")
						}
						var rows, bytes uint64
						for _, p := range got.progress {
							if p.GetRows() < rows || p.GetBytes() < bytes || p.GetRows() > exportRows || p.GetBytes() > uint64(len(file)) {
								t.Errorf("progress %v after %d rows and %d bytes", p, rows, bytes)
							}
							rows, bytes = p.GetRows(), p.GetBytes()
						}
						if _, err := os.Stat(path + ".part"); !errors.Is(err, os.ErrNotExist) {
							t.Errorf("the part file is left behind: %v", err)
						}
					})
				}
			})

			t.Run("the cursor picks the statement", func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "rows.csv")
				const sql = "SELECT 1 AS a; SELECT 2 AS b"
				_, err := b.export(ctx, request(sql, path, dbselectv1.ExportFormat_EXPORT_FORMAT_CSV).Build())
				wantCode(t, err, connect.CodeInvalidArgument)
				gone(t, path)
				req := request(sql, path, dbselectv1.ExportFormat_EXPORT_FORMAT_CSV)
				req.Cursor = proto.Uint32(uint32(len(sql)))
				if _, err := b.export(ctx, req.Build()); err != nil {
					t.Fatal(err)
				}
				if file, err := os.ReadFile(path); err != nil || string(file) != "b\r\n2\r\n" {
					t.Errorf("the file holds %q, %v", file, err)
				}
			})

			t.Run("a file there is refused unless overwritten", func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "rows.csv")
				if err := os.WriteFile(path, []byte("kept"), 0o600); err != nil {
					t.Fatal(err)
				}
				req := request("SELECT 1 AS a", path, dbselectv1.ExportFormat_EXPORT_FORMAT_CSV)
				_, err := b.export(ctx, req.Build())
				wantCode(t, err, connect.CodeAlreadyExists)
				if file, err := os.ReadFile(path); err != nil || string(file) != "kept" {
					t.Errorf("the file holds %q, %v", file, err)
				}
				req.Overwrite = proto.Bool(true)
				if _, err := b.export(ctx, req.Build()); err != nil {
					t.Fatal(err)
				}
				if file, err := os.ReadFile(path); err != nil || string(file) != "a\r\n1\r\n" {
					t.Errorf("the file holds %q, %v", file, err)
				}
			})

			t.Run("a cancel leaves no file, and the tab runs beside it", func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "rows.csv")
				stream, err := b.db.ExportQuery(ctx, request(endlessSQL, path, dbselectv1.ExportFormat_EXPORT_FORMAT_CSV).Build())
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = stream.Close() }()
				if first, err := stream.Receive(); err != nil || first.GetProgress().GetRows() == 0 {
					t.Fatalf("the first event = %v, %v", first, err)
				}
				if _, err := os.Stat(path + ".part"); err != nil {
					t.Errorf("the rows are not written beside the file: %v", err)
				}
				if got, err := b.execute(ctx, query(id, "SELECT 1")); err != nil || got.kinds() != "started columns rows done finished" {
					t.Errorf("the tab beside the export: %s, %v", got.kinds(), err)
				}
				if _, err := b.db.CancelQuery(ctx, dbselectv1.CancelQueryRequest_builder{ConnectionId: proto.String(id), QueryId: proto.String("export")}.Build()); err != nil {
					t.Fatal(err)
				}
				for err == nil {
					_, err = stream.Receive()
				}
				wantCode(t, err, connect.CodeCanceled)
				gone(t, path)
			})

			t.Run("what gives no file", func(t *testing.T) {
				if got, err := b.execute(ctx, query(id, "CREATE TEMPORARY TABLE tab_only (v TEXT)")); err != nil || strings.Contains(got.kinds(), "failed") {
					t.Fatalf("the tab's temporary table: %s, %v", got.kinds(), err)
				}
				dir := t.TempDir()
				refused := map[string]struct {
					change   func(req *dbselectv1.ExportQueryRequest_builder)
					want     connect.Code
					database bool
				}{
					"a statement the database refuses": {change: func(r *dbselectv1.ExportQueryRequest_builder) { r.Sql = proto.String("SELECT * FROM no_such_table") }, want: connect.CodeInvalidArgument, database: true},
					"the tab's own temporary table":    {change: func(r *dbselectv1.ExportQueryRequest_builder) { r.Sql = proto.String("SELECT * FROM tab_only") }, want: connect.CodeInvalidArgument, database: true},
					"a statement of no result set":     {change: func(r *dbselectv1.ExportQueryRequest_builder) { r.Sql = proto.String(e.noResult) }, want: connect.CodeFailedPrecondition},
					"no statement":                     {change: func(r *dbselectv1.ExportQueryRequest_builder) { r.Sql = proto.String("-- nothing") }, want: connect.CodeInvalidArgument},
					"no format":                        {change: func(r *dbselectv1.ExportQueryRequest_builder) { r.Format = nil }, want: connect.CodeInvalidArgument},
					"no query id":                      {change: func(r *dbselectv1.ExportQueryRequest_builder) { r.QueryId = nil }, want: connect.CodeInvalidArgument},
					"a relative path":                  {change: func(r *dbselectv1.ExportQueryRequest_builder) { r.Path = proto.String("rows.csv") }, want: connect.CodeInvalidArgument},
					"a folder that is not there": {change: func(r *dbselectv1.ExportQueryRequest_builder) {
						r.Path = proto.String(filepath.Join(dir, "nowhere", "rows.csv"))
					}, want: connect.CodeInvalidArgument},
					"a connection the session lacks": {change: func(r *dbselectv1.ExportQueryRequest_builder) { r.ConnectionId = proto.String("nope") }, want: connect.CodeUnauthenticated},
				}
				for name, tt := range refused {
					t.Run(name, func(t *testing.T) {
						path := filepath.Join(t.TempDir(), "rows.csv")
						req := request("SELECT 1 AS a", path, dbselectv1.ExportFormat_EXPORT_FORMAT_CSV)
						tt.change(&req)
						_, err := b.export(ctx, req.Build())
						wantCode(t, err, tt.want)
						if tt.database && queryError(t, err).GetMessage() == "" {
							t.Errorf("%v carries nothing of the database's", err)
						}
						gone(t, path)
					})
				}
			})
		})
	}
}

// TestExportFileRows writes every row of a data file that its grid's filters keep, in the grid's order and as the
// file has them, and nothing where the file could not be read to its end.
func TestExportFileRows(t *testing.T) {
	folder := t.TempDir()
	write := func(name, text string) string {
		path := filepath.Join(folder, name)
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	var many strings.Builder
	many.WriteString("id,price,note\n")
	for i := range 12000 {
		fmt.Fprintf(&many, "%d,%d.50,\"\"\n", i, i%100)
	}
	many.WriteString("12000,007,,left over\n")
	orders := write("orders.csv", many.String())
	broken := write("broken.csv", "id\n1\n2\n\"3\n4\n")
	part := write("new.csv.part", "id\n1\n")
	cfg := config.Default()
	cfg.Connections = []config.Connection{{Name: "files", Engine: "files", Files: []config.DataFile{{Path: orders}, {Path: broken}, {Path: part}}}}
	b := start(t, cfg).browser(t)
	id := b.connect(t, saved("files")).GetId()
	export := func(ctx context.Context, path, name string, change func(r *dbselectv1.GetRowsRequest_builder)) (exported, error) {
		rows := dbselectv1.GetRowsRequest_builder{Schema: new("main"), Name: &name}
		if change != nil {
			change(&rows)
		}
		return b.export(ctx, dbselectv1.ExportQueryRequest_builder{
			ConnectionId: &id, QueryId: new("x"), Path: &path, Overwrite: new(true),
			Format: dbselectv1.ExportFormat_EXPORT_FORMAT_CSV.Enum(), Rows: rows.Build(),
		}.Build())
	}
	read := func(path string) []string {
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Split(strings.TrimSuffix(string(got), "\r\n"), "\r\n")
	}

	all := filepath.Join(folder, "all.csv")
	out, err := export(t.Context(), all, "orders", nil)
	if lines := read(all); err != nil || out.done.GetRows() != 12001 || len(lines) != 12002 || lines[1] != `0,0.50,"",` || lines[12001] != "12000,007,,left over" {
		t.Errorf("%d rows, the first %q and the last %q, %v", out.done.GetRows(), lines[1], lines[len(lines)-1], err)
	}

	some := filepath.Join(folder, "some.csv")
	out, err = export(t.Context(), some, "orders", func(r *dbselectv1.GetRowsRequest_builder) {
		r.Where = new("id >= 1000")
		r.Filters = []*dbselectv1.ColumnFilter{dbselectv1.ColumnFilter_builder{Contains: new("99.5")}.Build()}
		r.Sort = []*dbselectv1.SortKey{dbselectv1.SortKey_builder{Column: new("id"), Descending: new(true)}.Build()}
		r.Offset, r.PageSize = proto.Uint64(50), proto.Uint32(25)
	})
	if lines := read(some); err != nil || out.done.GetRows() != 110 || lines[1] != `11999,99.50,"",` || lines[110] != `1099,99.50,"",` {
		t.Errorf("%d rows kept, the first %q, %v", out.done.GetRows(), lines[1], err)
	}

	none := filepath.Join(folder, "none.csv")
	out, err = export(t.Context(), none, "orders", func(r *dbselectv1.GetRowsRequest_builder) { r.Where = new("id < 0") })
	if lines := read(none); err != nil || out.done == nil || out.done.GetRows() != 0 || len(lines) != 1 {
		t.Errorf("%d lines for no row, %v", len(lines), err)
	}

	cut := filepath.Join(folder, "cut.csv")
	if _, err := export(t.Context(), cut, "broken", nil); err == nil {
		t.Error("a file that could not be read to its end was exported")
	}
	if _, err := os.Stat(cut); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("an export that failed left a file, %v", err)
	}
	if _, err := export(t.Context(), orders, "orders", nil); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("an export over the file it reads gave %v", err)
	}
	beside := strings.TrimSuffix(part, ".part")
	if _, err := export(t.Context(), beside, "orders", nil); err != nil || len(read(beside)) != 12002 || len(read(part)) != 1 {
		t.Errorf("an export beside a file it reads, of the name it would first be written under, gave %v", err)
	}
	if got, err := os.ReadFile(orders); err != nil || string(got) != many.String() {
		t.Errorf("the file it reads was written, %v", err)
	}
}
