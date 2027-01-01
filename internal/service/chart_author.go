package service

import (
	"context"
	"errors"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/chart"
	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/session"
)

var chartAuthors = map[config.Author]dbselectv1.ChartAuthor{
	config.AuthorPerson: dbselectv1.ChartAuthor_CHART_AUTHOR_PERSON,
	config.AuthorAI:     dbselectv1.ChartAuthor_CHART_AUTHOR_AI_CLIENT,
}

// authorOf is whose a window says the statement it sends is.
func authorOf(author dbselectv1.ChartAuthor) config.Author {
	for known, a := range chartAuthors {
		if a == author {
			return known
		}
	}
	return config.AuthorUnknown
}

// ClaimCharts records that the customer wrote the statements of charts saved before dbSelect kept who did.
func (s *ChartService) ClaimCharts(ctx context.Context, req *dbselectv1.ClaimChartsRequest) (*dbselectv1.ClaimChartsResponse, error) {
	claims := make([]chart.Claim, len(req.GetClaims()))
	for i, c := range req.GetClaims() {
		claims[i] = chart.Claim{ID: c.GetId(), SQL: c.GetSql(), Revision: c.GetRevision()}
	}
	charts, err := s.charts.Claim(claims)
	if errors.Is(err, chart.ErrNotFound) {
		return nil, errNoChart()
	}
	if err != nil {
		return nil, saveError(ctx, s.l, s.store, err)
	}
	s.l.InfoContext(ctx, "charts claimed",
		"charts", len(charts),
	)
	out := make([]*dbselectv1.Chart, len(charts))
	for i, c := range charts {
		out[i] = chartProto(c)
	}
	return dbselectv1.ClaimChartsResponse_builder{Charts: out}.Build(), nil
}

// drawChart runs a chart's statement on the database its author may have it run on.
//
// The customer's runs on the window's own. An AI client's runs as the connection's AI login, so that it does nothing the
// client could not have done itself. Where the connection has no such login, it runs on the window's where the database
// holds it to reading, and elsewhere only while the client may write.
//
// A chart whose author is not known runs on the window's where that is held to reading. Where it is not, it may be an AI
// client's: it runs as the AI login, and with none waits for the customer to say it is theirs.
func (s *ChartService) drawChart(ctx context.Context, c chart.Chart, conn *session.Conn) (*dbselectv1.RunChartResponse, error) {
	entry, _ := s.store.Config().Connection(conn.SavedName)
	_, reads := conn.DB.(engine.ReadOnlyQuerier)
	unheld := new(engine.NotHeldError)
	switch {
	case c.Author == config.AuthorPerson:
		return s.draw(ctx, c, conn, conn.DB)
	case c.Author == config.AuthorUnknown && reads:
		drawn, err := s.draw(ctx, c, conn, conn.DB)
		if !errors.As(err, &unheld) {
			return drawn, err
		}
		if entry.MCPLogin == nil {
			return nil, unclaimed(connect.NewError(connect.CodeFailedPrecondition, notKnown+", and "+unheld.Error()), false)
		}
	case entry.MCPLogin != nil:
	case c.Author == config.AuthorUnknown:
		return nil, unclaimed(connect.NewError(connect.CodeFailedPrecondition, notKnown+", and this database cannot hold it to reading: it was not run. It runs once you say it is yours"), false)
	case !reads && entry.MCP != config.MCPReadWrite:
		return nil, connect.NewError(connect.CodeFailedPrecondition, "an AI client wrote this chart's statement, which this database cannot hold to reading, and the connection has no AI login to run it as: it was not run. Open it in a query tab to run it by hand")
	default:
		drawn, err := s.draw(ctx, c, conn, conn.DB)
		if errors.As(err, &unheld) {
			return nil, connect.NewError(connect.CodeFailedPrecondition, "an AI client wrote this chart's statement, and "+unheld.Error())
		}
		return drawn, err
	}
	drawn, err := s.drawAsAI(ctx, c, conn)
	if cerr := new(connect.Error); c.Author == config.AuthorUnknown && errors.As(err, &cerr) {
		return nil, unclaimed(cerr, true)
	}
	if c.Author == config.AuthorUnknown && err == nil {
		drawn.SetAsAiLogin(true)
	}
	return drawn, err
}

// notKnown begins what a chart of no known author is refused with.
const notKnown = "this chart was saved before dbSelect 1.3.0, which was the first to note who wrote a chart's statement"

func (s *ChartService) drawAsAI(ctx context.Context, c chart.Chart, conn *session.Conn) (*dbselectv1.RunChartResponse, error) {
	why := "an AI client wrote this chart's statement"
	if c.Author == config.AuthorUnknown {
		why = notKnown
	}
	db, err := s.logins.AILogin(ctx, conn.SavedName)
	if err != nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, why+", so it runs as the connection's AI login, and that did not open: "+err.Error())
	}
	drawn, err := s.draw(ctx, c, conn, db)
	if unheld := new(engine.NotHeldError); errors.As(err, &unheld) {
		return nil, connect.NewError(connect.CodeFailedPrecondition, why+", so it runs as the connection's AI login, and "+unheld.Error())
	}
	return drawn, err
}

// unclaimed marks the error of a chart that its customer may say is theirs.
func unclaimed(cerr *connect.Error, asAI bool) *connect.Error {
	return withDetail(cerr, dbselectv1.ChartUnclaimed_builder{AsAiLogin: proto.Bool(asAI)}.Build())
}
