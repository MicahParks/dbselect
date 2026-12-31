package server

import (
	"bytes"
	"image"
	"image/png"
	"slices"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// board is a dashboard of a saved connection holding the charts, each a small tile.
func board(title, connection string, saved bool, charts ...string) *dbselectv1.Dashboard {
	tiles := make([]*dbselectv1.Tile, len(charts))
	for i, c := range charts {
		tiles[i] = dbselectv1.Tile_builder{ChartId: proto.String(c)}.Build()
	}
	return dbselectv1.Dashboard_builder{
		Title:      proto.String(title),
		Connection: proto.String(connection),
		Tiles:      tiles,
		Saved:      proto.Bool(saved),
	}.Build()
}

func tileCharts(d *dbselectv1.Dashboard) []string {
	out := make([]string, len(d.GetTiles()))
	for i, tile := range d.GetTiles() {
		out[i] = tile.GetChartId()
	}
	return out
}

func (b *browser) dashboardTitles(t *testing.T) string {
	t.Helper()
	resp, err := b.dashboards.ListDashboards(t.Context(), &dbselectv1.ListDashboardsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, len(resp.GetDashboards()))
	for i, d := range resp.GetDashboards() {
		out[i] = d.GetConnection() + "/" + d.GetTitle()
		if d.GetSaved() {
			out[i] += "*"
		}
	}
	return strings.Join(out, " ")
}

func (b *browser) dashboard(t *testing.T, id string) *dbselectv1.Dashboard {
	t.Helper()
	resp, err := b.dashboards.GetDashboard(t.Context(), dbselectv1.GetDashboardRequest_builder{Id: proto.String(id)}.Build())
	if err != nil {
		t.Fatal(err)
	}
	return resp.GetDashboard()
}

func (b *browser) makeChart(t *testing.T, c *dbselectv1.Chart) *dbselectv1.Chart {
	t.Helper()
	resp, err := b.charts.CreateChart(t.Context(), dbselectv1.CreateChartRequest_builder{Chart: c}.Build())
	if err != nil {
		t.Fatal(err)
	}
	return resp.GetChart()
}

func (b *browser) makeDashboard(t *testing.T, d *dbselectv1.Dashboard) *dbselectv1.Dashboard {
	t.Helper()
	resp, err := b.dashboards.CreateDashboard(t.Context(), dbselectv1.CreateDashboardRequest_builder{Dashboard: d}.Build())
	if err != nil {
		t.Fatal(err)
	}
	return resp.GetDashboard()
}

func (b *browser) savedChart(t *testing.T, id string) bool {
	t.Helper()
	resp, err := b.charts.GetChart(t.Context(), dbselectv1.GetChartRequest_builder{Id: proto.String(id)}.Build())
	if err != nil {
		t.Fatal(err)
	}
	return resp.GetChart().GetSaved()
}

func TestDashboards(t *testing.T) {
	s, b, _ := seeded(t)
	create := func(d *dbselectv1.Dashboard) (*dbselectv1.Dashboard, error) {
		resp, err := b.dashboards.CreateDashboard(t.Context(), dbselectv1.CreateDashboardRequest_builder{Dashboard: d}.Build())
		return resp.GetDashboard(), err
	}
	update := func(d *dbselectv1.Dashboard) (*dbselectv1.Dashboard, error) {
		resp, err := b.dashboards.UpdateDashboard(t.Context(), dbselectv1.UpdateDashboardRequest_builder{Dashboard: d}.Build())
		return resp.GetDashboard(), err
	}
	kept := b.makeChart(t, scores("notes", true))
	locked := b.makeChart(t, scores("notes-locked", true))
	draft := scores("notes", false)
	draft.SetTitle("Draft")
	unsaved := b.makeChart(t, draft)

	d := board("Board", "notes", false, kept.GetId(), unsaved.GetId())
	d.GetTiles()[1].SetSize(dbselectv1.TileSize_TILE_SIZE_WIDE)
	d.SetRefresh(dbselectv1.DashboardRefresh_DASHBOARD_REFRESH_FIVE_MINUTES)
	made, err := create(d)
	if err != nil {
		t.Fatal(err)
	}
	if made.GetId() == "" || made.GetSaved() || !made.HasCreateTime() || made.GetRefresh() != dbselectv1.DashboardRefresh_DASHBOARD_REFRESH_FIVE_MINUTES ||
		!slices.Equal(tileCharts(made), []string{kept.GetId(), unsaved.GetId()}) ||
		made.GetTiles()[0].GetSize() != dbselectv1.TileSize_TILE_SIZE_UNSPECIFIED || made.GetTiles()[1].GetSize() != dbselectv1.TileSize_TILE_SIZE_WIDE {
		t.Errorf("created = %v", made)
	}
	if f := s.file(t); strings.Contains(f, "dashboards") || strings.Contains(f, "Draft") {
		t.Errorf("an unsaved dashboard is in the config file:\n%s", f)
	}
	if got := b.dashboardTitles(t); got != "notes/Board" {
		t.Errorf("dashboards = %s", got)
	}
	if got := b.dashboard(t, made.GetId()); !proto.Equal(got, made) {
		t.Errorf("GetDashboard = %v, want %v", got, made)
	}

	nope := board("Nope", "notes", false)
	nope.SetId("nope")
	refused := map[string]struct {
		call func() error
		want connect.Code
	}{
		"a dashboard of a connection that is not saved": {call: func() error { _, err := create(board("Gone", "gone", false)); return err }, want: connect.CodeInvalidArgument},
		"a tile of a chart that is not there":           {call: func() error { _, err := create(board("Gone", "notes", true, "nope")); return err }, want: connect.CodeInvalidArgument},
		"a tile of another connection's chart":          {call: func() error { _, err := create(board("Mixed", "notes", false, locked.GetId())); return err }, want: connect.CodeInvalidArgument},
		"a chart twice":                                 {call: func() error { _, err := create(board("Twice", "notes", false, kept.GetId(), kept.GetId())); return err }, want: connect.CodeInvalidArgument},
		"a title of nothing but spaces":                 {call: func() error { _, err := create(board(" ", "notes", true)); return err }, want: connect.CodeInvalidArgument},
		"a saved dashboard the rules refuse": {call: func() error {
			_, err := create(board("Mixed", "notes", true, unsaved.GetId(), locked.GetId()))
			return err
		}, want: connect.CodeInvalidArgument},
		"an update of a dashboard that is not there": {call: func() error { _, err := update(nope); return err }, want: connect.CodeNotFound},
		"a dashboard that is not there": {call: func() error {
			_, err := b.dashboards.GetDashboard(t.Context(), dbselectv1.GetDashboardRequest_builder{Id: proto.String("nope")}.Build())
			return err
		}, want: connect.CodeNotFound},
		"a delete of a dashboard that is not there": {call: func() error {
			_, err := b.dashboards.DeleteDashboard(t.Context(), dbselectv1.DeleteDashboardRequest_builder{Id: proto.String("nope")}.Build())
			return err
		}, want: connect.CodeNotFound},
	}
	for name, tt := range refused {
		t.Run(name, func(t *testing.T) {
			wantCode(t, tt.call(), tt.want)
		})
	}
	if got := b.dashboardTitles(t); got != "notes/Board" {
		t.Fatalf("a refused call changed the dashboards: %s", got)
	}
	if got := b.chartTitles(t); got != "notes/Draft notes/Scores* notes-locked/Scores*" {
		t.Fatalf("a refused call changed the charts: %s", got)
	}

	t.Run("an unsaved dashboard is saved by an update, with its unsaved chart", func(t *testing.T) {
		made.SetSaved(true)
		made.SetTitle("Kept board")
		got, err := update(made)
		if err != nil || !got.GetSaved() || got.GetId() != made.GetId() || got.GetCreateTime().AsTime() != made.GetCreateTime().AsTime() {
			t.Fatalf("update = %v, %v", got, err)
		}
		f := s.file(t)
		for _, want := range []string{`"dashboards"`, `"title": "Kept board"`, `"size": "wide"`, `"refresh": "5m"`, `"title": "Draft"`, `"chart": "` + unsaved.GetId() + `"`} {
			if !strings.Contains(f, want) {
				t.Errorf("the config file lacks %s:\n%s", want, f)
			}
		}
		if got := b.chartTitles(t); got != "notes/Scores* notes-locked/Scores* notes/Draft*" {
			t.Errorf("charts = %s", got)
		}
		if got := b.dashboardTitles(t); got != "notes/Kept board*" {
			t.Errorf("dashboards = %s", got)
		}
	})

	t.Run("a saved dashboard is never unsaved", func(t *testing.T) {
		before := s.file(t)
		unsaving := proto.CloneOf(made)
		unsaving.SetSaved(false)
		_, err := update(unsaving)
		wantCode(t, err, connect.CodeInvalidArgument)
		if after := s.file(t); after != before {
			t.Errorf("a refused unsave changed the config file:\n%s", after)
		}
	})

	t.Run("a saved dashboard saves the unsaved chart it is given", func(t *testing.T) {
		later := scores("notes", false)
		later.SetTitle("Later")
		laterID := b.makeChart(t, later).GetId()
		more := proto.CloneOf(made)
		more.SetTiles(append(more.GetTiles(), dbselectv1.Tile_builder{ChartId: proto.String(laterID), Size: dbselectv1.TileSize_TILE_SIZE_LARGE.Enum()}.Build()))
		if _, err := update(more); err != nil {
			t.Fatal(err)
		}
		if f := s.file(t); !strings.Contains(f, `"title": "Later"`) || !strings.Contains(f, `"size": "large"`) {
			t.Errorf("the config file:\n%s", f)
		}
		if !b.savedChart(t, laterID) {
			t.Error("the chart was not saved with the dashboard")
		}
		made = b.dashboard(t, made.GetId())
	})

	t.Run("a dashboard made saved saves its unsaved chart", func(t *testing.T) {
		fresh := scores("notes", false)
		fresh.SetTitle("Fresh")
		freshID := b.makeChart(t, fresh).GetId()
		second, err := create(board("Second", "notes", true, freshID))
		if err != nil || !second.GetSaved() {
			t.Fatalf("create = %v, %v", second, err)
		}
		if !b.savedChart(t, freshID) || !strings.Contains(s.file(t), `"title": "Second"`) {
			t.Errorf("the config file:\n%s", s.file(t))
		}
	})

	t.Run("deleting a chart drops its tiles from every dashboard", func(t *testing.T) {
		scratch := b.makeDashboard(t, board("Scratch", "notes", false, kept.GetId(), unsaved.GetId()))
		if _, err := b.charts.DeleteChart(t.Context(), dbselectv1.DeleteChartRequest_builder{Id: proto.String(kept.GetId())}.Build()); err != nil {
			t.Fatal(err)
		}
		if got := tileCharts(b.dashboard(t, made.GetId())); slices.Contains(got, kept.GetId()) || len(got) != len(made.GetTiles())-1 {
			t.Errorf("the saved dashboard holds %v", got)
		}
		if got := tileCharts(b.dashboard(t, scratch.GetId())); !slices.Equal(got, []string{unsaved.GetId()}) {
			t.Errorf("the unsaved dashboard holds %v", got)
		}
		if f := s.file(t); strings.Contains(f, kept.GetId()) {
			t.Errorf("the config file still names the chart:\n%s", f)
		}
	})

	t.Run("a delete takes a dashboard and never its charts", func(t *testing.T) {
		charts := b.chartTitles(t)
		for _, d := range []string{made.GetId(), b.makeDashboard(t, board("Scratch", "notes", false, unsaved.GetId())).GetId()} {
			if _, err := b.dashboards.DeleteDashboard(t.Context(), dbselectv1.DeleteDashboardRequest_builder{Id: proto.String(d)}.Build()); err != nil {
				t.Fatal(err)
			}
		}
		if got := b.dashboardTitles(t); got != "notes/Scratch notes/Second*" {
			t.Errorf("dashboards = %s", got)
		}
		if got := b.chartTitles(t); got != charts {
			t.Errorf("charts = %s, want %s", got, charts)
		}
		if strings.Contains(s.file(t), "Kept board") {
			t.Errorf("the config file:\n%s", s.file(t))
		}
	})
}

func TestDashboardsFollowTheirConnection(t *testing.T) {
	s, b, _ := seeded(t)
	kept := b.makeChart(t, scores("notes", true))
	saved := b.makeDashboard(t, board("Saved", "notes", true, kept.GetId()))
	b.makeDashboard(t, board("Unsaved", "notes", false, kept.GetId()))
	b.makeDashboard(t, board("Other", "notes-locked", true))

	renamed := savedFile("journal", s.store.Config().Connections[0].File)
	if _, err := b.configs.UpdateSavedConnection(t.Context(), dbselectv1.UpdateSavedConnectionRequest_builder{Name: proto.String("notes"), Connection: renamed}.Build()); err != nil {
		t.Fatal(err)
	}
	if got := b.dashboardTitles(t); got != "journal/Unsaved journal/Saved* notes-locked/Other*" {
		t.Errorf("after the rename: %s", got)
	}
	if got := tileCharts(b.dashboard(t, saved.GetId())); !slices.Equal(got, []string{kept.GetId()}) {
		t.Errorf("after the rename the dashboard holds %v", got)
	}
	if f := s.file(t); strings.Contains(f, `"connection": "notes"`) {
		t.Errorf("the config file still names the old connection:\n%s", f)
	}

	if _, err := b.configs.DeleteSavedConnection(t.Context(), dbselectv1.DeleteSavedConnectionRequest_builder{Name: proto.String("journal")}.Build()); err != nil {
		t.Fatal(err)
	}
	if got := b.dashboardTitles(t); got != "notes-locked/Other*" {
		t.Errorf("after the delete: %s", got)
	}
	if f := s.file(t); strings.Contains(f, `"title": "Saved"`) {
		t.Errorf("the config file still holds the connection's dashboard:\n%s", f)
	}
}

func TestDashboardsInAnExportAndAnImport(t *testing.T) {
	file := newFile(t)
	source := start(t, sqliteConfig(file)).browser(t)
	target := start(t, sqliteConfig(file)).browser(t)
	var notesChart string
	for _, connection := range []string{"notes", "notes-locked"} {
		c := source.makeChart(t, scores(connection, true))
		source.makeDashboard(t, board("Board of "+connection, connection, true, c.GetId()))
		if connection == "notes" {
			notesChart = c.GetId()
		}
	}
	source.makeDashboard(t, board("Unsaved board", "notes", false, notesChart))
	export := func(req *dbselectv1.ExportConfigRequest) string {
		t.Helper()
		resp, err := source.configs.ExportConfig(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		return resp.GetJson()
	}
	importing := func(json string, charts bool) {
		t.Helper()
		if _, err := target.configs.ImportConfig(t.Context(), dbselectv1.ImportConfigRequest_builder{Json: proto.String(json), Connections: []string{"notes"}, Charts: proto.Bool(charts)}.Build()); err != nil {
			t.Fatal(err)
		}
	}
	if plain := export(dbselectv1.ExportConfigRequest_builder{Connections: []string{"notes"}}.Build()); strings.Contains(plain, "dashboards") {
		t.Errorf("an export without charts:\n%s", plain)
	}
	// One connection's dashboards, and only the saved one of them.
	whole := export(dbselectv1.ExportConfigRequest_builder{Connections: []string{"notes"}, Charts: proto.Bool(true)}.Build())
	if strings.Count(whole, `"title": "Board of notes"`) != 1 || strings.Contains(whole, "Board of notes-locked") || strings.Contains(whole, "Unsaved board") {
		t.Fatalf("an export with charts:\n%s", whole)
	}

	both := export(dbselectv1.ExportConfigRequest_builder{Connections: []string{"notes", "notes-locked"}, Charts: proto.Bool(true)}.Build())
	for json, want := range map[string]uint32{whole: 1, both: 2} {
		preview, err := target.configs.PreviewImport(t.Context(), dbselectv1.PreviewImportRequest_builder{Json: proto.String(json)}.Build())
		if err != nil || preview.GetDashboardCount() != want || preview.GetChartCount() != want {
			t.Errorf("preview = %v, %v; want %d dashboards", preview, err, want)
		}
	}

	importing(whole, false)
	if got := target.dashboardTitles(t); got != "" {
		t.Errorf("dashboards that were not chosen were imported: %s", got)
	}
	for range 2 {
		importing(whole, true)
	}
	if got := target.dashboardTitles(t); got != "notes/Board of notes*" {
		t.Fatalf("dashboards after importing twice: %s", got)
	}
	resp, err := target.dashboards.ListDashboards(t.Context(), &dbselectv1.ListDashboardsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	imported := resp.GetDashboards()[0]
	if !slices.Equal(tileCharts(imported), []string{notesChart}) || !target.savedChart(t, notesChart) {
		t.Errorf("the imported dashboard = %v", imported)
	}

	// A tile whose chart the file does not hold, and the target has not saved, is dropped.
	broken := strings.Replace(whole, `"chart": "`+notesChart+`"`, `"chart": "gone"`, 1)
	if broken == whole {
		t.Fatalf("the export names no tile of %s:\n%s", notesChart, whole)
	}
	importing(broken, true)
	if got := target.dashboard(t, imported.GetId()); len(got.GetTiles()) != 0 {
		t.Errorf("the dashboard holds %v", tileCharts(got))
	}

	// A dashboard whose connection the target does not have is left out, and the import still lands.
	if _, err := target.configs.DeleteSavedConnection(t.Context(), dbselectv1.DeleteSavedConnectionRequest_builder{Name: proto.String("notes")}.Build()); err != nil {
		t.Fatal(err)
	}
	if _, err := target.configs.ImportConfig(t.Context(), dbselectv1.ImportConfigRequest_builder{Json: proto.String(whole), Charts: proto.Bool(true)}.Build()); err != nil {
		t.Fatal(err)
	}
	if got := target.dashboardTitles(t); got != "" {
		t.Errorf("a dashboard landed without its connection: %s", got)
	}
}

func TestExportDashboard(t *testing.T) {
	_, b, _ := seeded(t)
	var picture bytes.Buffer
	if err := png.Encode(&picture, image.NewGray(image.Rect(0, 0, 4, 3))); err != nil {
		t.Fatal(err)
	}
	read := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	export := func(light []byte) (string, error) {
		resp, err := b.dashboards.ExportDashboard(t.Context(), dbselectv1.ExportDashboardRequest_builder{
			Title:      proto.String("Board"),
			Connection: proto.String("notes"),
			Tiles: []*dbselectv1.ExportTile{
				dbselectv1.ExportTile_builder{
					Title: proto.String("Scores"),
					State: dbselectv1.TileState_TILE_STATE_READ.Enum(),
					Sql:   proto.String("SELECT author, score FROM notes"),
					Light: light,
					Dark:  picture.Bytes(),
					Result: dbselectv1.ResultSet_builder{
						Columns: []*dbselectv1.ResultColumn{
							dbselectv1.ResultColumn_builder{Name: proto.String("author")}.Build(),
							dbselectv1.ResultColumn_builder{Name: proto.String("score"), Category: dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER.Enum()}.Build(),
						},
						Rows: []*dbselectv1.Row{
							dbselectv1.Row_builder{Cells: []*dbselectv1.Cell{
								dbselectv1.Cell_builder{Text: proto.String("ada")}.Build(),
								dbselectv1.Cell_builder{IsNull: proto.Bool(true)}.Build(),
							}}.Build(),
							dbselectv1.Row_builder{Cells: []*dbselectv1.Cell{
								dbselectv1.Cell_builder{Absent: proto.Bool(true)}.Build(),
								dbselectv1.Cell_builder{Text: proto.String("42")}.Build(),
							}}.Build(),
						},
					}.Build(),
					RowCount: proto.Uint64(9),
					Time:     timestamppb.New(read),
				}.Build(),
				dbselectv1.ExportTile_builder{Title: proto.String("Lost"), State: dbselectv1.TileState_TILE_STATE_FAILED.Enum()}.Build(),
				dbselectv1.ExportTile_builder{Title: proto.String("Slow")}.Build(),
				dbselectv1.ExportTile_builder{Title: proto.String("Gone"), State: dbselectv1.TileState_TILE_STATE_GONE.Enum()}.Build(),
			},
		}.Build())
		return resp.GetHtml(), err
	}
	html, err := export(picture.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		">ada<", ">NULL<", ">absent<", ">42<", "2 of 9 rows",
		"statement failed", "was still running", "was deleted",
		read.Local().Format(time.RFC3339),
	} {
		if !strings.Contains(html, want) {
			t.Errorf("the file lacks %q", want)
		}
	}
	for _, kept := range []string{"SELECT", "notes"} {
		if strings.Contains(html, kept) {
			t.Errorf("the file holds %q, which was not asked for", kept)
		}
	}
	_, err = export([]byte("<svg/>"))
	wantCode(t, err, connect.CodeInvalidArgument)
}
