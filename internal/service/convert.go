package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/gen/dbselect/v1/dbselectv1connect"
	"github.com/MicahParks/dbselect/internal/convert"
	"github.com/MicahParks/dbselect/internal/datacompare"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
	"github.com/MicahParks/dbselect/internal/outfile"
	"github.com/MicahParks/dbselect/internal/session"
)

var conversionIssues = [...]dbselectv1.ConversionIssue{
	convert.IssueNone:       dbselectv1.ConversionIssue_CONVERSION_ISSUE_UNSPECIFIED,
	convert.IssueLong:       dbselectv1.ConversionIssue_CONVERSION_ISSUE_TOO_LONG,
	convert.IssueRange:      dbselectv1.ConversionIssue_CONVERSION_ISSUE_OUT_OF_RANGE,
	convert.IssueRound:      dbselectv1.ConversionIssue_CONVERSION_ISSUE_ROUNDED,
	convert.IssueUnreadable: dbselectv1.ConversionIssue_CONVERSION_ISSUE_UNREADABLE,
	convert.IssueCharacter:  dbselectv1.ConversionIssue_CONVERSION_ISSUE_CHARACTER,
	convert.IssueNull:       dbselectv1.ConversionIssue_CONVERSION_ISSUE_NULL,
	convert.IssueEmpty:      dbselectv1.ConversionIssue_CONVERSION_ISSUE_EMPTY,
	convert.IssueTwice:      dbselectv1.ConversionIssue_CONVERSION_ISSUE_DUPLICATE,
	convert.IssueOrphan:     dbselectv1.ConversionIssue_CONVERSION_ISSUE_ORPHAN,
	convert.IssueNames:      dbselectv1.ConversionIssue_CONVERSION_ISSUE_REPEATED_NAME,
}

var conversionChoices = [...]dbselectv1.ConversionChoice{
	convert.ChoiceNone: dbselectv1.ConversionChoice_CONVERSION_CHOICE_UNSPECIFIED,
	convert.ChoiceNull: dbselectv1.ConversionChoice_CONVERSION_CHOICE_NULL,
	convert.ChoiceFit:  dbselectv1.ConversionChoice_CONVERSION_CHOICE_FIT,
	convert.ChoiceSkip: dbselectv1.ConversionChoice_CONVERSION_CHOICE_SKIP,
}

var conversionStages = [...]dbselectv1.ConversionStage{
	convert.StageCreate:     dbselectv1.ConversionStage_CONVERSION_STAGE_CREATE,
	convert.StageRows:       dbselectv1.ConversionStage_CONVERSION_STAGE_ROWS,
	convert.StageKeys:       dbselectv1.ConversionStage_CONVERSION_STAGE_KEYS,
	convert.StageReferences: dbselectv1.ConversionStage_CONVERSION_STAGE_FOREIGN_KEYS,
}

// conversion is what every request to plan, check, or run one names.
type conversion interface {
	GetSource() *dbselectv1.SchemaRef
	GetTarget() *dbselectv1.SchemaRef
	GetTables() []*dbselectv1.ConversionTableSpec
	GetExactNames() bool
}

func planConversion(ctx context.Context, req conversion) (*convert.Plan, error) {
	source, err := conversionSource(ctx, req.GetSource())
	if err != nil {
		return nil, err
	}
	conn, err := openConn(ctx, req.GetTarget().GetConnectionId())
	if err != nil {
		return nil, err
	}
	db, err := has[engine.Converter](conn.DB, "converting a database")
	if err != nil {
		return nil, err
	}
	target := convert.Side{DB: db, Schema: req.GetTarget().GetSchema()}
	if req.GetSource().GetConnectionId() == req.GetTarget().GetConnectionId() && source.Schema == target.Schema {
		return nil, connect.NewError(connect.CodeInvalidArgument, "the source and the target are one schema")
	}
	spec := convert.Spec{Exact: req.GetExactNames()}
	for _, t := range req.GetTables() {
		out := convert.TableSpec{Source: t.GetSource(), Target: t.GetTarget(), Where: t.GetWhere()}
		for _, c := range t.GetColumns() {
			column := convert.ColumnSpec{Source: c.GetSource(), Target: c.GetTarget(), Type: c.GetType(), Leave: c.GetLeftOut(), Null: c.GetNullable()}
			for _, a := range c.GetAnswers() {
				issue, choice := slices.Index(conversionIssues[:], a.GetIssue()), slices.Index(conversionChoices[:], a.GetChoice())
				if issue < 0 || choice < 0 {
					return nil, connect.NewError(connect.CodeInvalidArgument, "an answer names no such issue or choice")
				}
				if column.Choices == nil {
					column.Choices = map[convert.Issue]convert.Choice{}
				}
				column.Choices[convert.Issue(issue)] = convert.Choice(choice)
			}
			out.Columns = append(out.Columns, column)
		}
		spec.Tables = append(spec.Tables, out)
	}
	plan, err := convert.NewPlan(ctx, source, target, spec)
	if err != nil {
		return nil, conversionError(err, source.DB, target.DB)
	}
	return plan, nil
}

// conversionSource is a schema of a database, of a dump, or of an Access database.
func conversionSource(ctx context.Context, ref *dbselectv1.SchemaRef) (convert.Source, error) {
	conn, err := openConn(ctx, ref.GetConnectionId())
	if err != nil {
		return convert.Source{}, err
	}
	if dump, ok := conn.DB.(engine.ConvertedDump); ok {
		db, err := dump.ConvertSource(ctx, ref.GetSchema())
		if err != nil {
			return convert.Source{}, connect.NewError(connect.CodeFailedPrecondition, err.Error())
		}
		return convert.Source{DB: db, Schema: ref.GetSchema()}, nil
	}
	if file, ok := conn.DB.(engine.AccessFile); ok {
		db, err := file.ConvertSource(ctx, ref.GetSchema())
		if err != nil {
			return convert.Source{}, err
		}
		return convert.Source{DB: db, Schema: ref.GetSchema()}, nil
	}
	db, err := has[engine.Converter](conn.DB, "converting a database")
	if err != nil {
		return convert.Source{}, err
	}
	return convert.Source{DB: db, Schema: ref.GetSchema()}, nil
}

func conversionError(err error, sides ...engine.DataSource) *connect.Error {
	var refused *convert.Error
	if errors.As(err, &refused) {
		return connect.NewError(connect.CodeInvalidArgument, err.Error())
	}
	return sideError(err, sides...)
}

func (s *Service) PlanConversion(ctx context.Context, req *dbselectv1.PlanConversionRequest) (*dbselectv1.PlanConversionResponse, error) {
	ctx, cancel := queryContext(ctx, s.store)
	defer cancel()
	plan, err := planConversion(ctx, req)
	if err != nil {
		return nil, err
	}
	return dbselectv1.PlanConversionResponse_builder{Plan: conversionPlan(plan)}.Build(), nil
}

func conversionPlan(p *convert.Plan) *dbselectv1.ConversionPlan {
	out := dbselectv1.ConversionPlan_builder{
		LeftBehind: conversionRemainders(p.Left), Notes: p.Notes, Script: proto.String(p.Script()), Reason: proto.String(p.Ready()),
	}
	for _, t := range p.Tables {
		made := map[string]uint32{}
		for _, kind := range t.Makes() {
			made[kind]++
		}
		b := dbselectv1.ConversionTable_builder{
			Source: proto.String(t.Source), Target: proto.String(t.Target), Rows: proto.Float64(t.Rows), Problems: t.Problems, LeftBehind: conversionRemainders(t.Left),
			UniqueKeys: proto.Uint32(made["unique key"] + made["unique index"]), Indexes: proto.Uint32(made["index"]),
			Checks: proto.Uint32(made["check"]), ForeignKeys: proto.Uint32(made["foreign key"]),
		}
		for _, c := range t.Columns {
			b.Columns = append(b.Columns, dbselectv1.ConversionColumn_builder{
				Source: proto.String(c.Source), SourceType: proto.String(c.SourceType), Target: proto.String(c.Target), Type: proto.String(c.Type),
				SuggestedType: proto.String(c.Suggested), Nullable: proto.Bool(c.Nullable), DefaultValue: proto.String(c.Default),
				Identity: proto.Bool(c.Identity), Key: proto.Bool(c.Key), Reason: proto.String(c.Why), LeftOut: proto.Bool(c.Left), Notes: c.Notes,
			}.Build())
		}
		out.Tables = append(out.Tables, b.Build())
	}
	return out.Build()
}

func conversionRemainders(left []convert.Left) []*dbselectv1.ConversionRemainder {
	out := make([]*dbselectv1.ConversionRemainder, len(left))
	for i, l := range left {
		out[i] = dbselectv1.ConversionRemainder_builder{
			Kind: proto.String(l.Kind), Name: proto.String(l.Name), Table: proto.String(l.Table), Reason: proto.String(l.Reason()), Source: proto.String(l.Source),
		}.Build()
	}
	return out
}

// CheckConversion runs past the query timeout, until every table is read or the client closes the stream.
func (s *Service) CheckConversion(ctx context.Context, req *dbselectv1.CheckConversionRequest, stream dbselectv1connect.DbSelectServiceCheckConversionServerStream) error {
	planning, cancel := queryContext(ctx, s.store)
	defer cancel()
	plan, err := planConversion(planning, req)
	if err != nil {
		return err
	}
	var places []int
	for _, place := range req.GetChecked() {
		if int(place) >= len(plan.Tables) {
			return connect.NewError(connect.CodeInvalidArgument, "the plan has no such table")
		}
		places = append(places, int(place))
	}
	if len(places) == 0 {
		for i := range plan.Tables {
			places = append(places, i)
		}
	}
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	var sent time.Time
	err = plan.Check(ctx, places, func(table int, rows uint64) {
		if time.Since(sent) < dataProgress {
			return
		}
		sent = time.Now()
		if stream.Send(dbselectv1.CheckConversionResponse_builder{
			Progress: dbselectv1.ConversionCheckProgress_builder{Table: proto.Uint32(uint32(table)), Rows: proto.Uint64(rows)}.Build(),
		}.Build()) != nil {
			stop()
		}
	}, func(table int, c *convert.Checked) error {
		b := dbselectv1.ConversionCheck_builder{Table: proto.Uint32(uint32(table)), Rows: proto.Uint64(c.Rows)}
		if c.Err != nil {
			b.Error = proto.String(c.Err.Error())
		}
		for _, f := range c.Findings {
			finding := dbselectv1.ConversionFinding_builder{
				Column: proto.String(f.Column), Name: proto.String(f.Name), Issue: conversionIssues[f.Issue].Enum(), Rows: proto.Uint64(f.Rows),
				Example: proto.String(f.Example), Longest: proto.Uint32(uint32(f.Longest)), Type: proto.String(f.Type),
				Chosen: conversionChoices[f.Chosen].Enum(), Blocking: proto.Bool(f.Blocks),
			}
			for _, choice := range f.Choices {
				finding.Choices = append(finding.Choices, conversionChoices[choice])
			}
			b.Findings = append(b.Findings, finding.Build())
		}
		return stream.Send(dbselectv1.CheckConversionResponse_builder{Check: b.Build()}.Build())
	})
	if err != nil {
		return conversionError(err, plan.Source.DB, plan.Target.DB)
	}
	return nil
}

// mayConvert refuses to write to a connection that is read-only, or that asks before it is written to.
func mayConvert(conn *session.Conn, confirmed bool, script string) error {
	if conn.DB.Info().ReadOnly {
		return connect.NewError(connect.CodeFailedPrecondition, "the target's connection is read-only")
	}
	if conn.ConfirmWrites && !confirmed {
		return writesError(&engine.WritesNeedConfirming{Statements: []sqlsplit.Statement{{SQL: script, Length: len(script)}}})
	}
	return nil
}

// ConvertDatabase runs past the query timeout, until every table is made or it is cancelled.
func (s *Service) ConvertDatabase(ctx context.Context, req *dbselectv1.ConvertDatabaseRequest, stream dbselectv1connect.DbSelectServiceConvertDatabaseServerStream) error {
	sess, ok := session.FromContext(ctx)
	if !ok {
		return errNoConnection()
	}
	conn, err := openConn(ctx, req.GetTarget().GetConnectionId())
	if err != nil {
		return err
	}
	if len(req.GetTables()) == 0 {
		return connect.NewError(connect.CodeInvalidArgument, "a conversion names its tables")
	}
	planning, cancel := queryContext(ctx, s.store)
	defer cancel()
	plan, err := planConversion(planning, req)
	if err != nil {
		return err
	}
	if err := mayConvert(conn, req.GetWritesConfirmed(), plan.Script()); err != nil {
		return err
	}
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	held := &session.Conversion{ID: session.NewID(), Source: req.GetSource().GetConnectionId(), Target: req.GetTarget().GetConnectionId(), Cancel: stop}
	sess.HoldConversion(held)
	err = stream.Send(dbselectv1.ConvertDatabaseResponse_builder{
		Started: dbselectv1.ConversionStarted_builder{ConversionId: proto.String(held.ID), Plan: conversionPlan(plan)}.Build(),
	}.Build())
	if err != nil {
		return err
	}
	var sent time.Time
	last := -1
	stage := convert.StageCreate
	outcome, err := plan.Run(ctx, func(table int, now convert.Stage, rows uint64) {
		if table == last && now == stage && time.Since(sent) < dataProgress {
			return
		}
		sent, last, stage = time.Now(), table, now
		if stream.Send(dbselectv1.ConvertDatabaseResponse_builder{
			Progress: dbselectv1.ConversionProgress_builder{Table: proto.Uint32(uint32(table)), Stage: conversionStages[now].Enum(), Rows: proto.Uint64(rows)}.Build(),
		}.Build()) != nil {
			stop()
		}
	}, func(table int, m *convert.Made) error {
		return stream.Send(dbselectv1.ConvertDatabaseResponse_builder{Table: convertedTable(table, m)}.Build())
	})
	if err != nil {
		return conversionError(err, plan.Source.DB, plan.Target.DB)
	}
	held.Finish(outcome)
	done := dbselectv1.ConversionDone_builder{DurationMillis: proto.Uint64(uint64(outcome.Took.Milliseconds()))}
	for i, m := range outcome.Tables {
		if m != nil {
			done.Tables = append(done.Tables, convertedTable(i, m))
		}
	}
	if outcome.Moves != "" {
		done.Notes = []string{outcome.Moves}
	}
	if outcome.Err != nil {
		done.Error, done.Canceled = proto.String(outcome.Err.Error()), proto.Bool(errors.Is(outcome.Err, context.Canceled))
	}
	return stream.Send(dbselectv1.ConvertDatabaseResponse_builder{Done: done.Build()}.Build())
}

func convertedTable(table int, m *convert.Made) *dbselectv1.ConvertedTable {
	b := dbselectv1.ConvertedTable_builder{
		Table: proto.Uint32(uint32(table)), Created: proto.Bool(m.Created), Rows: proto.Uint64(m.Rows), Skipped: proto.Uint64(m.Skipped),
		LeftBehind: conversionRemainders(m.Left), NextNumber: proto.String(m.Next), DurationMillis: proto.Uint64(uint64(m.Took.Milliseconds())),
	}
	if m.Err != nil {
		b.Error = proto.String(m.Err.Error())
	}
	for _, c := range m.Changed {
		b.Changed = append(b.Changed, dbselectv1.ConvertedValues_builder{
			Column: proto.String(c.Column), Issue: conversionIssues[c.Issue].Enum(), Choice: conversionChoices[c.Choice].Enum(), Values: proto.Uint64(c.Values),
		}.Build())
	}
	return b.Build()
}

func (s *Service) CancelConversion(ctx context.Context, req *dbselectv1.CancelConversionRequest) (*dbselectv1.CancelConversionResponse, error) {
	if sess, ok := session.FromContext(ctx); ok {
		if held, ok := sess.Conversion(req.GetConversionId()); ok {
			held.Cancel()
		}
	}
	return &dbselectv1.CancelConversionResponse{}, nil
}

// heldConversion finds a conversion that has ended, and whose two connections are still open.
func heldConversion(ctx context.Context, id string) (*session.Session, *session.Conversion, *convert.Outcome, error) {
	sess, ok := session.FromContext(ctx)
	if !ok {
		return nil, nil, nil, errNoConnection()
	}
	held, ok := sess.Conversion(id)
	if !ok {
		return nil, nil, nil, connect.NewError(connect.CodeNotFound, "this conversion is no longer held")
	}
	outcome := held.Outcome()
	if outcome == nil {
		return nil, nil, nil, connect.NewError(connect.CodeFailedPrecondition, "the conversion has not ended")
	}
	return sess, held, outcome, nil
}

// ProveConversion runs past the query timeout, until every table is read or the client closes the stream.
func (s *Service) ProveConversion(ctx context.Context, req *dbselectv1.ProveConversionRequest, stream dbselectv1connect.DbSelectServiceProveConversionServerStream) error {
	sess, held, outcome, err := heldConversion(ctx, req.GetConversionId())
	if err != nil {
		return err
	}
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	var sent time.Time
	compared := 0
	proof, err := outcome.Prove(ctx, func(table int, source, target uint64) {
		if time.Since(sent) < dataProgress {
			return
		}
		sent = time.Now()
		if stream.Send(dbselectv1.ProveConversionResponse_builder{
			Progress: dbselectv1.ConversionProofProgress_builder{Table: proto.Uint32(uint32(table)), SourceRows: proto.Uint64(source), TargetRows: proto.Uint64(target)}.Build(),
		}.Build()) != nil {
			stop()
		}
	}, func(table int, r *convert.Proven) error {
		b := dbselectv1.ConversionProof_builder{Table: proto.Uint32(uint32(table)), Same: proto.Bool(r.Same()), ComparedTable: proto.Uint32(uint32(compared))}
		compared++
		switch {
		case r.Err != nil:
			b.Error = proto.String(r.Err.Error())
		case r.Whole != nil:
			b.Whole, b.SourceRows, b.TargetRows = proto.Bool(true), proto.Uint64(r.Whole.Source), proto.Uint64(r.Whole.Target)
		default:
			missing, changed, extra := r.Result.Count(datacompare.Insert), r.Result.Count(datacompare.Update), r.Result.Count(datacompare.Delete)
			b.Equal, b.Missing, b.Changed, b.Extra = proto.Uint64(r.Result.Same), proto.Uint64(missing), proto.Uint64(changed), proto.Uint64(extra)
			b.SourceRows, b.TargetRows = proto.Uint64(r.Result.Same+missing+changed), proto.Uint64(r.Result.Same+changed+extra)
		}
		return stream.Send(dbselectv1.ProveConversionResponse_builder{Proof: b.Build()}.Build())
	})
	if err != nil {
		return conversionError(err, outcome.Plan.Source.DB, outcome.Plan.Target.DB)
	}
	held.Prove(proof)
	done := dbselectv1.ConversionProofDone_builder{ReadTime: timestamppb.Now()}
	if proof.Compare != nil {
		id := session.NewID()
		sess.HoldCompare(&session.DataCompare{ID: id, Source: held.Source, Target: held.Target, Result: proof.Compare})
		done.CompareId, done.Compared, done.Notes, done.ReadTime = proto.String(id), dataTables(proof.Compare.Plan), proof.Compare.Moves, timestamppb.New(proof.Compare.ReadAt)
	}
	return stream.Send(dbselectv1.ProveConversionResponse_builder{Done: done.Build()}.Build())
}

func (s *Service) DropConvertedTables(ctx context.Context, req *dbselectv1.DropConvertedTablesRequest) (*dbselectv1.DropConvertedTablesResponse, error) {
	_, held, outcome, err := heldConversion(ctx, req.GetConversionId())
	if err != nil {
		return nil, err
	}
	conn, err := openConn(ctx, held.Target)
	if err != nil {
		return nil, err
	}
	places := make([]int, len(req.GetTables()))
	for i, place := range req.GetTables() {
		if places[i] = int(place); places[i] >= len(outcome.Tables) {
			return nil, connect.NewError(connect.CodeInvalidArgument, "the conversion has no such table")
		}
	}
	if err := mayConvert(conn, req.GetWritesConfirmed(), outcome.DropScript(places)); err != nil {
		return nil, err
	}
	ctx, cancel := queryContext(ctx, s.store)
	defer cancel()
	if err := outcome.Drop(ctx, places); err != nil {
		return nil, conversionError(err, outcome.Plan.Target.DB)
	}
	return &dbselectv1.DropConvertedTablesResponse{}, nil
}

func (s *Service) WriteConversionReport(ctx context.Context, req *dbselectv1.WriteConversionReportRequest) (*dbselectv1.WriteConversionReportResponse, error) {
	_, held, outcome, err := heldConversion(ctx, req.GetConversionId())
	if err != nil {
		return nil, err
	}
	path, err := outfile.FullPath(req.GetPath())
	if err != nil {
		return nil, exportFileError(err)
	}
	file, finish, err := outfile.Create(path, path+".part", req.GetOverwrite())
	if err != nil {
		return nil, exportFileError(err)
	}
	defer func() { _ = finish(false) }()
	p := outcome.Plan
	if err = outcome.Report(file, s.engineName(p.Source.DB.Info().Engine), s.engineName(p.Target.DB.Info().Engine), held.Proof()); err == nil {
		err = finish(true)
	}
	if err != nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, fmt.Sprintf("the file %s was not written: %v", path, err))
	}
	return dbselectv1.WriteConversionReportResponse_builder{Path: proto.String(path)}.Build(), nil
}
