package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/gen/dbselect/v1/dbselectv1connect"
	"github.com/MicahParks/dbselect/internal/chart"
	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/session"
)

// ChartService keeps charts, saved and not, and runs one for a browser to draw.
type ChartService struct {
	store  *config.Store
	charts *chart.Store
	logins AILogins
	l      *slog.Logger
}

// AILogins opens a saved connection as its AI login.
type AILogins interface {
	AILogin(ctx context.Context, name string) (engine.DB, error)
}

var _ dbselectv1connect.ChartServiceHandler = (*ChartService)(nil)

func NewChart(store *config.Store, charts *chart.Store, logins AILogins, l *slog.Logger) *ChartService {
	return &ChartService{store: store, charts: charts, logins: logins, l: l}
}

func (s *ChartService) ListCharts(_ context.Context, _ *dbselectv1.ListChartsRequest) (*dbselectv1.ListChartsResponse, error) {
	charts, missing := s.charts.List(), s.charts.FolderMissing()
	out := make([]*dbselectv1.Chart, len(charts))
	for i, c := range charts {
		out[i] = chartProto(c)
	}
	return dbselectv1.ListChartsResponse_builder{Charts: out, FolderMissing: proto.Bool(missing)}.Build(), nil
}

func (s *ChartService) GetChart(_ context.Context, req *dbselectv1.GetChartRequest) (*dbselectv1.GetChartResponse, error) {
	c, ok := s.charts.Get(req.GetId())
	if !ok {
		return nil, errNoChart()
	}
	return dbselectv1.GetChartResponse_builder{Chart: chartProto(c)}.Build(), nil
}

func (s *ChartService) CreateChart(ctx context.Context, req *dbselectv1.CreateChartRequest) (*dbselectv1.CreateChartResponse, error) {
	c, err := s.charts.Create(chartConfig(req.GetChart()), req.GetChart().GetSaved(), placeOf(req.HasPlace(), req.GetPlace()))
	if err != nil {
		return nil, saveError(ctx, s.l, s.store, err)
	}
	s.l.InfoContext(ctx, "chart created",
		"chart", c.ID,
		"connection", c.Connection,
		"saved", c.Saved,
	)
	return dbselectv1.CreateChartResponse_builder{Chart: chartProto(c)}.Build(), nil
}

func (s *ChartService) UpdateChart(ctx context.Context, req *dbselectv1.UpdateChartRequest) (*dbselectv1.UpdateChartResponse, error) {
	c, err := s.charts.Update(chartConfig(req.GetChart()), req.GetChart().GetSaved(), placeOf(req.HasPlace(), req.GetPlace()), req.GetChart().GetFile().GetRevision())
	if errors.Is(err, chart.ErrNotFound) {
		return nil, errNoChart()
	}
	if err != nil {
		return nil, saveError(ctx, s.l, s.store, err)
	}
	s.l.InfoContext(ctx, "chart updated",
		"chart", c.ID,
		"saved", c.Saved,
	)
	return dbselectv1.UpdateChartResponse_builder{Chart: chartProto(c)}.Build(), nil
}

func (s *ChartService) DeleteChart(ctx context.Context, req *dbselectv1.DeleteChartRequest) (*dbselectv1.DeleteChartResponse, error) {
	err := s.charts.Delete(req.GetId(), req.GetRevision())
	if errors.Is(err, chart.ErrNotFound) {
		return nil, errNoChart()
	}
	if err != nil {
		return nil, saveError(ctx, s.l, s.store, err)
	}
	s.l.InfoContext(ctx, "chart deleted",
		"chart", req.GetId(),
	)
	return &dbselectv1.DeleteChartResponse{}, nil
}

// runsOn is the database a chart's statement runs on: the window's own, or where an AI client wrote the statement, one
// opened as the connection's AI login, so that it does nothing the client could not have done itself. Where the
// connection has no such login, and its database cannot hold a statement to reading, it runs only while the client may
// write.
func (s *ChartService) runsOn(ctx context.Context, c chart.Chart, conn *session.Conn) (engine.DB, error) {
	if !c.ByAI {
		return conn.DB, nil
	}
	entry, _ := s.store.Config().Connection(conn.SavedName)
	if entry.MCPLogin != nil {
		db, err := s.logins.AILogin(ctx, conn.SavedName)
		if err != nil {
			return nil, connect.NewError(connect.CodeFailedPrecondition, "an AI client wrote this chart's statement, so it runs as the connection's AI login, and that did not open: "+err.Error())
		}
		return db, nil
	}
	if _, holds := conn.DB.(engine.ReadOnlyQuerier); !holds && entry.MCP != config.MCPReadWrite {
		return nil, connect.NewError(connect.CodeFailedPrecondition, "an AI client wrote this chart's statement, which this database cannot hold to reading, and the connection has no AI login to run it as: it was not run. Open it in a query tab to run it by hand")
	}
	return conn.DB, nil
}

// RunChart runs a chart's statement as a read-only query. An AI client may have written it, and the window's own
// connection may write: the engine's refusal stands between the two, and its AI login where there is one.
func (s *ChartService) RunChart(ctx context.Context, req *dbselectv1.RunChartRequest) (*dbselectv1.RunChartResponse, error) {
	conn, err := openConn(ctx, req.GetConnectionId())
	if err != nil {
		return nil, err
	}
	c, ok := s.charts.Get(req.GetId())
	if !ok {
		return nil, errNoChart()
	}
	switch {
	case c.File != nil && !c.Drawable():
		return nil, connect.NewError(connect.CodeFailedPrecondition, "the chart's file cannot be read: "+c.File.Problem)
	case c.File != nil && !c.On(conn.SavedName):
		return nil, connect.NewError(connect.CodeFailedPrecondition, "the chart is of a kind of connection that this one is not")
	case c.File != nil && c.File.Revision != req.GetRevision():
		return nil, connect.NewError(connect.CodeAborted, "the chart's file changed on disk after it was read, so its statement was not run: open the chart again")
	case c.File == nil && conn.SavedName != c.Connection:
		return nil, connect.NewError(connect.CodeFailedPrecondition, fmt.Sprintf("the chart is of the saved connection %q, which this connection was not opened from", c.Connection))
	}
	ctx, cancel := queryContext(ctx, s.store)
	defer cancel()

	result := &dbselectv1.ResultSet{}
	b := dbselectv1.RunChartResponse_builder{Result: result}
	var refused *dbselectv1.QueryError
	db, err := s.runsOn(ctx, c, conn)
	if err != nil {
		return nil, err
	}
	p := engine.ChartParams(db, c.SQL, s.store.Config().MaxQueryRows)
	// A chart is drawn unasked. Where the database cannot hold its statement to reading, a connection that
	// confirms writes runs none that may write, and no connection runs one from a file: whoever can change the folder
	// wrote it.
	p.ConfirmWrites = (conn.ConfirmWrites || c.File != nil) && !p.ReadOnly
	err = engine.Run(ctx, db, p, func(event *dbselectv1.ExecuteQueryResponse) error {
		switch {
		case event.HasColumns():
			if event.GetColumns().GetResult() > 0 {
				return engine.ErrManyResultSets
			}
			result.SetColumns(event.GetColumns().GetColumns())
		case event.HasRows():
			result.SetRows(append(result.GetRows(), event.GetRows().GetRows()...))
		case event.HasDone():
			done := event.GetDone()
			b.RowCount = proto.Uint64(done.GetRowCount())
			b.Truncated = proto.Bool(done.GetTruncated())
			b.DurationMs = proto.Uint64(done.GetDurationMillis())
		case event.HasFailed():
			refused = event.GetFailed().GetError()
		}
		return nil
	})
	var writes *engine.WritesNeedConfirming
	switch {
	case errors.As(err, &writes) && c.File != nil:
		return nil, connect.NewError(connect.CodeFailedPrecondition, "this chart is a file of the folder, and its statement may write, which this database cannot be told to refuse: it was not run. Open it in a query tab to run it by hand")
	case errors.As(err, &writes):
		return nil, connect.NewError(connect.CodeFailedPrecondition, "this connection confirms writes, and a chart is drawn unasked: its statement may write, so it was not run")
	case errors.Is(err, engine.ErrManyStatements):
		return nil, connect.NewError(connect.CodeInvalidArgument, "a chart draws the result of one statement, and its SQL holds more")
	case errors.Is(err, engine.ErrManyResultSets):
		return nil, connect.NewError(connect.CodeInvalidArgument, err.Error())
	case err != nil:
		return nil, rpcError(db, err)
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return nil, connect.NewError(connect.CodeDeadlineExceeded, "the chart's statement ran past the query timeout")
	case refused != nil:
		return nil, refusedError(refused)
	}
	return b.Build(), nil
}

func errNoChart() *connect.Error {
	return connect.NewError(connect.CodeNotFound, "no such chart: it may have been deleted, or made before dbSelect last started and never saved")
}
