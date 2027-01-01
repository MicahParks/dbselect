package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connectproto"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

func (b *browser) readParquet(ctx context.Context, req *dbselectv1.ReadParquetFileRequest) (*dbselectv1.ParquetFile, error) {
	stream, err := b.db.ReadParquetFile(ctx, req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = stream.Close() }()
	var file *dbselectv1.ParquetFile
	for {
		event, err := stream.Receive()
		if errors.Is(err, io.EOF) {
			return file, nil
		}
		if err != nil {
			return nil, err
		}
		if event.HasFile() {
			file = event.GetFile()
		}
	}
}

func (b *browser) importParquet(ctx context.Context, req *dbselectv1.ImportParquetFileRequest) (rows uint64, err error) {
	stream, err := b.db.ImportParquetFile(ctx, req)
	if err != nil {
		return 0, err
	}
	defer func() { _ = stream.Close() }()
	for {
		event, err := stream.Receive()
		if errors.Is(err, io.EOF) {
			return rows, nil
		}
		if err != nil {
			return rows, err
		}
		rows = event.GetRowsInserted()
	}
}

// parquetRefusal is what a refused request says is wrong with its Parquet file.
func parquetRefusal(t *testing.T, err error) *dbselectv1.ParquetRefusal {
	t.Helper()
	var cerr *connect.Error
	if !errors.As(err, &cerr) {
		t.Fatalf("err = %v, not a connect error", err)
	}
	for _, detail := range cerr.Details() {
		if msg, err := connectproto.UnmarshalErrorDetail(detail); err == nil {
			if refusal, ok := msg.(*dbselectv1.ParquetRefusal); ok {
				return refusal
			}
		}
	}
	t.Fatalf("%v carries no refusal", err)
	return nil
}

func TestParquet(t *testing.T) {
	engines := map[string]struct {
		open         func(t *testing.T) (*browser, string)
		schema       string
		dates        string
		notes        string
		wantAsText   []string
		wantDateType string
	}{
		"SQLite":     {open: sqliteBrowser, schema: "main", dates: "'2026-01-31'", notes: "NULL", wantAsText: []string{"note"}, wantDateType: "STRING"},
		"PostgreSQL": {open: postgresBrowser, schema: "public", dates: "DATE '2026-01-31'", notes: "ARRAY[1, 2]", wantAsText: []string{"note"}, wantDateType: "DATE"},
		// The import holds the only connection, so what else it needs is read before it begins.
		"PostgreSQL on one connection": {
			open:   func(t *testing.T) (*browser, string) { return postgresPool(t, 1) },
			schema: "public", dates: "DATE '2026-01-31'", notes: "ARRAY[1, 2]", wantAsText: []string{"note"}, wantDateType: "DATE",
		},
	}
	for name, e := range engines {
		t.Run(name, func(t *testing.T) {
			b, id := e.open(t)
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			run := func(sql string) events {
				t.Helper()
				got, err := b.execute(ctx, query(id, sql))
				if err != nil || strings.Contains(got.kinds(), "failed") {
					t.Fatalf("%s: %s, %v", sql, got.kinds(), err)
				}
				return got
			}
			path := filepath.Join(t.TempDir(), "rows.parquet")
			sql := fmt.Sprintf("WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < %d) SELECT i AS id, 'row ' || i AS name, %s AS born, %s AS note FROM n", exportRows, e.dates, e.notes)
			got, err := b.export(ctx, dbselectv1.ExportQueryRequest_builder{
				ConnectionId: proto.String(id), QueryId: proto.String("export"), Sql: proto.String(sql), Path: proto.String(path),
				Format: dbselectv1.ExportFormat_EXPORT_FORMAT_PARQUET.Enum(),
			}.Build())
			if err != nil {
				t.Fatal(err)
			}
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			if got.done.GetRows() != exportRows || got.done.GetBytes() != uint64(info.Size()) || !slices.Equal(got.done.GetParquet().GetAsText(), e.wantAsText) {
				t.Errorf("done = %v, the file is %d bytes", got.done, info.Size())
			}

			file, err := b.readParquet(ctx, dbselectv1.ReadParquetFileRequest_builder{Path: proto.String(path), SkipRows: proto.Uint64(2000), MaxRows: proto.Uint32(2)}.Build())
			if err != nil {
				t.Fatal(err)
			}
			if len(file.GetRows()) != 2 || file.GetRows()[0].GetCells()[1].GetText() != "row 2001" || file.GetTotalRows() != exportRows || file.GetColumns()[2].GetType() != e.wantDateType {
				t.Errorf("the file reads as %v", file)
			}
			file, err = b.readParquet(ctx, dbselectv1.ReadParquetFileRequest_builder{Path: proto.String(path), Measure: proto.Bool(true)}.Build())
			if err != nil {
				t.Fatal(err)
			}
			if m := file.GetColumns()[1].GetMeasures(); m.GetFilled() != exportRows || m.GetLength() != uint64(len("row 3000")) {
				t.Errorf("the names measure %v", m)
			}

			run("CREATE TABLE parquet_copy (id BIGINT PRIMARY KEY, title VARCHAR(100), born DATE)")
			t.Cleanup(func() {
				_, _ = b.execute(context.WithoutCancel(t.Context()), query(id, "DROP TABLE parquet_copy"))
			})
			begin := func() string {
				t.Helper()
				resp, err := b.db.BeginImport(ctx, dbselectv1.BeginImportRequest_builder{ConnectionId: proto.String(id), Schema: proto.String(e.schema), Name: proto.String("parquet_copy"), Columns: []string{"title", "id", "born"}, Parquet: proto.Bool(true)}.Build())
				if err != nil {
					t.Fatal(err)
				}
				return resp.GetImportId()
			}
			request := func(imp, path, version string) *dbselectv1.ImportParquetFileRequest {
				column := func(source uint32, name string) *dbselectv1.ParquetMapping {
					return dbselectv1.ParquetMapping_builder{Source: &source, Column: &name}.Build()
				}
				return dbselectv1.ImportParquetFileRequest_builder{
					ConnectionId: proto.String(id), ImportId: &imp, Path: &path, Version: &version,
					Columns: []*dbselectv1.ParquetMapping{column(1, "title"), column(0, "id"), column(2, "born")},
				}.Build()
			}
			cancelled := func(imp string) {
				t.Helper()
				if _, err := b.db.CancelImport(ctx, dbselectv1.CancelImportRequest_builder{ConnectionId: proto.String(id), ImportId: &imp}.Build()); err != nil {
					t.Fatal(err)
				}
			}

			imp := begin()
			_, err = b.importParquet(ctx, request(imp, path, "another"))
			wantCode(t, err, connect.CodeInvalidArgument)
			if r := parquetRefusal(t, err).GetReason(); r != dbselectv1.ParquetRefusalReason_PARQUET_REFUSAL_REASON_CHANGED {
				t.Errorf("a file changed is refused for %v", r)
			}
			rows, err := b.importParquet(ctx, request(imp, path, file.GetVersion()))
			if err != nil || rows != exportRows {
				t.Fatalf("%d rows, %v", rows, err)
			}
			if _, err := b.db.CommitImport(ctx, dbselectv1.CommitImportRequest_builder{ConnectionId: proto.String(id), ImportId: &imp}.Build()); err != nil {
				t.Fatal(err)
			}
			var cells []*dbselectv1.Cell
			for _, event := range run("SELECT count(*), min(title), max(born) FROM parquet_copy") {
				if event.HasRows() {
					cells = event.GetRows().GetRows()[0].GetCells()
				}
			}
			if cells[0].GetText() != fmt.Sprint(exportRows) || cells[1].GetText() != "row 1" || cells[2].GetText() != "2026-01-31" {
				t.Errorf("the table holds %v", cells)
			}

			imp = begin()
			_, err = b.importParquet(ctx, request(imp, path, file.GetVersion()))
			wantCode(t, err, connect.CodeInvalidArgument)
			if row := queryError(t, err).GetRow(); row != 1 && e.schema == "public" {
				t.Errorf("the row refused is %d, want 1", row)
			}
			cancelled(imp)

			whole, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			broken := filepath.Join(t.TempDir(), "broken.parquet")
			half := slices.Clone(whole)
			for i := len(half) / 4; i < len(half)/4+200; i++ {
				half[i] ^= 0xff
			}
			if err := os.WriteFile(broken, half, 0o600); err != nil {
				t.Fatal(err)
			}
			_, err = b.readParquet(ctx, dbselectv1.ReadParquetFileRequest_builder{Path: &broken, Measure: proto.Bool(true)}.Build())
			wantCode(t, err, connect.CodeInvalidArgument)
			if r := parquetRefusal(t, err); r.GetReason() != dbselectv1.ParquetRefusalReason_PARQUET_REFUSAL_REASON_DAMAGED || r.GetDetail() == "" || r.GetSizeBytes() != uint64(len(half)) {
				t.Errorf("a damaged file is refused as %v", r)
			}
			_, err = b.readParquet(ctx, dbselectv1.ReadParquetFileRequest_builder{Path: proto.String("rows.parquet")}.Build())
			wantCode(t, err, connect.CodeInvalidArgument)
			_, err = b.readParquet(ctx, dbselectv1.ReadParquetFileRequest_builder{Path: proto.String(filepath.Join(t.TempDir(), "none.parquet"))}.Build())
			wantCode(t, err, connect.CodeNotFound)
		})
	}
}

func TestParquetExportCancelled(t *testing.T) {
	b, id := sqliteBrowser(t)
	path := filepath.Join(t.TempDir(), "rows.parquet")
	stream, err := b.db.ExportQuery(t.Context(), dbselectv1.ExportQueryRequest_builder{
		ConnectionId: proto.String(id), QueryId: proto.String("export"), Sql: proto.String(endlessSQL), Path: &path, Format: dbselectv1.ExportFormat_EXPORT_FORMAT_PARQUET.Enum(),
	}.Build())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stream.Close() }()
	if first, err := stream.Receive(); err != nil || first.GetProgress().GetRows() == 0 {
		t.Fatalf("the first event = %v, %v", first, err)
	}
	if _, err := b.db.CancelQuery(t.Context(), dbselectv1.CancelQueryRequest_builder{ConnectionId: proto.String(id), QueryId: proto.String("export")}.Build()); err != nil {
		t.Fatal(err)
	}
	for err == nil {
		_, err = stream.Receive()
	}
	wantCode(t, err, connect.CodeCanceled)
	if left, _ := os.ReadDir(filepath.Dir(path)); len(left) != 0 {
		t.Errorf("%v is left behind", left)
	}
}

func TestEncodeParquet(t *testing.T) {
	b, _ := sqliteBrowser(t)
	column := func(name, dataType string, category dbselectv1.TypeCategory) *dbselectv1.ResultColumn {
		return dbselectv1.ResultColumn_builder{Name: &name, DataType: &dataType, Category: &category}.Build()
	}
	row := dbselectv1.Row_builder{Cells: []*dbselectv1.Cell{dbselectv1.Cell_builder{Text: proto.String("1.50")}.Build(), dbselectv1.Cell_builder{IsNull: proto.Bool(true)}.Build()}}.Build()
	resp, err := b.db.EncodeParquet(t.Context(), dbselectv1.EncodeParquetRequest_builder{
		Engine:  dbselectv1.Engine_ENGINE_POSTGRESQL.Enum(),
		Columns: []*dbselectv1.ResultColumn{column("price", "numeric(10,2)", dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER), column("tags", "text[]", dbselectv1.TypeCategory_TYPE_CATEGORY_ARRAY)},
		Rows:    []*dbselectv1.Row{row},
	}.Build())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(resp.GetLosses().GetAsText(), []string{"tags"}) {
		t.Errorf("losses are %v", resp.GetLosses())
	}
	path := filepath.Join(t.TempDir(), "grid.parquet")
	if err := os.WriteFile(path, resp.GetFile(), 0o600); err != nil {
		t.Fatal(err)
	}
	file, err := b.readParquet(t.Context(), dbselectv1.ReadParquetFileRequest_builder{Path: &path, MaxRows: proto.Uint32(5)}.Build())
	if err != nil {
		t.Fatal(err)
	}
	if cells := file.GetRows()[0].GetCells(); file.GetColumns()[0].GetType() != "DECIMAL(10,2)" || cells[0].GetText() != "1.50" || !cells[1].GetIsNull() {
		t.Errorf("the file reads as %v", file)
	}
	_, err = b.db.EncodeParquet(t.Context(), &dbselectv1.EncodeParquetRequest{})
	wantCode(t, err, connect.CodeInvalidArgument)
}
