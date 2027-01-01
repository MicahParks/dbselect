package service

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connectproto"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/gen/dbselect/v1/dbselectv1connect"
	"github.com/MicahParks/dbselect/internal/datacompare"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/outfile"
	"github.com/MicahParks/dbselect/internal/resultfile"
	"github.com/MicahParks/dbselect/internal/session"
)

const (
	// dataProgress is how often a compare or a sync says how far it is.
	dataProgress = 200 * time.Millisecond
	// scriptText is the longest script handed to the SQL editor rather than written to a file.
	scriptText = 1 << 20
	// differencePage and maxDifferencePage are how many differences a page lists where none is asked for, and at most.
	differencePage    = 100
	maxDifferencePage = 500
)

var differenceKinds = [...]dbselectv1.DataDifferenceKind{
	datacompare.Insert: dbselectv1.DataDifferenceKind_DATA_DIFFERENCE_KIND_INSERT,
	datacompare.Update: dbselectv1.DataDifferenceKind_DATA_DIFFERENCE_KIND_UPDATE,
	datacompare.Delete: dbselectv1.DataDifferenceKind_DATA_DIFFERENCE_KIND_DELETE,
}

// planData pairs the tables of two schemas.
func planData(ctx context.Context, source, target *dbselectv1.SchemaRef, specs []*dbselectv1.DataTableSpec, only bool) (*datacompare.Plan, error) {
	var sides [2]datacompare.Side
	for i, ref := range []*dbselectv1.SchemaRef{source, target} {
		conn, err := openConn(ctx, ref.GetConnectionId())
		if err != nil {
			return nil, err
		}
		if ref.GetSchema() == "" {
			return nil, connect.NewError(connect.CodeInvalidArgument, "a compare needs a schema on each side")
		}
		db, err := has[engine.DataSource](conn.DB, "comparing data")
		if err != nil {
			return nil, err
		}
		if s, ok := db.(engine.SchemaSource); ok {
			db = s.InSchema(ref.GetSchema())
		}
		sides[i] = datacompare.Side{DB: db, Schema: ref.GetSchema()}
	}
	asked := make([]datacompare.Spec, len(specs))
	for i, s := range specs {
		asked[i] = datacompare.Spec{
			Source: s.GetSource(), Target: s.GetTarget(), Leave: s.GetLeftOut(), Key: s.GetKey(),
			SourceWhere: s.GetSourceWhere(), TargetWhere: s.GetTargetWhere(), Whole: s.GetWholeRows(),
			Overwrite: s.GetOverwriteChanged(),
		}
		for _, r := range s.GetRules() {
			rule := datacompare.Rule{Target: r.GetTarget(), IgnoreCase: r.GetIgnoreCase(), TrimSpace: r.GetTrimSpace()}
			if r.HasNumbersWithin() {
				rule.Numbers = proto.Float64(r.GetNumbersWithin())
			}
			if r.HasSecondsWithin() {
				rule.Dates = new(time.Duration(r.GetSecondsWithin() * float64(time.Second)))
			}
			asked[i].Rules = append(asked[i].Rules, rule)
		}
		for _, c := range s.GetColumns() {
			asked[i].Columns = append(asked[i].Columns, datacompare.ColumnPair{Source: c.GetSource(), Target: c.GetTarget()})
		}
	}
	plan, err := datacompare.NewPlan(ctx, sides[0], sides[1], asked, only)
	var refused *datacompare.SpecError
	if errors.As(err, &refused) {
		return nil, connect.NewError(connect.CodeInvalidArgument, err.Error())
	}
	if err != nil {
		return nil, sideError(err, sides[0].DB, sides[1].DB)
	}
	return plan, nil
}

// sideError is a failure either side's database may have caused, in the words of the one that knows it.
func sideError(err error, sides ...engine.DataSource) *connect.Error {
	for _, db := range sides {
		if db.Describe(err) != nil {
			return rpcError(db, err)
		}
	}
	return rpcError(sides[0], err)
}

func (s *Service) ListDataTables(ctx context.Context, req *dbselectv1.ListDataTablesRequest) (*dbselectv1.ListDataTablesResponse, error) {
	ctx, cancel := queryContext(ctx, s.store)
	defer cancel()
	plan, err := planData(ctx, req.GetSource(), req.GetTarget(), req.GetSpecs(), req.GetSpecsOnly())
	if err != nil {
		return nil, err
	}
	_, moves := plan.Target.DB.(engine.SequenceMover)
	return dbselectv1.ListDataTablesResponse_builder{Tables: dataTables(plan), MovesSequences: proto.Bool(moves)}.Build(), nil
}

func dataTables(plan *datacompare.Plan) []*dbselectv1.DataTable {
	out := make([]*dbselectv1.DataTable, len(plan.Tables))
	for i, t := range plan.Tables {
		b := dbselectv1.DataTable_builder{
			Key:        t.KeyNames(),
			Reason:     proto.String(t.Why),
			NeedsKey:   proto.Bool(t.NoKey),
			SourceRows: proto.Float64(-1),
			TargetRows: proto.Float64(-1),

			Exported:         dataExport(plan, t),
			UnrecordedReason: proto.String(t.Unrecorded),
			Excel:            proto.Bool(t.Excel()),
		}
		if t.Source != nil {
			b.Source, b.SourceRows = proto.String(t.Source.Name), proto.Float64(t.Source.Rows)
		}
		if t.Target != nil {
			b.Target, b.TargetRows = proto.String(t.Target.Name), proto.Float64(t.Target.Rows)
			b.TargetTriggers = t.Target.Triggers
			b.NoSyncReason, b.NoInsertReason = proto.String(t.Target.NoSync), proto.String(t.Target.NoInsert)
		}
		for _, c := range t.Columns {
			column := dbselectv1.DataColumn_builder{Reason: proto.String(c.Why), LeftOut: proto.Bool(c.Left)}
			if c.Source != nil {
				column.Source, column.SourceType = proto.String(c.Source.Name), proto.String(c.Source.Declared)
			}
			if c.Target != nil {
				column.Target, column.TargetType = proto.String(c.Target.Name), proto.String(c.Target.Declared)
			}
			b.Columns = append(b.Columns, column.Build())
		}
		out[i] = b.Build()
	}
	return out
}

// CompareData runs past the query timeout, until every pair is read or the client closes the stream.
func (s *Service) CompareData(ctx context.Context, req *dbselectv1.CompareDataRequest, stream dbselectv1connect.DbSelectServiceCompareDataServerStream) error {
	sess, ok := session.FromContext(ctx)
	if !ok {
		return errNoConnection()
	}
	if len(req.GetSpecs()) == 0 {
		return connect.NewError(connect.CodeInvalidArgument, "a compare needs a pair of tables")
	}
	planning, cancel := queryContext(ctx, s.store)
	defer cancel()
	plan, err := planData(planning, req.GetSource(), req.GetTarget(), req.GetSpecs(), true)
	if err != nil {
		return err
	}
	id := session.NewID()
	err = stream.Send(dbselectv1.CompareDataResponse_builder{
		Started: dbselectv1.DataCompareStarted_builder{CompareId: proto.String(id), Tables: dataTables(plan)}.Build(),
	}.Build())
	if err != nil {
		return err
	}
	// The compare's own context, which a client that no longer reads ends: progress is sent from inside a read.
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	var sent time.Time
	result, err := plan.Compare(ctx, func(table int, p datacompare.Progress) {
		if time.Since(sent) < dataProgress {
			return
		}
		sent = time.Now()
		if stream.Send(dbselectv1.CompareDataResponse_builder{
			Progress: dbselectv1.DataCompareProgress_builder{
				Table: proto.Uint32(uint32(table)), SourceRows: proto.Uint64(p.Source), TargetRows: proto.Uint64(p.Target), Done: proto.Float64(p.Done),
			}.Build(),
		}.Build()) != nil {
			stop()
		}
	}, func(table int, r *datacompare.TableResult) error {
		return stream.Send(dbselectv1.CompareDataResponse_builder{Result: dataResult(plan, table, r)}.Build())
	})
	if err != nil {
		return sideError(err, plan.Source.DB, plan.Target.DB)
	}
	sess.HoldCompare(&session.DataCompare{ID: id, Source: req.GetSource().GetConnectionId(), Target: req.GetTarget().GetConnectionId(), Result: result})
	return stream.Send(dbselectv1.CompareDataResponse_builder{
		Done: dbselectv1.DataCompareDone_builder{ReadTime: timestamppb.New(result.ReadAt), Notes: result.Moves}.Build(),
	}.Build())
}

func dataResult(plan *datacompare.Plan, table int, r *datacompare.TableResult) *dbselectv1.DataTableResult {
	b := dbselectv1.DataTableResult_builder{
		Table:   proto.Uint32(uint32(table)),
		Same:    proto.Uint64(r.Same),
		Inserts: proto.Uint64(r.Count(datacompare.Insert)),
		Updates: proto.Uint64(r.Count(datacompare.Update)),
		Deletes: proto.Uint64(r.Count(datacompare.Delete)),

		RepeatedKeys: proto.Uint64(r.Repeated),
		NotCompared:  proto.Uint64(r.Skipped),
		NoSyncReason: proto.String(r.NoSync()),
		Edits:        dataEdits(r),
		Unproven:     proto.Bool(r.Unproven()),
	}
	if r.Err != nil {
		var key *datacompare.KeyError
		b.Error, b.KeyError = proto.String(r.Err.Error()), proto.Bool(errors.As(r.Err, &key))
		for _, db := range []engine.DataSource{plan.Source.DB, plan.Target.DB} {
			if b.Refusal = db.Describe(r.Err); b.Refusal != nil {
				break
			}
		}
	}
	for i, n := range r.Rounded {
		if n > 0 {
			b.Rounded = append(b.Rounded, dbselectv1.RoundedColumn_builder{Column: proto.String(r.Table.Compared()[i].Target.Name), Values: proto.Uint64(n)}.Build())
		}
	}
	return b.Build()
}

// heldCompare finds a compare whose two connections are still open: closing one lets go of it.
func heldCompare(ctx context.Context, id string) (*datacompare.Result, error) {
	sess, ok := session.FromContext(ctx)
	if !ok {
		return nil, errNoConnection()
	}
	c, ok := sess.Compare(id)
	if !ok {
		return nil, connect.NewError(connect.CodeNotFound, "this compare is no longer held: compare the tables again")
	}
	return c.Result, nil
}

func (s *Service) ListDataDifferences(ctx context.Context, req *dbselectv1.ListDataDifferencesRequest) (*dbselectv1.ListDataDifferencesResponse, error) {
	r, err := heldCompare(ctx, req.GetCompareId())
	if err != nil {
		return nil, err
	}
	var listed []*dbselectv1.DataDifference
	kind := slices.Index(differenceKinds[:], req.GetKind())
	switch {
	case int(req.GetTable()) >= len(r.Tables):
		kind = -1
	case req.GetKind() == dbselectv1.DataDifferenceKind_DATA_DIFFERENCE_KIND_REPEATED:
		listed = dataRepeats(r.Tables[req.GetTable()].Repeats)
	case req.GetKind() == dbselectv1.DataDifferenceKind_DATA_DIFFERENCE_KIND_NOT_COMPARED:
		listed = dataSkips(r.Tables[req.GetTable()].Skips)
	case kind >= 0:
		listed = dataDifferences(r.Tables[req.GetTable()].Shown(datacompare.Kind(kind)), req.GetKind())
	}
	if kind < 0 && listed == nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, "the compare has no such table or kind")
	}
	size := int(req.GetPageSize())
	if size <= 0 {
		size = differencePage
	}
	size = min(size, maxDifferencePage)
	from := 0
	if token := req.GetPageToken(); token != "" {
		if from, err = strconv.Atoi(token); err != nil || from < 0 {
			return nil, connect.NewError(connect.CodeInvalidArgument, "the page token is not one of this list's")
		}
	}
	from = min(from, len(listed))
	to := min(from+size, len(listed))
	resp := dbselectv1.ListDataDifferencesResponse_builder{Listed: proto.Uint32(uint32(len(listed))), Differences: listed[from:to]}.Build()
	if to < len(listed) {
		resp.SetNextPageToken(strconv.Itoa(to))
	}
	return resp, nil
}

func dataDifferences(rows []datacompare.Row, kind dbselectv1.DataDifferenceKind) []*dbselectv1.DataDifference {
	out := make([]*dbselectv1.DataDifference, 0, len(rows))
	for _, row := range rows {
		places := func(of []int) []uint32 {
			out := make([]uint32, len(of))
			for i, c := range of {
				out[i] = uint32(c)
			}
			return out
		}
		out = append(out, dbselectv1.DataDifference_builder{
			Id: proto.String(hex.EncodeToString(row.ID[:])), Kind: kind.Enum(),
			Source: dataValues(row.Source), Target: dataValues(row.Target), Changed: places(row.Changed), Formulas: places(row.Formulas),
			SourceNumber: proto.Uint64(row.Number), TargetNumber: proto.Uint64(row.TargetNumber), Times: proto.Uint64(row.Times),
		}.Build())
	}
	return out
}

func dataRepeats(repeats []datacompare.Repeat) []*dbselectv1.DataDifference {
	rows := func(from []datacompare.RepeatedRow) []*dbselectv1.DataRepeatedRow {
		out := make([]*dbselectv1.DataRepeatedRow, len(from))
		for i, r := range from {
			out[i] = dbselectv1.DataRepeatedRow_builder{Number: proto.Uint64(r.Number), Values: dataValues(r.Values)}.Build()
		}
		return out
	}
	out := make([]*dbselectv1.DataDifference, len(repeats))
	for i, r := range repeats {
		out[i] = dbselectv1.DataDifference_builder{
			Id: proto.String("repeat-" + strconv.Itoa(i)), Kind: dbselectv1.DataDifferenceKind_DATA_DIFFERENCE_KIND_REPEATED.Enum(),
			Repeat: dbselectv1.DataRepeat_builder{Source: rows(r.Source), Target: rows(r.Target), SourceRows: proto.Uint64(r.SourceRows), TargetRows: proto.Uint64(r.TargetRows)}.Build(),
		}.Build()
	}
	return out
}

func dataSkips(skips []datacompare.Skip) []*dbselectv1.DataDifference {
	out := make([]*dbselectv1.DataDifference, len(skips))
	for i, s := range skips {
		b := dbselectv1.DataNotCompared_builder{Number: proto.Uint64(s.Number), Reason: proto.String(s.Reason)}
		if s.Column != "" {
			b.Column, b.Value = proto.String(s.Column), dataValue(s.Value)
		}
		out[i] = dbselectv1.DataDifference_builder{
			Id: proto.String("row-" + strconv.Itoa(i)), Kind: dbselectv1.DataDifferenceKind_DATA_DIFFERENCE_KIND_NOT_COMPARED.Enum(), NotCompared: b.Build(),
		}.Build()
	}
	return out
}

func dataValues(values []datacompare.Value) []*dbselectv1.DataValue {
	out := make([]*dbselectv1.DataValue, len(values))
	for i, v := range values {
		out[i] = dataValue(v)
	}
	return out
}

func dataValue(v datacompare.Value) *dbselectv1.DataValue {
	return dbselectv1.DataValue_builder{Null: proto.Bool(v.Null), Text: proto.String(v.Text), Truncated: proto.Bool(v.Cut), Absent: proto.Bool(v.Absent), Defaulted: proto.Bool(v.Default)}.Build()
}

func dataSelection(tables []*dbselectv1.DataTableSelection) (datacompare.Selection, error) {
	var sel datacompare.Selection
	for _, t := range tables {
		out := datacompare.TableSelection{Table: int(t.GetTable())}
		for _, k := range t.GetKinds() {
			kind := slices.Index(differenceKinds[:], k.GetKind())
			if kind < 0 {
				return sel, connect.NewError(connect.CodeInvalidArgument, "a selection names no such kind")
			}
			pick := datacompare.Pick{All: k.GetAll(), Rows: k.GetRows()}
			for _, text := range k.GetIds() {
				var id datacompare.ID
				raw, err := hex.DecodeString(text)
				if err != nil || len(raw) != len(id) {
					return sel, connect.NewError(connect.CodeInvalidArgument, fmt.Sprintf("%q is not a difference's id", text))
				}
				copy(id[:], raw)
				pick.IDs = append(pick.IDs, id)
			}
			out.Picks[kind] = pick
		}
		sel.Tables = append(sel.Tables, out)
	}
	return sel, nil
}

// SyncData runs past the query timeout, until it commits or the client closes the stream, which keeps nothing.
func (s *Service) SyncData(ctx context.Context, req *dbselectv1.SyncDataRequest, stream dbselectv1connect.DbSelectServiceSyncDataServerStream) error {
	r, err := heldCompare(ctx, req.GetCompareId())
	if err != nil {
		return err
	}
	sel, err := dataSelection(req.GetTables())
	if err != nil {
		return err
	}
	sel.Sequences = req.GetMoveSequences()
	for _, c := range req.GetAgreedCascades() {
		sel.Cascades = append(sel.Cascades, datacompare.Cascade{
			Schema: c.GetSchema(), Table: c.GetTable(), Constraint: c.GetConstraint(), Action: c.GetOnDelete(), Rows: c.GetRows(), More: c.GetMore(),
		})
	}
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	synced, err := r.Sync(ctx, sel, syncProgress(stop, func(p *dbselectv1.DataSyncProgress) error {
		return stream.Send(dbselectv1.SyncDataResponse_builder{Progress: p}.Build())
	}))
	if err != nil {
		return syncError(r.Plan, err)
	}
	done := dbselectv1.DataSyncDone_builder{}
	for _, t := range synced.Tables {
		done.Tables = append(done.Tables, dbselectv1.SyncedDataTable_builder{
			Table:          proto.Uint32(uint32(t.Table)),
			Inserts:        proto.Uint64(t.Written[datacompare.Insert]),
			Updates:        proto.Uint64(t.Written[datacompare.Update]),
			Deletes:        proto.Uint64(t.Written[datacompare.Delete]),
			NewDifferences: proto.Uint64(t.New),
			Altered:        proto.Uint64(t.Altered),
		}.Build())
	}
	for _, m := range synced.Moved {
		done.MovedSequences = append(done.MovedSequences, dbselectv1.MovedSequence_builder{Table: proto.String(m.Table), Column: proto.String(m.Column), Next: proto.String(m.Next)}.Build())
	}
	if synced.MoveErr != nil {
		done.SequenceError = proto.String(synced.MoveErr.Error())
	}
	return stream.Send(dbselectv1.SyncDataResponse_builder{Done: done.Build()}.Build())
}

func syncProgress(stop func(), send func(*dbselectv1.DataSyncProgress) error) func(table int, rows uint64) {
	var sent time.Time
	return func(table int, rows uint64) {
		if time.Since(sent) < dataProgress {
			return
		}
		sent = time.Now()
		if send(dbselectv1.DataSyncProgress_builder{Table: proto.Uint32(uint32(table)), Rows: proto.Uint64(rows)}.Build()) != nil {
			stop()
		}
	}
}

// syncError says why a sync kept nothing, with what the client needs to say it by the row.
func syncError(plan *datacompare.Plan, err error) *connect.Error {
	detailed := func(cerr *connect.Error, detail proto.Message) *connect.Error {
		if d, derr := connectproto.NewErrorDetail(detail); derr == nil {
			cerr = cerr.WithDetail(d)
		}
		return cerr
	}
	var cascades *datacompare.CascadeError
	var changed *datacompare.ChangedError
	var refused *datacompare.RefusedError
	var selected *datacompare.SelectionError
	switch {
	case errors.Is(err, datacompare.ErrReadOnly), errors.Is(err, datacompare.ErrReopened):
		return connect.NewError(connect.CodeFailedPrecondition, err.Error())
	case errors.As(err, &selected):
		return connect.NewError(connect.CodeInvalidArgument, err.Error())
	case errors.As(err, &cascades):
		b := dbselectv1.DataCascades_builder{}
		for _, c := range cascades.Cascades {
			b.Cascades = append(b.Cascades, dbselectv1.DataCascade_builder{
				Schema: proto.String(c.Schema), Table: proto.String(c.Table), Constraint: proto.String(c.Constraint),
				OnDelete: proto.String(c.Action), Rows: proto.Uint64(c.Rows), More: proto.Bool(c.More),
			}.Build())
		}
		return detailed(connect.NewError(connect.CodeFailedPrecondition, err.Error()), b.Build())
	case errors.As(err, &changed):
		return detailed(connect.NewError(connect.CodeFailedPrecondition, err.Error()), dbselectv1.DataSyncRefusal_builder{
			Table: proto.String(changed.Table), Kind: differenceKinds[changed.Kind].Enum(), Changed: proto.Bool(true), ChangedRows: proto.Uint64(changed.Rows),
		}.Build())
	case errors.As(err, &refused):
		cerr := detailed(connect.NewError(connect.CodeInvalidArgument, err.Error()), dbselectv1.DataSyncRefusal_builder{
			Table: proto.String(refused.Table), Kind: differenceKinds[refused.Kind].Enum(), Key: refused.Key,
		}.Build())
		if qe := plan.Target.DB.Describe(refused.Err); qe != nil {
			cerr = withQueryError(cerr, qe)
		}
		return cerr
	}
	return sideError(err, plan.Target.DB, plan.Source.DB)
}

// errLongScript is a script the SQL editor is not handed.
var errLongScript = connect.NewError(connect.CodeFailedPrecondition, "the script is too long for the SQL editor: save it as a file")

// shortText holds a script until it is too long for the editor.
type shortText struct{ bytes.Buffer }

func (t *shortText) Write(p []byte) (int, error) {
	if t.Len()+len(p) > scriptText {
		return 0, errLongScript
	}
	return t.Buffer.Write(p)
}

func (s *Service) WriteDataSync(ctx context.Context, req *dbselectv1.WriteDataSyncRequest, stream dbselectv1connect.DbSelectServiceWriteDataSyncServerStream) error {
	r, err := heldCompare(ctx, req.GetCompareId())
	if err != nil {
		return err
	}
	sel, err := dataSelection(req.GetTables())
	if err != nil {
		return err
	}
	sel.Sequences = req.GetMoveSequences()
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	source, target := r.Plan.Source, r.Plan.Target
	header := []string{
		fmt.Sprintf("Makes the rows of %s (%s) match those of %s (%s), as dbSelect compared them at %s.",
			target.Schema, s.engineName(target.DB.Info().Engine), source.Schema, s.engineName(source.DB.Info().Engine), r.ReadAt.UTC().Format("2006-01-02 15:04 UTC")),
		"It checks no row before it writes it: run it on the database as it was compared.",
	}
	text := &shortText{}
	var to io.Writer = text
	path := ""
	finish := func(bool) error { return nil }
	if req.GetPath() != "" {
		if path, err = outfile.FullPath(req.GetPath()); err != nil {
			return exportFileError(err)
		}
		if err := keepsCompared(r, path); err != nil {
			return err
		}
		if to, finish, err = createFile(path, req.GetOverwrite()); err != nil {
			return exportFileError(err)
		}
	}
	buf := bufio.NewWriterSize(to, exportBuffer)
	written, err := r.Script(ctx, sel, header, buf, syncProgress(stop, func(p *dbselectv1.DataSyncProgress) error {
		return stream.Send(dbselectv1.WriteDataSyncResponse_builder{Progress: p}.Build())
	}))
	if err == nil {
		err = buf.Flush()
	}
	if ferr := finish(err == nil); err == nil {
		err = ferr
	}
	if err != nil {
		return syncError(r.Plan, err)
	}
	var rows uint64
	for _, t := range written.Tables {
		for _, n := range t.Written {
			rows += n
		}
	}
	return stream.Send(dbselectv1.WriteDataSyncResponse_builder{
		Done: dbselectv1.DataScript_builder{Path: proto.String(path), Text: proto.String(text.String()), Rows: proto.Uint64(rows)}.Build(),
	}.Build())
}

func (s *Service) WriteDataReport(ctx context.Context, req *dbselectv1.WriteDataReportRequest, stream dbselectv1connect.DbSelectServiceWriteDataReportServerStream) error {
	r, err := heldCompare(ctx, req.GetCompareId())
	if err != nil {
		return err
	}
	path, err := outfile.FullPath(req.GetPath())
	if err != nil {
		return exportFileError(err)
	}
	if err := keepsCompared(r, path); err != nil {
		return err
	}
	file, finish, err := createFile(path, req.GetOverwrite())
	if err != nil {
		return exportFileError(err)
	}
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	buf := bufio.NewWriterSize(file, exportBuffer)
	found, err := writeReport(ctx, r, int(req.GetTable()), buf, syncProgress(stop, func(p *dbselectv1.DataSyncProgress) error {
		return stream.Send(dbselectv1.WriteDataReportResponse_builder{Progress: p}.Build())
	}))
	if err == nil {
		err = buf.Flush()
	}
	if ferr := finish(err == nil); err == nil {
		err = ferr
	}
	if err != nil {
		return syncError(r.Plan, err)
	}
	return stream.Send(dbselectv1.WriteDataReportResponse_builder{
		Done: dbselectv1.DataReport_builder{Path: proto.String(path), Rows: proto.Uint64(found)}.Build(),
	}.Build())
}

func writeReport(ctx context.Context, r *datacompare.Result, table int, to *bufio.Writer, progress func(table int, lines uint64)) (uint64, error) {
	csv, err := resultfile.New(to, resultfile.Options{Format: dbselectv1.ExportFormat_EXPORT_FORMAT_CSV, QuoteEmpty: true})
	if err != nil {
		return 0, err
	}
	found, err := r.Report(ctx, table, func(names []string) error {
		columns := make([]*dbselectv1.ResultColumn, len(names))
		for i, name := range names {
			columns[i] = dbselectv1.ResultColumn_builder{Name: proto.String(name)}.Build()
		}
		return csv.Columns(columns)
	}, func(values []datacompare.Value) error {
		cells := make([]*dbselectv1.Cell, len(values))
		for i, v := range values {
			cells[i] = dbselectv1.Cell_builder{Text: proto.String(v.Text), IsNull: proto.Bool(v.Null)}.Build()
		}
		progress(table, csv.Count()+1)
		return csv.Rows([]*dbselectv1.Row{dbselectv1.Row_builder{Cells: cells}.Build()})
	})
	if err != nil {
		return 0, err
	}
	return found, csv.End()
}

// keepsCompared refuses to write over a data file either side reads.
func keepsCompared(r *datacompare.Result, path string) error {
	if err := keepsDataFiles(r.Plan.Source.DB, path); err != nil {
		return err
	}
	return keepsDataFiles(r.Plan.Target.DB, path)
}

func createFile(path string, overwrite bool) (io.Writer, func(ok bool) error, error) {
	file, finish, err := outfile.Create(path, path+".part", overwrite)
	return file, finish, err
}

func (s *Service) DeleteDataCompare(ctx context.Context, req *dbselectv1.DeleteDataCompareRequest) (*dbselectv1.DeleteDataCompareResponse, error) {
	if sess, ok := session.FromContext(ctx); ok {
		sess.DropCompare(req.GetCompareId())
	}
	return &dbselectv1.DeleteDataCompareResponse{}, nil
}
