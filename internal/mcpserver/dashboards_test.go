package mcpserver

import (
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/engine"
)

// drawn is the id of a new chart of people on the connection.
func drawn(t *testing.T, session *mcp.ClientSession, connection string) string {
	t.Helper()
	var made chartOut
	if text, failed := call(t, session, "create_chart", people(connection), &made); failed {
		t.Fatal(text)
	}
	return made.ID
}

// tiles is the charts as a tool takes them, each small.
func tiles(charts ...string) []map[string]any {
	out := make([]map[string]any, len(charts))
	for i, c := range charts {
		out[i] = map[string]any{"chart_id": c}
	}
	return out
}

func tileCharts(d config.Dashboard) []string {
	out := make([]string, len(d.Tiles))
	for i, tile := range d.Tiles {
		out[i] = tile.Chart
	}
	return out
}

func TestCreateDashboard(t *testing.T) {
	s := start(t, offered(t))
	session := s.client(t)
	a, b := drawn(t, session, "notes"), drawn(t, session, "notes")
	onLedger := drawn(t, session, "ledger")
	args := map[string]any{
		"connection": "notes",
		"title":      "Board",
		"refresh":    "5m",
		"tiles":      []map[string]any{{"chart_id": a, "size": "wide"}, {"chart_id": b}},
	}
	var made dashboardOut
	if text, failed := call(t, session, "create_dashboard", args, &made); failed {
		t.Fatal(text)
	}
	if len(made.ID) != 16 || made.Saved || made.Title != "Board" || made.Connection != "notes" || made.Refresh != "5m" {
		t.Errorf("dashboard = %+v", made)
	}
	if want := []tileOut{{ChartID: a, Title: "Scores", Size: "wide"}, {ChartID: b, Title: "Scores", Size: "small"}}; !slices.Equal(made.Tiles, want) {
		t.Errorf("tiles = %+v", made.Tiles)
	}
	if !strings.Contains(made.Where, `"Board" is ready in dbSelect`) || !strings.Contains(made.Where, "Dashboards") {
		t.Errorf("where = %q", made.Where)
	}
	kept, ok := s.charts.GetDashboard(made.ID)
	if !ok || kept.Saved || kept.Refresh != "5m" || !slices.Equal(kept.Tiles, []config.Tile{{Chart: a, Size: config.TileWide}, {Chart: b}}) {
		t.Errorf("the dashboard kept = %+v, %v", kept, ok)
	}
	if _, err := os.Stat(s.store.Path()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a tool wrote the config file: %v", err)
	}

	t.Run("small is kept as the file's default", func(t *testing.T) {
		var small dashboardOut
		if text, failed := call(t, session, "create_dashboard", with(args, "tiles", []map[string]any{{"chart_id": a, "size": "small"}}), &small); failed {
			t.Fatal(text)
		}
		if kept, _ := s.charts.GetDashboard(small.ID); kept.Tiles[0].Size != "" {
			t.Errorf("tiles = %+v", kept.Tiles)
		}
	})

	t.Run("an empty one, for create_chart to fill", func(t *testing.T) {
		var empty dashboardOut
		if text, failed := call(t, session, "create_dashboard", map[string]any{"connection": "notes", "title": "Empty"}, &empty); failed {
			t.Fatal(text)
		}
		if empty.Tiles == nil || len(empty.Tiles) != 0 || empty.Refresh != "" {
			t.Errorf("dashboard = %+v", empty)
		}
	})

	count := len(s.charts.ListDashboards())
	refused := map[string]struct {
		args map[string]any
		want string
	}{
		"a connection turned off":        {args: with(args, "connection", "private"), want: "list_connections"},
		"a connection that is not saved": {args: with(args, "connection", "nope"), want: "list_connections"},
		"a size that is not one":         {args: with(args, "tiles", []map[string]any{{"chart_id": a, "size": "huge"}}), want: `size "huge" is not small, wide, tall, or large`},
		"a refresh that is not one":      {args: with(args, "refresh", "2m"), want: `refresh "2m" is not one of`},
		"a chart of another connection":  {args: with(args, "tiles", tiles(a, onLedger)), want: `is of the connection "ledger", not "notes"`},
		"a chart that is not there":      {args: with(args, "tiles", tiles("nope")), want: `chart "nope" is not a chart here`},
		"a chart twice":                  {args: with(args, "tiles", tiles(a, b, a)), want: "is on the dashboard already"},
		"a title of nothing but spaces":  {args: with(args, "title", "  "), want: "title is required"},
	}
	for name, tt := range refused {
		t.Run(name, func(t *testing.T) {
			text, failed := call(t, session, "create_dashboard", tt.args, nil)
			if !failed || !strings.Contains(text, tt.want) {
				t.Errorf("failed = %v, want %q: %s", failed, tt.want, text)
			}
		})
	}
	if got := len(s.charts.ListDashboards()); got != count {
		t.Errorf("%d dashboards after the refused ones, want %d", got, count)
	}
}

func TestUpdateDashboard(t *testing.T) {
	s := start(t, offered(t))
	session := s.client(t)
	a, b := drawn(t, session, "notes"), drawn(t, session, "notes")
	var made dashboardOut
	if text, failed := call(t, session, "create_dashboard", map[string]any{"connection": "notes", "title": "Board", "tiles": tiles(a)}, &made); failed {
		t.Fatal(text)
	}
	created, _ := s.charts.GetDashboard(made.ID)
	args := map[string]any{
		"id":         made.ID,
		"connection": "notes",
		"title":      "Renamed",
		"refresh":    "1h",
		"tiles":      []map[string]any{{"chart_id": b, "size": "large"}, {"chart_id": a}},
	}

	var changed dashboardOut
	if text, failed := call(t, session, "update_dashboard", args, &changed); failed {
		t.Fatal(text)
	}
	if changed.ID != made.ID || changed.Title != "Renamed" || changed.Refresh != "1h" || !strings.Contains(changed.Where, `"Renamed"`) {
		t.Errorf("changed = %+v", changed)
	}
	if want := []tileOut{{ChartID: b, Title: "Scores", Size: "large"}, {ChartID: a, Title: "Scores", Size: "small"}}; !slices.Equal(changed.Tiles, want) {
		t.Errorf("tiles = %+v", changed.Tiles)
	}
	if kept, _ := s.charts.GetDashboard(made.ID); kept.Saved || !kept.Created.Equal(created.Created) || len(s.charts.ListDashboards()) != 1 {
		t.Errorf("the dashboard kept = %+v", kept)
	}

	t.Run("a dashboard the rules refuse is left as it was", func(t *testing.T) {
		text, failed := call(t, session, "update_dashboard", with(args, "tiles", tiles("nope")), nil)
		if !failed || !strings.Contains(text, `chart "nope" is not a chart here`) {
			t.Errorf("failed = %v: %s", failed, text)
		}
		if kept, _ := s.charts.GetDashboard(made.ID); kept.Title != "Renamed" || !slices.Equal(tileCharts(kept.Dashboard), []string{b, a}) {
			t.Errorf("the dashboard kept = %+v", kept)
		}
	})

	t.Run("a dashboard that is not there", func(t *testing.T) {
		text, failed := call(t, session, "update_dashboard", with(args, "id", "nope"), nil)
		if !failed || !strings.Contains(text, "list_dashboards") {
			t.Errorf("failed = %v: %s", failed, text)
		}
	})

	t.Run("a dashboard moved to a connection turned off", func(t *testing.T) {
		text, failed := call(t, session, "update_dashboard", with(with(args, "connection", "private"), "tiles", tiles()), nil)
		if !failed || !strings.Contains(text, "list_connections") {
			t.Errorf("failed = %v: %s", failed, text)
		}
		if kept, _ := s.charts.GetDashboard(made.ID); kept.Connection != "notes" {
			t.Errorf("the dashboard kept = %+v", kept)
		}
	})

	t.Run("a dashboard of a connection since turned off", func(t *testing.T) {
		var other dashboardOut
		if text, failed := call(t, session, "create_dashboard", map[string]any{"connection": "ledger", "title": "Ledger's"}, &other); failed {
			t.Fatal(text)
		}
		_, err := s.store.Update(func(c *config.Config) error {
			c.Connections[1].MCP = ""
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		text, failed := call(t, session, "update_dashboard", map[string]any{"id": other.ID, "connection": "notes", "title": "Taken"}, nil)
		if !failed || !strings.Contains(text, "list_dashboards") {
			t.Errorf("failed = %v: %s", failed, text)
		}
		if kept, _ := s.charts.GetDashboard(other.ID); kept.Connection != "ledger" || kept.Title != "Ledger's" {
			t.Errorf("the dashboard kept = %+v", kept)
		}
	})

	// Its owner saved it from a screen: the MCP server never writes the config file.
	t.Run("a dashboard its owner saved", func(t *testing.T) {
		kept, _ := s.charts.GetDashboard(made.ID)
		if _, err := s.charts.UpdateDashboard(kept.Dashboard, true, nil, ""); err != nil {
			t.Fatal(err)
		}
		before, err := os.ReadFile(s.store.Path())
		if err != nil {
			t.Fatal(err)
		}
		text, failed := call(t, session, "update_dashboard", with(args, "title", "Mine now"), nil)
		if !failed || !strings.Contains(text, "theirs to change") {
			t.Errorf("failed = %v: %s", failed, text)
		}
		if after, _ := os.ReadFile(s.store.Path()); string(after) != string(before) {
			t.Errorf("a tool changed the config file:\n%s", after)
		}
	})
}

func TestListDashboards(t *testing.T) {
	s := start(t, offered(t))
	session := s.client(t)
	a := drawn(t, session, "notes")
	for _, connection := range []string{"notes", "ledger"} {
		chart := a
		if connection == "ledger" {
			chart = drawn(t, session, "ledger")
		}
		if text, failed := call(t, session, "create_dashboard", map[string]any{"connection": connection, "title": "Board", "tiles": tiles(chart)}, nil); failed {
			t.Fatal(text)
		}
	}
	// One its owner saved on a connection turned on, and one on a connection that is not.
	for _, connection := range []string{"notes", "private"} {
		if _, err := s.charts.CreateDashboard(config.Dashboard{Title: "Saved on " + connection, Connection: connection}, true, nil); err != nil {
			t.Fatal(err)
		}
	}
	list := func(args map[string]any) (string, []dashboardOut) {
		t.Helper()
		var out listDashboardsOut
		if text, failed := call(t, session, "list_dashboards", args, &out); failed {
			t.Fatal(text)
		}
		titles := make([]string, len(out.Dashboards))
		for i, d := range out.Dashboards {
			titles[i] = d.Connection + "/" + d.Title
			if d.Saved {
				titles[i] += "*"
			}
			if d.Where != "" {
				t.Errorf("dashboard = %+v", d)
			}
		}
		return strings.Join(titles, " "), out.Dashboards
	}
	got, dashboards := list(nil)
	if got != "ledger/Board notes/Board notes/Saved on notes*" {
		t.Errorf("dashboards = %s", got)
	}
	for _, d := range dashboards {
		if d.Connection == "notes" && !d.Saved && !slices.Equal(d.Tiles, []tileOut{{ChartID: a, Title: "Scores", Size: "small"}}) {
			t.Errorf("tiles = %+v", d.Tiles)
		}
	}
	if got, _ := list(map[string]any{"connection": "ledger"}); got != "ledger/Board" {
		t.Errorf("ledger's dashboards = %s", got)
	}
	if text, failed := call(t, session, "list_dashboards", map[string]any{"connection": "private"}, nil); !failed || !strings.Contains(text, "list_connections") || strings.Contains(text, "Saved on private") {
		t.Errorf("failed = %v: %s", failed, text)
	}
}

// create_chart's dashboard_id adds the chart to an unsaved dashboard of its connection. A dashboard it may not
// add to is refused before the statement runs, so nothing is made and the database is not asked.
func TestCreateChartOnADashboard(t *testing.T) {
	rec := &recorder{}
	s := startWith(t, offered(t), engine.Drivers{dbselectv1.Engine_ENGINE_SQLITE: rec})
	session := s.client(t)
	var on dashboardOut
	if text, failed := call(t, session, "create_dashboard", map[string]any{"connection": "notes", "title": "Board"}, &on); failed {
		t.Fatal(text)
	}
	var first, second chartOut
	if text, failed := call(t, session, "create_chart", with(people("notes"), "dashboard_id", on.ID), &first); failed {
		t.Fatal(text)
	}
	if first.Saved || first.RowCount != 2 || !strings.Contains(first.Where, `on the dashboard "Board" under Dashboards`) || !strings.Contains(first.Where, "under Charts") {
		t.Errorf("chart = %+v", first)
	}
	if text, failed := call(t, session, "create_chart", with(with(people("notes"), "title", "Second"), "dashboard_id", on.ID), &second); failed {
		t.Fatal(text)
	}
	kept, _ := s.charts.GetDashboard(on.ID)
	if !slices.Equal(kept.Tiles, []config.Tile{{Chart: first.ID}, {Chart: second.ID}}) {
		t.Errorf("tiles = %+v", kept.Tiles)
	}

	saved, err := s.charts.CreateDashboard(config.Dashboard{Title: "Saved", Connection: "notes"}, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	var onLedger dashboardOut
	if text, failed := call(t, session, "create_dashboard", map[string]any{"connection": "ledger", "title": "Ledger's"}, &onLedger); failed {
		t.Fatal(text)
	}
	private, err := s.charts.CreateDashboard(config.Dashboard{Title: "Private", Connection: "private"}, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	refused := map[string]struct {
		dashboard string
		want      string
	}{
		"a dashboard that is not there":          {dashboard: "nope", want: "list_dashboards"},
		"a dashboard its owner saved":            {dashboard: saved.ID, want: `"Saved" was saved by dbSelect's owner and is theirs to change`},
		"another connection's dashboard":         {dashboard: onLedger.ID, want: `the dashboard "Ledger's" holds the charts of "ledger", not "notes"`},
		"a dashboard of a connection turned off": {dashboard: private.ID, want: "list_dashboards"},
	}
	for name, tt := range refused {
		t.Run(name, func(t *testing.T) {
			rec.mu.Lock()
			rec.calls = nil
			rec.mu.Unlock()
			charts := len(s.charts.List())
			text, failed := call(t, session, "create_chart", with(people("notes"), "dashboard_id", tt.dashboard), nil)
			if !failed || !strings.Contains(text, tt.want) || strings.Contains(text, "private") {
				t.Errorf("failed = %v, want %q: %s", failed, tt.want, text)
			}
			if got := len(s.charts.List()); got != charts {
				t.Errorf("%d charts, want %d", got, charts)
			}
			rec.mu.Lock()
			defer rec.mu.Unlock()
			if len(rec.calls) != 0 {
				t.Errorf("the statement ran: %+v", rec.calls)
			}
		})
	}
	for _, id := range []string{saved.ID, onLedger.ID, private.ID} {
		if d, _ := s.charts.GetDashboard(id); len(d.Tiles) != 0 {
			t.Errorf("%s holds %+v", d.Title, d.Tiles)
		}
	}

	t.Run("a chart the result refuses leaves the dashboard as it was", func(t *testing.T) {
		text, failed := call(t, session, "create_chart", with(with(people("notes"), "x", "nmae"), "dashboard_id", on.ID), nil)
		if !failed || !strings.Contains(text, `no column "nmae"`) {
			t.Errorf("failed = %v: %s", failed, text)
		}
		if kept, _ := s.charts.GetDashboard(on.ID); len(kept.Tiles) != 2 {
			t.Errorf("tiles = %+v", kept.Tiles)
		}
	})
}
