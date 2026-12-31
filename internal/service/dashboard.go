package service

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"strings"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/gen/dbselect/v1/dbselectv1connect"
	"github.com/MicahParks/dbselect/internal/chart"
	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/dashboardfile"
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
	return dbselectv1.ListDashboardsResponse_builder{Dashboards: out, FolderMissing: proto.Bool(s.charts.FolderMissing())}.Build(), nil
}

func (s *DashboardService) GetDashboard(_ context.Context, req *dbselectv1.GetDashboardRequest) (*dbselectv1.GetDashboardResponse, error) {
	d, ok := s.charts.GetDashboard(req.GetId())
	if !ok {
		return nil, errNoDashboard()
	}
	return dbselectv1.GetDashboardResponse_builder{Dashboard: dashboardProto(d)}.Build(), nil
}

func (s *DashboardService) CreateDashboard(ctx context.Context, req *dbselectv1.CreateDashboardRequest) (*dbselectv1.CreateDashboardResponse, error) {
	d, err := s.charts.CreateDashboard(dashboardConfig(req.GetDashboard()), req.GetDashboard().GetSaved(), placeOf(req.HasPlace(), req.GetPlace()))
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
	d, err := s.charts.UpdateDashboard(dashboardConfig(req.GetDashboard()), req.GetDashboard().GetSaved(), placeOf(req.HasPlace(), req.GetPlace()), req.GetDashboard().GetFile().GetRevision())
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
	err := s.charts.DeleteDashboard(req.GetId(), req.GetRevision())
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
		CreateTime: createTime(d.Created),
		File:       fileProto(d.File),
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

var tileStates = map[dbselectv1.TileState]dashboardfile.State{
	dbselectv1.TileState_TILE_STATE_UNSPECIFIED: dashboardfile.StateWaiting,
	dbselectv1.TileState_TILE_STATE_READ:        dashboardfile.StateRead,
	dbselectv1.TileState_TILE_STATE_FAILED:      dashboardfile.StateFailed,
	dbselectv1.TileState_TILE_STATE_GONE:        dashboardfile.StateGone,
}

// ExportDashboard writes the file from what the screen shows, so what it says is what the customer saw: it runs no
// statement, and reads neither the config file nor a database.
func (s *DashboardService) ExportDashboard(ctx context.Context, req *dbselectv1.ExportDashboardRequest) (*dbselectv1.ExportDashboardResponse, error) {
	d := dashboardfile.Dashboard{
		Title:             req.GetTitle(),
		Connection:        req.GetConnection(),
		IncludeConnection: req.GetIncludeConnection(),
		IncludeSQL:        req.GetIncludeSql(),
	}
	for _, t := range req.GetTiles() {
		d.Tiles = append(d.Tiles, exportTile(t))
	}
	var html strings.Builder
	err := dashboardfile.Write(&html, d)
	if errors.Is(err, dashboardfile.ErrInvalid) {
		return nil, connect.NewError(connect.CodeInvalidArgument, err.Error())
	}
	if err != nil {
		return nil, err
	}
	s.l.InfoContext(ctx, "dashboard exported",
		"tiles", len(d.Tiles),
		"connection", d.IncludeConnection,
		"sql", d.IncludeSQL,
		"bytes", html.Len(),
	)
	return dbselectv1.ExportDashboardResponse_builder{Html: proto.String(html.String())}.Build(), nil
}

func exportTile(msg *dbselectv1.ExportTile) dashboardfile.Tile {
	t := dashboardfile.Tile{
		Title:       msg.GetTitle(),
		Size:        cmp.Or(keyOf(tileSizes, msg.GetSize()), "small"),
		State:       tileStates[msg.GetState()],
		SQL:         msg.GetSql(),
		Light:       msg.GetLight(),
		Dark:        msg.GetDark(),
		Description: msg.GetDescription(),
		Notes:       msg.GetNotes(),
		RowCount:    msg.GetRowCount(),
	}
	if msg.HasTime() {
		t.Time = msg.GetTime().AsTime().Local()
	}
	for _, c := range msg.GetResult().GetColumns() {
		t.Columns = append(t.Columns, dashboardfile.Column{
			Name:   c.GetName(),
			Number: c.GetCategory() == dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER,
		})
	}
	for _, r := range msg.GetResult().GetRows() {
		row := make([]dashboardfile.Cell, len(r.GetCells()))
		for i, c := range r.GetCells() {
			switch {
			case c.GetAbsent():
				row[i].Unset = "absent"
			case c.GetIsNull():
				row[i].Unset = "NULL"
			default:
				row[i].Text = c.GetText()
			}
		}
		t.Rows = append(t.Rows, row)
	}
	return t
}
