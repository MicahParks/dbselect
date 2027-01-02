package service

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/gen/dbselect/v1/dbselectv1connect"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/files"
	"github.com/MicahParks/dbselect/internal/engine/sqlite"
	"github.com/MicahParks/dbselect/internal/resultfile"
	"github.com/MicahParks/dbselect/internal/session"
)

func TestExportRun(t *testing.T) {
	columns := dbselectv1.ExecuteQueryResponse_builder{Columns: dbselectv1.ResultColumns_builder{
		Columns: []*dbselectv1.ResultColumn{dbselectv1.ResultColumn_builder{Name: proto.String("a")}.Build()},
	}.Build()}.Build()
	rows := dbselectv1.ExecuteQueryResponse_builder{Rows: dbselectv1.RowBatch_builder{
		Rows: []*dbselectv1.Row{engine.RowOf([][]byte{[]byte("1")}), engine.RowOf([][]byte{[]byte("2")})},
	}.Build()}.Build()
	done := func(d dbselectv1.StatementDone_builder) *dbselectv1.ExecuteQueryResponse {
		return dbselectv1.ExecuteQueryResponse_builder{Done: d.Build()}.Build()
	}
	failed := dbselectv1.ExecuteQueryResponse_builder{Failed: dbselectv1.StatementFailed_builder{
		Error: dbselectv1.QueryError_builder{Message: proto.String("no such table")}.Build(),
	}.Build()}.Build()
	finished := func(cancelled bool) *dbselectv1.ExecuteQueryResponse {
		return engine.Finished(time.Now(), cancelled, 1, dbselectv1.TransactionState_TRANSACTION_STATE_UNSPECIFIED)
	}
	whole := done(dbselectv1.StatementDone_builder{RowCount: proto.Uint64(2)})
	lost := errors.New("the connection was lost")

	tests := map[string]struct {
		events []*dbselectv1.ExecuteQueryResponse
		// stops is the event the export itself stops the statement at, by what it returns.
		stops int
		// err is what the run returned, where no event stopped it.
		err error
		// want is why there is no file, or zero for a file.
		want connect.Code
		file string
	}{
		"a result's rows":                    {events: []*dbselectv1.ExecuteQueryResponse{columns, rows, rows, whole, finished(false)}, file: "a\r\n1\r\n2\r\n1\r\n2\r\n"},
		"a result of no rows":                {events: []*dbselectv1.ExecuteQueryResponse{columns, whole, finished(false)}, file: "a\r\n"},
		"a second result set":                {events: []*dbselectv1.ExecuteQueryResponse{columns, rows, columns}, stops: 2, want: connect.CodeInvalidArgument},
		"a statement of no result":           {events: []*dbselectv1.ExecuteQueryResponse{whole, finished(false)}, want: connect.CodeFailedPrecondition},
		"a result the database cut short":    {events: []*dbselectv1.ExecuteQueryResponse{columns, rows, done(dbselectv1.StatementDone_builder{RowCount: proto.Uint64(2), Truncated: proto.Bool(true)}), finished(false)}, want: connect.CodeFailedPrecondition},
		"a result whose count stopped early": {events: []*dbselectv1.ExecuteQueryResponse{columns, rows, done(dbselectv1.StatementDone_builder{RowCount: proto.Uint64(2), RowCountCapped: proto.Bool(true)}), finished(false)}, want: connect.CodeFailedPrecondition},
		"a statement the database refused":   {events: []*dbselectv1.ExecuteQueryResponse{failed, finished(false)}, want: connect.CodeInvalidArgument},
		"a statement that failed mid-result": {events: []*dbselectv1.ExecuteQueryResponse{columns, rows, failed, finished(false)}, want: connect.CodeInvalidArgument},
		"a cancel":                           {events: []*dbselectv1.ExecuteQueryResponse{columns, rows, failed, finished(true)}, want: connect.CodeCanceled},
		"more than one statement":            {err: engine.ErrManyStatements, want: connect.CodeInvalidArgument},
		"a run that broke":                   {events: []*dbselectv1.ExecuteQueryResponse{columns, rows}, err: lost, want: connect.CodeUnknown},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			var file bytes.Buffer
			buf := bufio.NewWriter(&file)
			w, err := resultfile.New(buf, resultfile.Options{Format: dbselectv1.ExportFormat_EXPORT_FORMAT_CSV})
			if err != nil {
				t.Fatal(err)
			}
			var progress []*dbselectv1.ExportProgress
			counted := &countingWriter{w: &file}
			buf.Reset(counted)
			written := func() uint64 { return counted.n + uint64(buf.Buffered()) }
			run := &exportRun{rows: w, written: written, path: "/tmp/rows.csv", send: func(r *dbselectv1.ExportQueryResponse) error {
				progress = append(progress, r.GetProgress())
				return nil
			}}
			runErr := tt.err
			for i, event := range tt.events {
				if err := run.event(event); err != nil {
					if tt.stops != i {
						t.Fatalf("event %d stopped the statement: %v", i, err)
					}
					runErr = err
					break
				}
			}
			got := run.ended(context.Background(), runErr)
			if tt.want == 0 {
				if got != nil {
					t.Fatalf("ended = %v", got)
				}
				if err := errors.Join(w.End(), buf.Flush()); err != nil {
					t.Fatal(err)
				}
				if file.String() != tt.file || written() != uint64(file.Len()) {
					t.Errorf("the file holds %q, counted as %d bytes; want %q", file.String(), written(), tt.file)
				}
				if len(tt.file) > len("a\r\n") && (len(progress) == 0 || progress[0].GetRows() != 2 || progress[0].GetBytes() != uint64(len("a\r\n1\r\n2\r\n"))) {
					t.Errorf("progress = %v", progress)
				}
				return
			}
			if code := connect.CodeOf(got); got == nil || code != tt.want {
				t.Errorf("ended = %v, want code %v", got, tt.want)
			}
		})
	}
}

// TestKeepsDumpFolder refuses to write over any file of a dump that is a folder, whichever of its paths opened it.
func TestKeepsDumpFolder(t *testing.T) {
	folder := t.TempDir()
	if err := os.CopyFS(folder, os.DirFS("../engine/files/testdata/dumps/small-folder")); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{folder, filepath.Join(folder, "toc.dat")} {
		db, err := files.Driver{}.Open(t.Context(), engine.Params{Files: []*dbselectv1.DataFile{dbselectv1.DataFile_builder{Path: &path}.Build()}})
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		for name, refused := range map[string]bool{"toc.dat": true, "3476.dat.gz": true, "new.csv": false} {
			if err := keepsDataFiles(db, filepath.Join(folder, name)); (err != nil) != refused {
				t.Errorf("%s of %s: %v", name, path, err)
			}
		}
		if err := keepsDataFiles(db, filepath.Join(t.TempDir(), "3476.dat.gz")); err != nil {
			t.Errorf("a file elsewhere: %v", err)
		}
	}
}

// An export never replaces the database it reads, whose file the connection would go on reading unseen.
func TestKeepsDatabaseFile(t *testing.T) {
	folder := t.TempDir()
	path := filepath.Join(folder, "notes.db")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := sqlite.Driver{}.Open(t.Context(), engine.Params{File: path})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for name, refused := range map[string]bool{"notes.db": true, "notes.csv": false} {
		if err := keepsDataFiles(db, filepath.Join(folder, name)); (err != nil) != refused {
			t.Errorf("%s: %v", name, err)
		}
	}
}

type someDB struct{ engine.DB }

// breaking is a database whose every read of a table's rows panics.
type breaking struct {
	engine.DataComparer
	someDB
}

func (breaking) Info() engine.Info { return engine.Info{Engine: dbselectv1.Engine_ENGINE_SQLITE} }

func (breaking) ExportRows(context.Context, string, engine.RowsParams, func([]*dbselectv1.ResultColumn, []*dbselectv1.Row) error) error {
	panic("a row that breaks")
}

// TestExportPanics leaves no file where an export panics, which the server answers and runs on after.
func TestExportPanics(t *testing.T) {
	sess := session.NewManager(session.Idle{}).Create()
	sess.Add("c", breaking{}, "", session.Marks{})
	ctx := session.NewContext(t.Context(), sess)
	for name, export := range map[string]func(path string) error{
		"to read": func(path string) error {
			return (&Service{}).ExportQuery(ctx, dbselectv1.ExportQueryRequest_builder{
				ConnectionId: proto.String("c"), QueryId: proto.String("q"), Path: &path,
				Format: dbselectv1.ExportFormat_EXPORT_FORMAT_CSV.Enum(), Rows: &dbselectv1.GetRowsRequest{},
			}.Build(), dbselectv1connect.DbSelectServiceExportQueryServerStream{})
		},
		"to edit": func(path string) error {
			return (&Service{}).ExportForEditing(ctx, dbselectv1.ExportForEditingRequest_builder{
				ConnectionId: proto.String("c"), Table: proto.String("t"), Path: &path,
			}.Build(), dbselectv1connect.DbSelectServiceExportForEditingServerStream{})
		},
	} {
		t.Run(name, func(t *testing.T) {
			folder := t.TempDir()
			func() {
				defer func() {
					if recover() == nil {
						t.Error("the export did not panic")
					}
				}()
				t.Errorf("the export ended: %v", export(filepath.Join(folder, "rows")))
			}()
			if left, err := os.ReadDir(folder); err != nil || len(left) > 0 {
				t.Errorf("the folder holds %v, %v", left, err)
			}
		})
	}
}
