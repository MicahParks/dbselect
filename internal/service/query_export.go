package service

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"time"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/gen/dbselect/v1/dbselectv1connect"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/across"
	"github.com/MicahParks/dbselect/internal/outfile"
	"github.com/MicahParks/dbselect/internal/parquetfile"
	"github.com/MicahParks/dbselect/internal/resultfile"
)

const (
	// exportBuffer is how much of an export's file waits in memory for the disk.
	exportBuffer = 256 << 10
	// exportProgress is how often a running export says how far it is.
	exportProgress = 250 * time.Millisecond
)

// ExportQuery runs one statement again, on a console of its own, and writes every row it returns to a file on this
// machine as the rows arrive: the query tab stays free, and the result is never held whole. The file is written
// under another name beside it and renamed once the statement ends well, so an export that fails or is cancelled
// leaves none. It runs past the query timeout, until it ends or CancelQuery stops it.
func (s *Service) ExportQuery(ctx context.Context, req *dbselectv1.ExportQueryRequest, stream dbselectv1connect.DbSelectServiceExportQueryServerStream) error {
	conn, err := openConn(ctx, req.GetConnectionId())
	if err != nil {
		return err
	}
	if req.GetQueryId() == "" {
		return connect.NewError(connect.CodeInvalidArgument, "query_id must name the export, which CancelQuery stops by it")
	}
	exporter, exports := conn.DB.(engine.RowExporter)
	if req.HasRows() && !exports {
		return connect.NewError(connect.CodeInvalidArgument, "rows are of a connection to data files; name a statement in sql")
	}
	buf := bufio.NewWriterSize(io.Discard, exportBuffer)
	parquet := req.GetFormat() == dbselectv1.ExportFormat_EXPORT_FORMAT_PARQUET
	var rows resultWriter
	if !parquet {
		_, dumped := conn.DB.(engine.DumpFile)
		o := resultfile.Options{Format: req.GetFormat(), Engine: engine.RowsEngine(conn.DB), Table: req.GetTable(), QuoteEmpty: req.HasRows(), Page: req.HasRows(), Dumped: dumped}
		if rows, err = resultfile.New(buf, o); err != nil {
			return connect.NewError(connect.CodeInvalidArgument, err.Error())
		}
	}
	path, err := outfile.FullPath(req.GetPath())
	if err != nil {
		return exportFileError(err)
	}
	if err := keepsDataFiles(conn.DB, path); err != nil {
		return err
	}
	file, finish, err := outfile.Create(path, path+".part", req.GetOverwrite())
	if err != nil {
		return exportFileError(err)
	}
	defer func() { _ = finish(false) }()
	var losses func() *dbselectv1.ParquetLosses
	var written func() uint64
	if parquet {
		// It writes to the file itself: a type that gives way has it read the file back.
		w := parquetfile.NewWriter(conn.DB.Info().Engine, file)
		rows, losses, written = w, w.Losses, w.Written
	}
	counted := &countingWriter{w: file}
	buf.Reset(counted)
	run := &exportRun{rows: rows, path: path, send: stream.Send, written: func() uint64 { return counted.n + uint64(buf.Buffered()) }}
	if parquet {
		run.written = written
	}

	start := time.Now()
	if req.HasRows() {
		err = run.page(ctx, exporter, req)
	} else {
		p := engine.ExecParams{QueryID: req.GetQueryId(), SQL: req.GetSql(), MaxRows: math.MaxInt, Single: true, CountAll: true, Commands: true, LargeReads: true}
		p.ConfirmWrites = conn.ConfirmWrites && !req.GetWritesConfirmed()
		p.ConfirmNoWhere = s.asksNoWhere(conn, req.GetWritesConfirmed())
		if err := withParameters(&p, conn.DB, req.GetParameters(), req.GetAsWritten()); err != nil {
			return err
		}
		if req.HasCursor() {
			cursor := int(req.GetCursor())
			p.Cursor = &cursor
		}
		err = run.ended(ctx, engine.Run(ctx, conn.DB, p, run.event))
	}
	if err == nil {
		err = run.wrote(rows.End())
	}
	if err == nil {
		err = run.wrote(buf.Flush())
	}
	if ferr := finish(err == nil); err == nil {
		err = run.wrote(ferr)
	}
	if err != nil {
		return rpcError(conn.DB, err)
	}
	done := dbselectv1.ExportDone_builder{
		Rows:           proto.Uint64(rows.Count()),
		Bytes:          proto.Uint64(run.written()),
		Path:           proto.String(path),
		DurationMillis: proto.Uint64(uint64(time.Since(start).Milliseconds())),
	}.Build()
	if parquet {
		done.SetParquet(losses())
	}
	return stream.Send(dbselectv1.ExportQueryResponse_builder{Done: done}.Build())
}

// keepsDataFiles refuses to write over a file the connection reads.
func keepsDataFiles(db engine.DB, path string) error {
	if d, ok := db.(*across.DB); ok {
		for _, source := range d.Sources() {
			if err := keepsDataFiles(source.DB, path); err != nil {
				return err
			}
		}
		return nil
	}
	var open []*dbselectv1.DataFile
	if d, ok := db.(engine.DataFiles); ok {
		open, _ = d.OpenFiles()
	} else if d, ok := db.(engine.AccessFile); ok {
		open = []*dbselectv1.DataFile{dbselectv1.DataFile_builder{Path: proto.String(d.Info().File)}.Build()}
	} else {
		return nil
	}
	to, err := os.Stat(path)
	if err != nil {
		return nil
	}
	for _, f := range open {
		if from, err := os.Stat(f.GetPath()); err == nil && os.SameFile(from, to) {
			return connect.NewError(connect.CodeInvalidArgument, fmt.Sprintf("%s is open in this connection: choose another file to write", path))
		}
	}
	// A dump may be a folder, each file in it a table's rows.
	if dump, ok := db.(engine.DumpFile); ok {
		folder, err := os.Stat(dump.Dump().GetPath())
		beside, err2 := os.Stat(filepath.Dir(path))
		if err == nil && err2 == nil && folder.IsDir() && os.SameFile(folder, beside) {
			return connect.NewError(connect.CodeInvalidArgument, fmt.Sprintf("%s is a file of the dump open in this connection: choose another file to write", path))
		}
	}
	return nil
}

// exportFileError refuses a file an export cannot be written to.
func exportFileError(err error) *connect.Error {
	switch {
	case errors.Is(err, outfile.ErrExists):
		return connect.NewError(connect.CodeAlreadyExists, err.Error())
	case errors.Is(err, outfile.ErrPath):
		return connect.NewError(connect.CodeInvalidArgument, err.Error())
	}
	return connect.NewError(connect.CodeFailedPrecondition, err.Error())
}

// resultWriter writes one result to a file in one format: its columns once, its rows as they come, and its end.
type resultWriter interface {
	Columns(columns []*dbselectv1.ResultColumn) error
	Rows(rows []*dbselectv1.Row) error
	End() error
	Count() uint64
}

// exportRun is one export as its statement's events arrive: the file's writer, and what the run said of itself.
type exportRun struct {
	rows resultWriter
	path string
	send func(*dbselectv1.ExportQueryResponse) error
	// written is how many bytes the file has so far.
	written func() uint64

	columns bool
	// partial is a result the database or its engine cut short: the file would not hold every row.
	partial   bool
	refused   *dbselectv1.QueryError
	cancelled bool
	sent      time.Time
}

// page writes the rows a data file's grid pages through.
func (e *exportRun) page(ctx context.Context, from engine.RowExporter, req *dbselectv1.ExportQueryRequest) error {
	of := req.GetRows()
	p := engine.RowsParams{Schema: of.GetSchema(), Name: of.GetName(), Sort: of.GetSort(), Filters: of.GetFilters(), Where: of.GetWhere()}
	err := from.ExportRows(ctx, req.GetQueryId(), p, func(columns []*dbselectv1.ResultColumn, rows []*dbselectv1.Row) error {
		if !e.columns {
			e.columns = true
			if err := e.wrote(e.rows.Columns(columns)); err != nil {
				return err
			}
		}
		return e.write(rows)
	})
	if errors.Is(err, context.Canceled) {
		return connect.NewError(connect.CodeCanceled, "the export was cancelled")
	}
	return err
}

// write adds rows to the file, and says how far it is from time to time.
func (e *exportRun) write(rows []*dbselectv1.Row) error {
	if err := e.wrote(e.rows.Rows(rows)); err != nil {
		return err
	}
	if time.Since(e.sent) < exportProgress {
		return nil
	}
	e.sent = time.Now()
	return e.send(dbselectv1.ExportQueryResponse_builder{
		Progress: dbselectv1.ExportProgress_builder{
			Rows:  proto.Uint64(e.rows.Count()),
			Bytes: proto.Uint64(e.written()),
		}.Build(),
	}.Build())
}

// event writes a result's columns and rows to the file as they arrive. What it returns stops the statement.
func (e *exportRun) event(event *dbselectv1.ExecuteQueryResponse) error {
	switch {
	case event.HasColumns():
		if e.columns {
			return connect.NewError(connect.CodeInvalidArgument, "a file holds one result set, and this statement returns several")
		}
		e.columns = true
		return e.wrote(e.rows.Columns(event.GetColumns().GetColumns()))
	case event.HasRows():
		return e.write(event.GetRows().GetRows())
	case event.HasDone():
		e.partial = event.GetDone().GetTruncated() || event.GetDone().GetRowCountCapped()
	case event.HasFailed():
		e.refused = event.GetFailed().GetError()
	case event.HasFinished():
		e.cancelled = event.GetFinished().GetCancelled()
	}
	return nil
}

// ended is why a statement that ran gives no file, nil where it gives one. err is the run's own.
func (e *exportRun) ended(ctx context.Context, err error) error {
	switch {
	case errors.Is(err, engine.ErrManyStatements):
		return connect.NewError(connect.CodeInvalidArgument, "an export writes the rows of one statement, and this SQL holds more")
	case err != nil:
		return err
	case e.cancelled, ctx.Err() != nil:
		return connect.NewError(connect.CodeCanceled, "the export was cancelled")
	case e.refused != nil:
		return refusedError(e.refused)
	case !e.columns:
		return connect.NewError(connect.CodeFailedPrecondition, "the statement returned no result, so there is nothing to write")
	case e.partial:
		return connect.NewError(connect.CodeFailedPrecondition, fmt.Sprintf("the database gave only the first %d rows of this statement's result, so the file would not hold every row", e.rows.Count()))
	}
	return nil
}

// wrote is a failure to write the file as the caller's error.
func (e *exportRun) wrote(err error) error {
	if err == nil {
		return nil
	}
	return connect.NewError(connect.CodeFailedPrecondition, fmt.Sprintf("the file %s was not written: %v", e.path, err))
}

// countingWriter counts the bytes that reached the file.
type countingWriter struct {
	w io.Writer
	n uint64
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += uint64(n)
	return n, err
}
