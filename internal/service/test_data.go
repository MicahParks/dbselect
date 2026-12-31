package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/gen/dbselect/v1/dbselectv1connect"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/outfile"
	"github.com/MicahParks/dbselect/internal/session"
	"github.com/MicahParks/dbselect/internal/testdata"
)

var testDataStages = [...]dbselectv1.TestDataStage{
	testdata.StageTrying:     dbselectv1.TestDataStage_TEST_DATA_STAGE_TRYING,
	testdata.StageRows:       dbselectv1.TestDataStage_TEST_DATA_STAGE_ROWS,
	testdata.StageKeys:       dbselectv1.TestDataStage_TEST_DATA_STAGE_KEYS,
	testdata.StageCommitting: dbselectv1.TestDataStage_TEST_DATA_STAGE_COMMITTING,
}

func (s *Service) ListTestDataGenerators(context.Context, *dbselectv1.ListTestDataGeneratorsRequest) (*dbselectv1.ListTestDataGeneratorsResponse, error) {
	out := make([]*dbselectv1.TestDataGeneratorInfo, len(testdata.Generators))
	for i, g := range testdata.Generators {
		b := dbselectv1.TestDataGeneratorInfo_builder{
			Id: proto.String(g.ID), Label: proto.String(g.Label), Version: proto.Uint32(g.Version),
			// The messages' enums follow the package's, whose settings begin at none.
			Settings: dbselectv1.TestDataSettings(g.Settings + 1).Enum(),
		}
		for _, k := range g.Kinds {
			b.Kinds = append(b.Kinds, dbselectv1.TestDataKind(k))
		}
		out[i] = b.Build()
	}
	return dbselectv1.ListTestDataGeneratorsResponse_builder{Generators: out}.Build(), nil
}

func testDataRecipe(r *dbselectv1.TestDataRecipe) testdata.Recipe {
	out := testdata.Recipe{Seed: r.GetSeed(), Today: r.GetToday()}
	for _, t := range r.GetTables() {
		spec := testdata.TableSpec{Table: t.GetTable(), LeftOut: t.GetLeftOut()}
		switch t.WhichCount() {
		case dbselectv1.TestDataTableSpec_Rows_case:
			spec.Rows = proto.Uint64(t.GetRows())
		case dbselectv1.TestDataTableSpec_PerParent_case:
			each := t.GetPerParent()
			spec.PerParent = &testdata.PerParent{ForeignKey: each.GetForeignKey(), From: each.GetFrom(), To: each.GetTo()}
		}
		for _, c := range t.GetColumns() {
			column := testdata.ColumnSpec{Column: c.GetColumn()}
			if c.HasGenerator() {
				column.Generator = testDataGenerator(c.GetGenerator())
			}
			if c.HasNullPercent() {
				column.Null = proto.Uint32(c.GetNullPercent())
			}
			spec.Columns = append(spec.Columns, column)
		}
		out.Tables = append(out.Tables, spec)
	}
	return out
}

func testDataGenerator(g *dbselectv1.TestDataGenerator) *testdata.Generator {
	out := &testdata.Generator{
		ID: g.GetId(), Value: g.GetValue(), From: g.GetFrom(), To: g.GetTo(), LastDays: g.GetLastDays(), Spread: testdata.Spread(g.GetSpread()),
		Start: g.GetStart(), Step: g.GetStep(), Pattern: g.GetPattern(), MinWords: g.GetMinWords(), MaxWords: g.GetMaxWords(),
		Table: g.GetTable(), Column: g.GetColumn(), Parents: testdata.Parents(g.GetParents()), Follows: g.GetFollows(),
	}
	for _, c := range g.GetChoices() {
		out.Choices = append(out.Choices, testdata.Choice{Value: c.GetValue(), Weight: c.GetWeight()})
	}
	return out
}

func testDataGeneratorOf(g testdata.Generator) *dbselectv1.TestDataGenerator {
	b := dbselectv1.TestDataGenerator_builder{
		Id: proto.String(g.ID), Value: proto.String(g.Value), From: proto.String(g.From), To: proto.String(g.To), LastDays: proto.Uint32(g.LastDays),
		Spread: dbselectv1.TestDataSpread(g.Spread).Enum(), Start: proto.String(g.Start), Step: proto.String(g.Step), Pattern: proto.String(g.Pattern),
		MinWords: proto.Uint32(g.MinWords), MaxWords: proto.Uint32(g.MaxWords), Table: proto.String(g.Table), Column: proto.String(g.Column),
		Parents: dbselectv1.TestDataParents(g.Parents).Enum(), Follows: g.Follows,
	}
	for _, c := range g.Choices {
		b.Choices = append(b.Choices, dbselectv1.TestDataChoice_builder{Value: proto.String(c.Value), Weight: proto.Uint32(c.Weight)}.Build())
	}
	return b.Build()
}

func testDataError(db engine.DB, err error) *connect.Error {
	var refused *testdata.Error
	var notReady *testdata.NotReady
	switch {
	case errors.As(err, &refused):
		return connect.NewError(connect.CodeInvalidArgument, err.Error())
	case errors.As(err, &notReady):
		return connect.NewError(connect.CodeFailedPrecondition, err.Error())
	}
	return rpcError(db, err)
}

// testDataFacts are what is known of a schema, read again where fresh asks for it.
func testDataFacts(ctx context.Context, conn *session.Conn, schema string, fresh bool) (*testdata.Facts, error) {
	db, err := has[engine.Filler](conn.DB, "making test data")
	if err != nil {
		return nil, err
	}
	if known := conn.Facts(schema); known != nil && !fresh {
		return known, nil
	}
	facts, err := testdata.Read(ctx, db, schema)
	if err != nil {
		return nil, testDataError(db, err)
	}
	conn.KeepFacts(schema, facts)
	return facts, nil
}

func planTestData(ctx context.Context, facts *testdata.Facts, recipe testdata.Recipe, sampled []string) (*testdata.Plan, error) {
	plan, err := testdata.NewPlan(ctx, facts, func(ctx context.Context) (engine.DataReader, error) { return facts.DB.DataReader(ctx, false) }, recipe, sampled)
	if err != nil {
		return nil, testDataError(facts.DB, err)
	}
	return plan, nil
}

func (s *Service) PlanTestData(ctx context.Context, req *dbselectv1.PlanTestDataRequest) (*dbselectv1.PlanTestDataResponse, error) {
	conn, err := openConn(ctx, req.GetConnectionId())
	if err != nil {
		return nil, err
	}
	ctx, cancel := queryContext(ctx, s.store)
	defer cancel()
	facts, err := testDataFacts(ctx, conn, req.GetSchema(), req.GetRefresh())
	if err != nil {
		return nil, err
	}
	plan, err := planTestData(ctx, facts, testDataRecipe(req.GetRecipe()), req.GetSampled())
	if err != nil {
		return nil, err
	}
	return dbselectv1.PlanTestDataResponse_builder{Plan: testDataPlan(plan, typedName(conn, plan))}.Build(), nil
}

// typedName is what is typed before a plan is filled: the connection's name, or its database's where it has none. It
// is empty where every table filled is empty and the connection asks nothing.
func typedName(conn *session.Conn, plan *testdata.Plan) string {
	if !conn.ConfirmWrites && !slices.ContainsFunc(plan.Order, func(t *testdata.Table) bool { return t.Held > 0 }) {
		return ""
	}
	info := conn.DB.Info()
	for _, name := range []string{conn.SavedName, info.Database, info.File} {
		if name != "" {
			return name
		}
	}
	return "fill"
}

func testDataPlan(p *testdata.Plan, typed string) *dbselectv1.TestDataPlan {
	out := dbselectv1.TestDataPlan_builder{Today: proto.String(p.Today), TypedName: proto.String(typed)}
	for _, t := range p.Order {
		out.Order = append(out.Order, t.Name)
	}
	for _, t := range p.Tables {
		b := dbselectv1.TestDataTable_builder{
			Name: proto.String(t.Name), Filled: proto.Bool(t.Filled), Rows: proto.Uint64(t.Rows), HeldRows: proto.Uint64(t.Held),
			HeldEstimated: proto.Bool(t.HeldEstimated), Triggers: t.Triggers, UnreadChecks: t.UnreadChecks, Refusal: proto.String(t.Refusal),
			Problem: testDataProblem(t.Problem), Notes: t.Notes,
		}
		if each := t.PerParent; each != nil {
			b.PerParent = dbselectv1.TestDataPerParent_builder{ForeignKey: proto.String(each.ForeignKey), From: proto.Uint32(each.From), To: proto.Uint32(each.To)}.Build()
		}
		for _, parent := range t.Parents {
			b.Parents = append(b.Parents, dbselectv1.TestDataParent_builder{
				ForeignKey: proto.String(parent.ForeignKey), Columns: parent.Columns, Schema: proto.String(parent.Schema), Table: proto.String(parent.Table),
				Filled: proto.Bool(parent.Filled), HeldRows: proto.Uint64(parent.Held), HeldEstimated: proto.Bool(parent.HeldEstimated),
			}.Build())
		}
		for _, c := range t.Columns {
			column := dbselectv1.TestDataColumn_builder{
				Name: proto.String(c.Name), Type: proto.String(c.Type), Kind: dbselectv1.TestDataKind(c.Kind).Enum(), Nullable: proto.Bool(c.Nullable),
				Key: proto.Bool(c.Key), Unique: proto.Bool(c.Unique), References: proto.String(c.References), DatabaseFills: proto.String(c.DatabaseFills),
				NullPercent: proto.Uint32(c.Null), GuessedNullPercent: proto.Uint32(c.GuessNull), Problem: testDataProblem(c.Problem), Notes: c.Notes,
				HasDefault: proto.Bool(c.HasDefault),
			}
			if c.DatabaseFills == "" {
				column.Generator, column.Guess = testDataGeneratorOf(c.Generator), testDataGeneratorOf(c.Guess)
			}
			b.Columns = append(b.Columns, column.Build())
		}
		for _, row := range t.Samples {
			cells := make([]*dbselectv1.Cell, len(row))
			for i, v := range row {
				cells[i] = testDataCell(v)
			}
			b.SampleRows = append(b.SampleRows, dbselectv1.Row_builder{Cells: cells}.Build())
		}
		out.Tables = append(out.Tables, b.Build())
	}
	return out.Build()
}

func testDataCell(v []byte) *dbselectv1.Cell {
	if v == nil {
		return dbselectv1.Cell_builder{IsNull: proto.Bool(true)}.Build()
	}
	return dbselectv1.Cell_builder{Text: proto.String(string(v))}.Build()
}

func testDataProblem(p *testdata.Problem) *dbselectv1.TestDataProblem {
	if p == nil {
		return nil
	}
	return dbselectv1.TestDataProblem_builder{
		Message: proto.String(p.Message), Setting: proto.String(p.Setting), MostRows: proto.Uint64(p.Most), AddTable: proto.String(p.AddTable), Generators: p.Generators,
	}.Build()
}

// mayFill refuses a fill of a connection that is read-only, that was not agreed to, or whose name was not typed.
func mayFill(conn *session.Conn, req *dbselectv1.FillTestDataRequest, typed string) error {
	switch {
	case conn.DB.Info().ReadOnly:
		return connect.NewError(connect.CodeFailedPrecondition, "this connection is read-only")
	case !req.GetWritesConfirmed():
		return connect.NewError(connect.CodeFailedPrecondition, "a fill writes to the database, so it needs writes_confirmed")
	case typed != "" && req.GetTypedName() != typed:
		return connect.NewError(connect.CodeFailedPrecondition, fmt.Sprintf("a fill of tables that hold rows, or on a connection that confirms writes, needs the name %q typed", typed))
	}
	return nil
}

// FillTestData runs past the query timeout, until every table is filled or it is cancelled.
func (s *Service) FillTestData(ctx context.Context, req *dbselectv1.FillTestDataRequest, stream dbselectv1connect.DbSelectServiceFillTestDataServerStream) error {
	sess, ok := session.FromContext(ctx)
	if !ok {
		return errNoConnection()
	}
	conn, err := openConn(ctx, req.GetConnectionId())
	if err != nil {
		return err
	}
	// What needs no plan is refused before one is made.
	if err := mayFill(conn, req, ""); err != nil {
		return err
	}
	planning, cancel := queryContext(ctx, s.store)
	defer cancel()
	facts, err := testDataFacts(planning, conn, req.GetSchema(), true)
	if err != nil {
		return err
	}
	recipe := testDataRecipe(req.GetRecipe())
	plan, err := planTestData(planning, facts, recipe, nil)
	if err != nil {
		return err
	}
	if err := mayFill(conn, req, typedName(conn, plan)); err != nil {
		return err
	}
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	held := &session.TestDataFill{ID: session.NewID(), Conn: conn.ID, Cancel: stop}
	sess.HoldFill(held)
	defer sess.DropFill(held.ID)
	// The counts it read are not those it leaves.
	defer conn.KeepFacts(req.GetSchema(), nil)
	began := time.Now()
	var sent time.Time
	last, stage := -1, testdata.StageTrying
	counts, err := testdata.Fill(ctx, facts, recipe, testdata.Watch{
		Started: func(tables []testdata.Count) error {
			return stream.Send(dbselectv1.FillTestDataResponse_builder{
				Started: dbselectv1.TestDataStarted_builder{FillId: proto.String(held.ID), Tables: testDataCounts(tables)}.Build(),
			}.Build())
		},
		Progress: func(now testdata.Stage, table int, rows uint64) {
			if table == last && now == stage && time.Since(sent) < dataProgress {
				return
			}
			sent, last, stage = time.Now(), table, now
			if stream.Send(dbselectv1.FillTestDataResponse_builder{Progress: testDataProgress(now, table, rows)}.Build()) != nil {
				stop()
			}
		},
	})
	done := dbselectv1.TestDataDone_builder{DurationMillis: proto.Uint64(uint64(time.Since(began).Milliseconds())), Tables: testDataCounts(counts)}
	var refused *testdata.Refused
	switch {
	case err == nil:
	case len(counts) > 0:
		done.Notes = []string{err.Error()}
	case errors.As(err, &refused) && refused.Unknown:
		done.Refusal = testDataRefusal(conn.DB, refused)
	case ctx.Err() != nil:
		done.Canceled = proto.Bool(true)
	case refused != nil:
		done.Refusal = testDataRefusal(conn.DB, refused)
	default:
		return testDataError(conn.DB, err)
	}
	return stream.Send(dbselectv1.FillTestDataResponse_builder{Done: done.Build()}.Build())
}

func testDataProgress(stage testdata.Stage, table int, rows uint64) *dbselectv1.TestDataProgress {
	return dbselectv1.TestDataProgress_builder{Stage: testDataStages[stage].Enum(), Table: proto.Uint32(uint32(table)), Rows: proto.Uint64(rows)}.Build()
}

func testDataCounts(counts []testdata.Count) []*dbselectv1.TestDataCount {
	out := make([]*dbselectv1.TestDataCount, len(counts))
	for i, c := range counts {
		out[i] = dbselectv1.TestDataCount_builder{
			Table: proto.String(c.Table), HeldRows: proto.Uint64(c.Held), HeldEstimated: proto.Bool(c.HeldEstimated), Rows: proto.Uint64(c.Rows), DurationMillis: proto.Uint64(uint64(c.Took.Milliseconds())),
		}.Build()
	}
	return out
}

func testDataRefusal(db engine.DB, r *testdata.Refused) *dbselectv1.TestDataRefusal {
	message := r.Err.Error()
	if said := db.Describe(r.Err); said != nil && said.GetMessage() != "" {
		message = said.GetMessage()
	}
	b := dbselectv1.TestDataRefusal_builder{
		Message: proto.String(message), Table: proto.String(r.Table), Trying: proto.Bool(r.Trying), Row: proto.Uint64(r.Row), Unknown: proto.Bool(r.Unknown),
	}
	for _, v := range r.Values {
		b.Values = append(b.Values, dbselectv1.CellChange_builder{Column: proto.String(v.Column), Value: testDataCell(v.Text)}.Build())
	}
	return b.Build()
}

func (s *Service) CancelTestDataFill(ctx context.Context, req *dbselectv1.CancelTestDataFillRequest) (*dbselectv1.CancelTestDataFillResponse, error) {
	if sess, ok := session.FromContext(ctx); ok {
		if held, ok := sess.Fill(req.GetFillId()); ok {
			held.Cancel()
		}
	}
	return &dbselectv1.CancelTestDataFillResponse{}, nil
}

// WriteTestData runs past the query timeout, until the file is written or the client closes the stream.
func (s *Service) WriteTestData(ctx context.Context, req *dbselectv1.WriteTestDataRequest, stream dbselectv1connect.DbSelectServiceWriteTestDataServerStream) error {
	conn, err := openConn(ctx, req.GetConnectionId())
	if err != nil {
		return err
	}
	path, err := outfile.FullPath(req.GetPath())
	if err != nil {
		return exportFileError(err)
	}
	planning, cancel := queryContext(ctx, s.store)
	defer cancel()
	facts, err := testDataFacts(planning, conn, req.GetSchema(), true)
	if err != nil {
		return err
	}
	file, finish, err := outfile.Create(path, path+".part", req.GetOverwrite())
	if err != nil {
		return exportFileError(err)
	}
	defer func() { _ = finish(false) }()
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	var sent time.Time
	last := -1
	rows, err := testdata.Write(ctx, facts, testDataRecipe(req.GetRecipe()), file, func(table int, rows uint64) {
		if table == last && time.Since(sent) < dataProgress {
			return
		}
		sent, last = time.Now(), table
		if stream.Send(dbselectv1.WriteTestDataResponse_builder{Progress: testDataProgress(testdata.StageRows, table, rows)}.Build()) != nil {
			stop()
		}
	})
	if err != nil {
		return testDataError(conn.DB, err)
	}
	if err := finish(true); err != nil {
		return connect.NewError(connect.CodeFailedPrecondition, fmt.Sprintf("the file %s was not written: %v", path, err))
	}
	return stream.Send(dbselectv1.WriteTestDataResponse_builder{
		Done: dbselectv1.WrittenTestData_builder{Path: proto.String(path), Rows: proto.Uint64(rows)}.Build(),
	}.Build())
}
