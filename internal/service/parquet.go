package service

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connectproto"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/gen/dbselect/v1/dbselectv1connect"
	"github.com/MicahParks/dbselect/internal/outfile"
	"github.com/MicahParks/dbselect/internal/parquetfile"
)

const (
	// previewRows bounds the rows a request may ask of a Parquet file.
	previewRows = 1000
	// parquetProgress is how often a file being read, or imported, says how far it is.
	parquetProgress = 250 * time.Millisecond
)

// errEnough ends a read of a Parquet file that has given what it was asked for.
var errEnough = errors.New("enough rows are read")

// ReadParquetFile reads a Parquet file for an import: its columns, some rows, and with measure what every row holds.
func (s *Service) ReadParquetFile(ctx context.Context, req *dbselectv1.ReadParquetFileRequest, stream dbselectv1connect.DbSelectServiceReadParquetFileServerStream) error {
	file, err := openParquet(req.GetPath())
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	columns := make([]int, len(file.Columns))
	measures := make([]*parquetfile.Measures, len(file.Columns))
	for i, c := range file.Columns {
		columns[i], measures[i] = i, parquetfile.NewMeasures(c)
	}
	most := int(min(req.GetMaxRows(), previewRows))
	var rows []*dbselectv1.Row
	var read uint64
	sent := time.Now()
	err = file.Read(ctx, columns, req.GetSkipRows(), nil, func(batch []*dbselectv1.Row) error {
		rows = append(rows, batch[:min(len(batch), most-len(rows))]...)
		if !req.GetMeasure() {
			if len(rows) >= most {
				return errEnough
			}
			return nil
		}
		for _, row := range batch {
			for i, c := range row.GetCells() {
				if !c.GetIsNull() {
					measures[i].Add(c.GetText())
				}
			}
		}
		read += uint64(len(batch))
		if time.Since(sent) < parquetProgress {
			return nil
		}
		sent = time.Now()
		return stream.Send(dbselectv1.ReadParquetFileResponse_builder{
			Progress: dbselectv1.ParquetProgress_builder{Rows: &read, TotalRows: &file.Rows}.Build(),
		}.Build())
	})
	if err != nil && !errors.Is(err, errEnough) {
		return parquetError(err, file)
	}
	out := dbselectv1.ParquetFile_builder{
		Rows:      parquetfile.Shown(file.Columns, rows),
		TotalRows: &file.Rows,
		SizeBytes: proto.Uint64(uint64(file.Size)),
		Version:   &file.Version,
	}.Build()
	for i, c := range file.Columns {
		column := c.Proto()
		if req.GetMeasure() {
			column.SetMeasures(measures[i].Proto())
		}
		out.SetColumns(append(out.GetColumns(), column))
	}
	return stream.Send(dbselectv1.ReadParquetFileResponse_builder{File: out}.Build())
}

// ImportParquetFile inserts a Parquet file's rows into an import that BeginImport opened. The import stays open: its
// caller commits it, or cancels it where this fails.
func (s *Service) ImportParquetFile(ctx context.Context, req *dbselectv1.ImportParquetFileRequest, stream dbselectv1connect.DbSelectServiceImportParquetFileServerStream) error {
	conn, err := openConn(ctx, req.GetConnectionId())
	if err != nil {
		return err
	}
	file, err := openParquet(req.GetPath())
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	if file.Version != req.GetVersion() {
		return parquetError(parquetfile.ErrChanged, file)
	}
	relation, err := conn.ImportTable(req.GetImportId())
	if err != nil {
		return importError(conn.DB, err)
	}
	if relation == nil {
		return connect.NewError(connect.CodeInvalidArgument, "the import was not begun for a Parquet file")
	}
	table := map[string]*dbselectv1.ColumnDetails{}
	for _, c := range relation.GetColumns() {
		table[c.GetName()] = c
	}
	var columns []int
	var fit []func(string) string
	for _, m := range req.GetColumns() {
		if uint64(m.GetSource()) >= uint64(len(file.Columns)) {
			return connect.NewError(connect.CodeInvalidArgument, "the file has no such column")
		}
		columns = append(columns, int(m.GetSource()))
		fit = append(fit, parquetfile.Fit(file.Columns[m.GetSource()], table[m.GetColumn()], conn.DB.Info().Engine))
	}
	if len(columns) == 0 {
		return connect.NewError(connect.CodeInvalidArgument, "columns must name at least one of the file's")
	}
	var sent time.Time
	err = file.Read(ctx, columns, 0, fit, func(rows []*dbselectv1.Row) error {
		qctx, cancel := queryContext(ctx, s.store)
		defer cancel()
		inserted, err := conn.ImportRows(qctx, req.GetImportId(), rows)
		if err != nil {
			return importError(conn.DB, err)
		}
		if time.Since(sent) < parquetProgress && inserted < file.Rows {
			return nil
		}
		sent = time.Now()
		return stream.Send(dbselectv1.ImportParquetFileResponse_builder{RowsInserted: &inserted}.Build())
	})
	if err != nil {
		return parquetError(err, file)
	}
	return nil
}

// EncodeParquet writes a grid's rows as a Parquet file.
func (s *Service) EncodeParquet(_ context.Context, req *dbselectv1.EncodeParquetRequest) (*dbselectv1.EncodeParquetResponse, error) {
	file, losses, err := parquetfile.Encode(req.GetEngine(), req.GetColumns(), req.GetRows())
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err.Error())
	}
	return dbselectv1.EncodeParquetResponse_builder{File: file, Losses: losses}.Build(), nil
}

func openParquet(path string) (*parquetfile.File, error) {
	path, err := outfile.FullPath(path)
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err.Error())
	}
	file, err := parquetfile.Open(path)
	if err != nil {
		return nil, parquetError(err, &parquetfile.File{Size: sizeOf(path)})
	}
	return file, nil
}

func sizeOf(path string) int64 {
	info, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return info.Size()
}

// parquetError is a file's fault as the page renders it, or the error of whatever else ended its read.
func parquetError(err error, file *parquetfile.File) *connect.Error {
	var cerr *connect.Error
	var broken *parquetfile.DamagedError
	var large *parquetfile.TooLargeError
	var onDisk *os.PathError
	out := dbselectv1.ParquetRefusal_builder{Detail: proto.String(err.Error()), SizeBytes: proto.Uint64(uint64(file.Size))}.Build()
	reason := func(r dbselectv1.ParquetRefusalReason, rows uint64) {
		out.SetReason(r)
		out.SetRows(rows)
	}
	switch {
	case errors.As(err, &cerr):
		return cerr
	case errors.As(err, &broken):
		reason(dbselectv1.ParquetRefusalReason_PARQUET_REFUSAL_REASON_DAMAGED, broken.Rows)
		out.SetDetail(broken.Why)
	case errors.As(err, &large):
		reason(dbselectv1.ParquetRefusalReason_PARQUET_REFUSAL_REASON_TOO_LARGE, large.Rows)
		out.SetLimitBytes(uint64(large.Limit))
	case errors.Is(err, parquetfile.ErrNotParquet):
		reason(dbselectv1.ParquetRefusalReason_PARQUET_REFUSAL_REASON_NOT_PARQUET, 0)
	case errors.Is(err, parquetfile.ErrEncrypted):
		reason(dbselectv1.ParquetRefusalReason_PARQUET_REFUSAL_REASON_ENCRYPTED, 0)
	case errors.Is(err, parquetfile.ErrChanged):
		reason(dbselectv1.ParquetRefusalReason_PARQUET_REFUSAL_REASON_CHANGED, 0)
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return connect.NewError(connect.CodeCanceled, "the file was not read to its end")
	case errors.Is(err, os.ErrNotExist):
		return connect.NewError(connect.CodeNotFound, "the file is no longer there")
	case errors.As(err, &onDisk):
		return connect.NewError(connect.CodeFailedPrecondition, filepath.Base(onDisk.Path)+" cannot be read: "+onDisk.Err.Error())
	default:
		return connect.NewError(connect.CodeUnavailable, err.Error())
	}
	refusal := connect.NewError(connect.CodeInvalidArgument, err.Error())
	if detail, derr := connectproto.NewErrorDetail(out); derr == nil {
		refusal = refusal.WithDetail(detail)
	}
	return refusal
}
