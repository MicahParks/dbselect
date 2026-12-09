package service

import (
	"context"
	"errors"
	"log/slog"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/gen/dbselect/v1/dbselectv1connect"
	"github.com/MicahParks/dbselect/internal/chart"
	"github.com/MicahParks/dbselect/internal/config"
)

// DashboardService keeps dashboards, saved and not.
type DashboardService struct {
	store  *config.Store
	charts *chart.Store
	l      *slog.Logger
}

var _ dbselectv1connect.DashboardServiceHandler = (*DashboardService)(nil)

func NewDashboard(store *config.Store, charts *chart.Store, l *slog.Logger) *DashboardService {
	return &DashboardService{store: store, charts: charts, l: l}
}

var (
	tileSizes = map[string]dbselectv1.TileSize{
		config.TileWide:  dbselectv1.TileSize_TILE_SIZE_WIDE,
		config.TileTall:  dbselectv1.TileSize_TILE_SIZE_TALL,
		config.TileLarge: dbselectv1.TileSize_TILE_SIZE_LARGE,
	}
	dashboardRefreshes = map[string]dbselectv1.DashboardRefresh{
		"30s": dbselectv1.DashboardRefresh_DASHBOARD_REFRESH_THIRTY_SECONDS,
		"1m":  dbselectv1.DashboardRefresh_DASHBOARD_REFRESH_ONE_MINUTE,
		"5m":  dbselectv1.DashboardRefresh_DASHBOARD_REFRESH_FIVE_MINUTES,
		"15m": dbselectv1.DashboardRefresh_DASHBOARD_REFRESH_FIFTEEN_MINUTES,
		"1h":  dbselectv1.DashboardRefresh_DASHBOARD_REFRESH_ONE_HOUR,
	}
)

func (s *DashboardService) ListDashboards(_ context.Context, _ *dbselectv1.ListDashboardsRequest) (*dbselectv1.ListDashboardsResponse, error) {
	dashboards := s.charts.ListDashboards()
	out := make([]*dbselectv1.Dashboard, len(dashboards))
	for i, d := range dashboards {
		out[i] = dashboardProto(d)
	}
	return dbselectv1.ListDashboardsResponse_builder{Dashboards: out}.Build(), nil
}

func (s *DashboardService) GetDashboard(_ context.Context, req *dbselectv1.GetDashboardRequest) (*dbselectv1.GetDashboardResponse, error) {
	d, ok := s.charts.GetDashboard(req.GetId())
	if !ok {
		return nil, errNoDashboard()
	}
	return dbselectv1.GetDashboardResponse_builder{Dashboard: dashboardProto(d)}.Build(), nil
}

func (s *DashboardService) CreateDashboard(ctx context.Context, req *dbselectv1.CreateDashboardRequest) (*dbselectv1.CreateDashboardResponse, error) {
	d, err := s.charts.CreateDashboard(dashboardConfig(req.GetDashboard()), req.GetDashboard().GetSaved())
	if err != nil {
		return nil, saveError(ctx, s.l, s.store, err)
	}
	s.l.InfoContext(ctx, "dashboard created",
		"dashboard", d.ID,
		"connection", d.Connection,
		"saved", d.Saved,
	)
	return dbselectv1.CreateDashboardResponse_builder{Dashboard: dashboardProto(d)}.Build(), nil
}

func (s *DashboardService) UpdateDashboard(ctx context.Context, req *dbselectv1.UpdateDashboardRequest) (*dbselectv1.UpdateDashboardResponse, error) {
	d, err := s.charts.UpdateDashboard(dashboardConfig(req.GetDashboard()), req.GetDashboard().GetSaved())
	if errors.Is(err, chart.ErrNoDashboard) {
		return nil, errNoDashboard()
	}
	if err != nil {
		return nil, saveError(ctx, s.l, s.store, err)
	}
	s.l.InfoContext(ctx, "dashboard updated",
		"dashboard", d.ID,
		"saved", d.Saved,
	)
	return dbselectv1.UpdateDashboardResponse_builder{Dashboard: dashboardProto(d)}.Build(), nil
}

func (s *DashboardService) DeleteDashboard(ctx context.Context, req *dbselectv1.DeleteDashboardRequest) (*dbselectv1.DeleteDashboardResponse, error) {
	err := s.charts.DeleteDashboard(req.GetId())
	if errors.Is(err, chart.ErrNoDashboard) {
		return nil, errNoDashboard()
	}
	if err != nil {
		return nil, saveError(ctx, s.l, s.store, err)
	}
	s.l.InfoContext(ctx, "dashboard deleted",
		"dashboard", req.GetId(),
	)
	return &dbselectv1.DeleteDashboardResponse{}, nil
}

func dashboardProto(d chart.Dashboard) *dbselectv1.Dashboard {
	tiles := make([]*dbselectv1.Tile, len(d.Tiles))
	for i, t := range d.Tiles {
		tiles[i] = dbselectv1.Tile_builder{ChartId: proto.String(t.Chart), Size: tileSizes[t.Size].Enum()}.Build()
	}
	return dbselectv1.Dashboard_builder{
		Id:         proto.String(d.ID),
		Title:      proto.String(d.Title),
		Connection: proto.String(d.Connection),
		Tiles:      tiles,
		Refresh:    dashboardRefreshes[d.Refresh].Enum(),
		Saved:      proto.Bool(d.Saved),
		CreateTime: timestamppb.New(d.Created),
	}.Build()
}

func dashboardConfig(msg *dbselectv1.Dashboard) config.Dashboard {
	d := config.Dashboard{
		ID:         msg.GetId(),
		Title:      msg.GetTitle(),
		Connection: msg.GetConnection(),
		Refresh:    keyOf(dashboardRefreshes, msg.GetRefresh()),
	}
	for _, t := range msg.GetTiles() {
		d.Tiles = append(d.Tiles, config.Tile{Chart: t.GetChartId(), Size: keyOf(tileSizes, t.GetSize())})
	}
	return d
}

func errNoDashboard() *connect.Error {
	return connect.NewError(connect.CodeNotFound, "no such dashboard: it may have been deleted, or made before dbSelect last started and never saved")
}
