package service

import (
	"bufio"
	"context"
	"errors"
	"slices"
	"time"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/gen/dbselect/v1/dbselectv1connect"
	"github.com/MicahParks/dbselect/internal/datacompare"
	"github.com/MicahParks/dbselect/internal/editbook"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/outfile"
)

// ExportForEditing runs past the query timeout, until every row is written or the client closes the stream. As
// ExportQuery's, its file has its name once it is whole.
func (s *Service) ExportForEditing(ctx context.Context, req *dbselectv1.ExportForEditingRequest, stream dbselectv1connect.DbSelectServiceExportForEditingServerStream) error {
	conn, err := openConn(ctx, req.GetConnectionId())
	if err != nil {
		return err
	}
	db, err := has[engine.DataComparer](conn.DB, "an export to edit")
	if err != nil {
		return err
	}
	path, err := outfile.FullPath(req.GetPath())
	if err != nil {
		return exportFileError(err)
	}
	file, finish, err := createFile(path, req.GetOverwrite())
	if err != nil {
		return exportFileError(err)
	}
	defer func() { _ = finish(false) }()
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	counted := &countingWriter{w: file}
	buf := bufio.NewWriterSize(counted, exportBuffer)
	sent := time.Now()
	what := datacompare.EditExport{Table: req.GetTable(), Filters: req.GetFilters(), Where: req.GetWhere()}
	rows, left, hidden, err := datacompare.Export(ctx, datacompare.Side{DB: db, Schema: req.GetSchema()}, what, buf, func(rows int) {
		if time.Since(sent) < exportProgress {
			return
		}
		sent = time.Now()
		if stream.Send(dbselectv1.ExportForEditingResponse_builder{
			Progress: dbselectv1.ExportProgress_builder{Rows: proto.Uint64(uint64(rows)), Bytes: proto.Uint64(counted.n)}.Build(),
		}.Build()) != nil {
			stop()
		}
	})
	if err == nil {
		err = buf.Flush()
	}
	if ferr := finish(err == nil); err == nil {
		err = ferr
	}
	switch {
	case slices.ContainsFunc([]error{datacompare.ErrNoKey, editbook.ErrRows, editbook.ErrBytes, editbook.ErrCells}, func(refused error) bool { return errors.Is(err, refused) }):
		return connect.NewError(connect.CodeFailedPrecondition, err.Error())
	case err != nil:
		return rpcError(db, err)
	}
	done := dbselectv1.EditableExport_builder{Path: proto.String(path), Rows: proto.Uint64(uint64(rows)), Bytes: proto.Uint64(counted.n), Hidden: proto.String(hidden)}
	for _, c := range left {
		done.LeftOut = append(done.LeftOut, dbselectv1.LeftOutColumn_builder{Column: proto.String(c.Column), Reason: proto.String(c.Why)}.Build())
	}
	return stream.Send(dbselectv1.ExportForEditingResponse_builder{Done: done.Build()}.Build())
}

// dataExport is what a pair's file says of its export, nil where it says nothing.
func dataExport(plan *datacompare.Plan, t *datacompare.Table) *dbselectv1.DataExport {
	of := t.Exported
	if of == nil {
		return nil
	}
	out := dbselectv1.DataExport_builder{
		Schema: proto.String(of.Schema), Table: proto.String(of.Table), ExportTime: timestamppb.New(of.At),
		Partial: proto.Bool(of.Part), Elsewhere: proto.Bool(!plan.Here(t)),
		Unnumbered: proto.Bool(!of.Marked), OtherSheets: of.Others, UnseenColumns: t.Unseen,
	}
	for _, name := range of.Columns {
		if !slices.ContainsFunc(t.Columns, func(c datacompare.Column) bool { return c.Target != nil && c.Target.Name == name && c.Source != nil }) {
			out.MissingColumns = append(out.MissingColumns, name)
		}
	}
	return out.Build()
}

func byColumn(t *datacompare.Table, values []uint64) (out []*dbselectv1.RoundedColumn) {
	for i, n := range values {
		if n > 0 {
			out = append(out, dbselectv1.RoundedColumn_builder{Column: proto.String(t.Compared()[i].Target.Name), Values: proto.Uint64(n)}.Build())
		}
	}
	return out
}

func dataEdits(r *datacompare.TableResult) *dbselectv1.DataEdits {
	if r.Err != nil || !r.Table.Excel() {
		return nil
	}
	e := r.Edits
	out := dbselectv1.DataEdits_builder{
		Conflicts: proto.Uint64(e.Conflicts), ChangedElsewhere: proto.Uint64(e.Elsewhere), NotExported: proto.Uint64(e.Beyond),
		Hidden: proto.Uint64(e.Hidden), Formulas: proto.Uint64(e.Formulas), Numbered: proto.Uint64(e.Numbered), FirstNumber: proto.String(e.From),
		Unproven: proto.Uint64(e.Unproven), Withheld: proto.Uint64(e.Withheld),
		Covered: proto.Uint64(e.Covered), ChangedByExcel: byColumn(r.Table, e.ByExcel), Moved: byColumn(r.Table, e.Moved),
	}
	return out.Build()
}
