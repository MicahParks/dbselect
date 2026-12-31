package config

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Dashboard is one saved connection's charts on one screen, in order.
type Dashboard struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	// Connection names the saved connection whose charts the tiles hold.
	Connection string `json:"connection"`
	// Refresh is one of DashboardRefreshes; empty is off.
	Refresh string    `json:"refresh,omitempty"`
	Tiles   []Tile    `json:"tiles,omitempty"`
	Created time.Time `json:"created,omitzero"`
}

// Tile is one chart on a dashboard.
type Tile struct {
	Chart string `json:"chart"`
	// Size is one of TileSizes; empty is one column by one row.
	Size string `json:"size,omitempty"`
}

// The values of a tile's size key.
const (
	TileWide  = "wide"
	TileTall  = "tall"
	TileLarge = "large"
)

var TileSizes = []string{TileWide, TileTall, TileLarge}

// DashboardRefreshes are the values of a dashboard's refresh key.
var DashboardRefreshes = []string{"30s", "1m", "5m", "15m", "1h"}

// Validate checks a dashboard against the saved connections and the charts it may hold, wherever the dashboard is
// kept. A dashboard it refuses is ErrInvalid.
func (d Dashboard) Validate(connections []Connection, charts []Chart) error {
	return Invalid(d.validate(connections, charts))
}

func (d Dashboard) validate(connections []Connection, charts []Chart) error {
	switch {
	case strings.TrimSpace(d.Title) == "":
		return errors.New("title is required")
	case !slices.ContainsFunc(connections, func(conn Connection) bool { return conn.Name == d.Connection }):
		return fmt.Errorf("connection %q is not a saved connection", d.Connection)
	}
	for i, tile := range d.Tiles {
		at := slices.IndexFunc(charts, func(c Chart) bool { return c.ID == tile.Chart })
		switch {
		case at < 0:
			return fmt.Errorf("tiles[%d]: chart %q is not a chart here", i, tile.Chart)
		case charts[at].Connection != d.Connection:
			return fmt.Errorf("tiles[%d]: chart %q is of the connection %q, not %q", i, charts[at].Title, charts[at].Connection, d.Connection)
		case slices.ContainsFunc(d.Tiles[:i], func(t Tile) bool { return t.Chart == tile.Chart }):
			return fmt.Errorf("tiles[%d]: chart %q is on the dashboard already", i, charts[at].Title)
		}
	}
	return d.ValidateLayout()
}

// ValidateLayout checks a dashboard's refresh and its tiles by themselves, whatever charts there are.
func (d Dashboard) ValidateLayout() error {
	if d.Refresh != "" && !slices.Contains(DashboardRefreshes, d.Refresh) {
		return fmt.Errorf("refresh %q is not one of %v", d.Refresh, DashboardRefreshes)
	}
	for i, tile := range d.Tiles {
		switch {
		case tile.Chart == "":
			return fmt.Errorf("tiles[%d]: chart is required", i)
		case tile.Size != "" && !slices.Contains(TileSizes, tile.Size):
			return fmt.Errorf("tiles[%d]: size %q is not one of %v", i, tile.Size, TileSizes)
		case slices.ContainsFunc(d.Tiles[:i], func(t Tile) bool { return t.Chart == tile.Chart }):
			return fmt.Errorf("tiles[%d]: chart %q is on the dashboard already", i, tile.Chart)
		}
	}
	return nil
}

// Untiled is the dashboard without a tile of the chart, its tiles a new slice.
func (d Dashboard) Untiled(chart string) Dashboard {
	d.Tiles = slices.DeleteFunc(slices.Clone(d.Tiles), func(t Tile) bool { return t.Chart == chart })
	return d
}

// Holds reports a tile of the chart.
func (d Dashboard) Holds(chart string) bool {
	return slices.ContainsFunc(d.Tiles, func(t Tile) bool { return t.Chart == chart })
}

// validateDashboards checks each saved dashboard, and that each has an id of its own: its tiles hold saved charts.
func validateDashboards(dashboards []Dashboard, connections []Connection, charts []Chart) error {
	seen := make(map[string]int, len(dashboards))
	for i, d := range dashboards {
		if d.ID == "" {
			return fmt.Errorf("dashboards[%d]: id is required", i)
		}
		if first, ok := seen[d.ID]; ok {
			return fmt.Errorf("dashboards[%d]: id %q is already used by dashboards[%d]", i, d.ID, first)
		}
		seen[d.ID] = i
		if err := d.validate(connections, charts); err != nil {
			return fmt.Errorf("dashboard %q: %w", d.Title, err)
		}
	}
	return nil
}
