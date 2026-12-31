package mcpserver

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/MicahParks/dbselect/internal/chart"
	"github.com/MicahParks/dbselect/internal/config"
)

// tileSmall is the tool's word for a tile's default size, which the config file leaves out.
const tileSmall = "small"

func (s *Server) addDashboardTools(server *mcp.Server) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "create_dashboard",
		Title:       "Make a dashboard",
		Description: "Gather charts of one connection on one screen in dbSelect: a dashboard, which appears for its owner, who keeps or discards it. Each tile is a chart made with create_chart, in order, four columns across: small (one column), wide (two columns), tall (two rows), or large (two by two). A dashboard can run its charts again on its own while it is shown. create_chart's dashboard_id adds a new chart to the end of one. Returns the dashboard's id and where its owner finds it in dbSelect. To change a dashboard, use update_dashboard.",
		Annotations: &mcp.ToolAnnotations{Title: "Make a dashboard", DestructiveHint: new(false), OpenWorldHint: new(false)},
	}, s.createDashboard)
	mcp.AddTool(server, &mcp.Tool{
		Name:        "update_dashboard",
		Title:       "Change a dashboard",
		Description: "Replace a dashboard made with create_dashboard, by its id: its title, its tiles in order and their sizes, and how often it refreshes. Takes all that create_dashboard takes. A dashboard its owner saved is theirs: it cannot be changed here, and create_dashboard makes another.",
		Annotations: &mcp.ToolAnnotations{Title: "Change a dashboard", DestructiveHint: new(false), IdempotentHint: true, OpenWorldHint: new(false)},
	}, s.updateDashboard)
	mcp.AddTool(server, &mcp.Tool{
		Name:        "list_dashboards",
		Title:       "List dashboards",
		Description: "List the dashboards dbSelect holds for the connections turned on for AI access: each one's id, title, connection, tiles, and whether its owner saved it.",
		Annotations: reads("List dashboards"),
	}, s.listDashboards)
}

type dashboardIn struct {
	Connection string   `json:"connection" jsonschema:"a connection's name, from list_connections: every chart on the dashboard is of it"`
	Title      string   `json:"title" jsonschema:"what the dashboard shows, as its owner will see it listed"`
	Tiles      []tileIn `json:"tiles,omitempty" jsonschema:"the charts, in order, each once; left out, the dashboard starts empty and create_chart's dashboard_id fills it"`
	Refresh    string   `json:"refresh,omitempty" jsonschema:"30s, 1m, 5m, 15m, or 1h: how often the dashboard runs its charts again while it is shown; left out, only when its owner asks"`
}

type tileIn struct {
	ChartID string `json:"chart_id" jsonschema:"a chart's id, from create_chart or list_charts, of the dashboard's connection"`
	Size    string `json:"size,omitempty" jsonschema:"small (one column, the default), wide (two columns), tall (two rows), or large (two columns by two rows)"`
}

func (in dashboardIn) dashboard() (config.Dashboard, error) {
	d := config.Dashboard{Title: strings.TrimSpace(in.Title), Connection: in.Connection, Refresh: in.Refresh}
	for _, t := range in.Tiles {
		size := t.Size
		switch {
		case size == tileSmall:
			size = ""
		case size != "" && !slices.Contains(config.TileSizes, size):
			return config.Dashboard{}, fmt.Errorf("size %q is not small, wide, tall, or large", t.Size)
		}
		d.Tiles = append(d.Tiles, config.Tile{Chart: t.ChartID, Size: size})
	}
	return d, nil
}

type updateDashboardIn struct {
	ID string `json:"id" jsonschema:"the dashboard's id, as create_dashboard or list_dashboards gave it"`
	dashboardIn
}

type dashboardOut struct {
	ID          string    `json:"id"`
	Title       string    `json:"title"`
	Connection  string    `json:"connection"`
	Connections []string  `json:"connections,omitempty" jsonschema:"every connection a dashboard of dbSelect's folder of files is for"`
	Saved       bool      `json:"saved" jsonschema:"whether dbSelect's owner saved the dashboard; one not saved lasts until dbSelect stops"`
	Refresh     string    `json:"refresh,omitempty"`
	Tiles       []tileOut `json:"tiles"`
	Where       string    `json:"where,omitempty" jsonschema:"where the dashboard is in dbSelect: tell the user, so they go and look at it"`
}

type tileOut struct {
	ChartID string `json:"chart_id"`
	Title   string `json:"title"`
	Size    string `json:"size"`
}

func (s *Server) createDashboard(_ context.Context, _ *mcp.CallToolRequest, in dashboardIn) (*mcp.CallToolResult, dashboardOut, error) {
	if !s.offered(in.Connection) {
		return nil, dashboardOut{}, notOffered(in.Connection)
	}
	d, err := in.dashboard()
	if err != nil {
		return nil, dashboardOut{}, err
	}
	made, err := s.charts.CreateDashboard(d, false, nil)
	if err != nil {
		return nil, dashboardOut{}, err
	}
	return nil, s.dashboardOf(made, true), nil
}

func (s *Server) updateDashboard(_ context.Context, _ *mcp.CallToolRequest, in updateDashboardIn) (*mcp.CallToolResult, dashboardOut, error) {
	if !s.offered(in.Connection) {
		return nil, dashboardOut{}, notOffered(in.Connection)
	}
	old, err := s.unsavedDashboard(in.ID)
	if err != nil {
		return nil, dashboardOut{}, err
	}
	d, err := in.dashboard()
	if err != nil {
		return nil, dashboardOut{}, err
	}
	d.ID = old.ID
	kept, err := s.charts.UpdateDashboard(d, false, nil, "")
	if err != nil {
		return nil, dashboardOut{}, err
	}
	return nil, s.dashboardOf(kept, true), nil
}

type listDashboardsIn struct {
	Connection string `json:"connection,omitempty" jsonschema:"only this connection's dashboards; every connection turned on when left out"`
}

type listDashboardsOut struct {
	Dashboards []dashboardOut `json:"dashboards"`
}

func (s *Server) listDashboards(_ context.Context, _ *mcp.CallToolRequest, in listDashboardsIn) (*mcp.CallToolResult, listDashboardsOut, error) {
	out := listDashboardsOut{Dashboards: []dashboardOut{}}
	if in.Connection != "" && !s.offered(in.Connection) {
		return nil, out, notOffered(in.Connection)
	}
	for _, d := range s.charts.ListDashboards() {
		if d.File != nil {
			if on := s.offeredOf(*d.File, in.Connection); len(on) > 0 {
				d.Connection = on[0]
				listed := s.dashboardOf(d, false)
				listed.Connections = on
				out.Dashboards = append(out.Dashboards, listed)
			}
			continue
		}
		if s.offered(d.Connection) && (in.Connection == "" || d.Connection == in.Connection) {
			out.Dashboards = append(out.Dashboards, s.dashboardOf(d, false))
		}
	}
	return nil, out, nil
}

// unsavedDashboard is a dashboard a tool may change: one of a connection turned on, which its owner has not saved.
func (s *Server) unsavedDashboard(id string) (chart.Dashboard, error) {
	d, ok := s.charts.GetDashboard(id)
	if !ok || d.File == nil && !s.offered(d.Connection) || d.File != nil && len(s.offeredOf(*d.File, "")) == 0 {
		return chart.Dashboard{}, fmt.Errorf("no dashboard has the id %q: list_dashboards names the ones there are", id)
	}
	if d.Saved {
		return chart.Dashboard{}, fmt.Errorf("%q was saved by dbSelect's owner and is theirs to change: create_dashboard makes another", d.Title)
	}
	return d, nil
}

// dashboardOf is a dashboard as a tool returns it, saying where it is when the tool made or changed it.
func (s *Server) dashboardOf(d chart.Dashboard, where bool) dashboardOut {
	out := dashboardOut{ID: d.ID, Title: d.Title, Connection: d.Connection, Saved: d.Saved, Refresh: d.Refresh, Tiles: []tileOut{}}
	for _, t := range d.Tiles {
		size := t.Size
		if size == "" {
			size = tileSmall
		}
		// A file's tiles can name a chart of a connection that is not turned on.
		c, ok := s.charts.Get(t.Chart)
		if !ok || !s.offers(c) {
			c.Title = ""
		}
		out.Tiles = append(out.Tiles, tileOut{ChartID: t.Chart, Title: c.Title, Size: size})
	}
	if where {
		out.Where = fmt.Sprintf("%q is ready in dbSelect: find it under Dashboards in the sidebar's Saved view, where you can keep it or discard it.", d.Title)
	}
	return out
}
