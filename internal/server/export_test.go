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
	url := os.Getenv("DBSELECT_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set DBSELECT_TEST_DATABASE_URL to run")
	}
	cfg := config.Default()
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
	}{
		"SQLite":     {open: sqliteBrowser, noResult: "CREATE TABLE made (v TEXT)"},
		"PostgreSQL": {open: postgresBrowser, noResult: "SET application_name = 'export'"},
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
						if len(lines) != exportRows+1 || lines[0] != `INSERT INTO "shop"."copies" ("id", "name", "note") VALUES ('1', 'row 1', NULL);` || lines[exportRows] != "" {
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
