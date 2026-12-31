package chart

import (
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/folder"
)

// board is a dashboard of notes holding the charts, each a small tile.
func board(title string, charts ...string) config.Dashboard {
	d := config.Dashboard{Title: title, Connection: "notes"}
	for _, c := range charts {
		d.Tiles = append(d.Tiles, config.Tile{Chart: c})
	}
	return d
}

func boards(dashboards []Dashboard) string {
	out := make([]string, len(dashboards))
	for i, d := range dashboards {
		out[i] = d.Title
		if d.Saved {
			out[i] += "*"
		}
	}
	return strings.Join(out, " ")
}

func tiled(d config.Dashboard) []string {
	out := make([]string, len(d.Tiles))
	for i, t := range d.Tiles {
		out[i] = t.Chart
	}
	return out
}

// tilesOf is the charts on the dashboard with the id, which must be there.
func tilesOf(t *testing.T, s *Store, id string) []string {
	t.Helper()
	d, ok := s.GetDashboard(id)
	if !ok {
		t.Fatalf("no dashboard %s", id)
	}
	return tiled(d.Dashboard)
}

func mustCreate(t *testing.T, s *Store, c config.Chart, saved bool) Chart {
	t.Helper()
	made, err := s.Create(c, saved, nil)
	if err != nil {
		t.Fatal(err)
	}
	return made
}

func mustBoard(t *testing.T, s *Store, d config.Dashboard, saved bool) Dashboard {
	t.Helper()
	made, err := s.CreateDashboard(d, saved, nil)
	if err != nil {
		t.Fatal(err)
	}
	return made
}

func TestCreateAndListDashboards(t *testing.T) {
	s, file := newStore(t)
	kept := mustCreate(t, s, bars("kept"), true)
	draft := mustCreate(t, s, bars("draft"), false)

	wide := board("first", kept.ID, draft.ID)
	wide.Tiles[1].Size, wide.Refresh = config.TileWide, "5m"
	first := mustBoard(t, s, wide, false)
	if len(first.ID) != 16 || first.Saved || first.Created.IsZero() || !slices.Equal(tiled(first.Dashboard), []string{kept.ID, draft.ID}) {
		t.Errorf("first = %+v", first)
	}
	if strings.Contains(readConfig(t, file), "dashboards") {
		t.Errorf("an unsaved dashboard wrote the config file:\n%s", readConfig(t, file))
	}
	mustBoard(t, s, board("second"), false)
	held := mustBoard(t, s, board("held", kept.ID), true)
	if !held.Saved || held.ID == first.ID {
		t.Errorf("held = %+v", held)
	}
	if got := boards(s.ListDashboards()); got != "second first held*" {
		t.Errorf("dashboards = %s", got)
	}
	data := readConfig(t, file)
	for _, want := range []string{`"title": "held"`, `"connection": "notes"`, `"chart": "` + kept.ID + `"`, `"created": "2026-11-14T12:05:00Z"`} {
		if !strings.Contains(data, want) {
			t.Errorf("the config file lacks %s:\n%s", want, data)
		}
	}
	if strings.Contains(data, "first") || strings.Contains(data, "second") || strings.Contains(data, "draft") {
		t.Errorf("the config file holds an unsaved dashboard or chart:\n%s", data)
	}

	t.Run("a saved dashboard is there for the next start", func(t *testing.T) {
		reopened, err := config.Open(file.Path(), "")
		if err != nil {
			t.Fatal(err)
		}
		if got := boards(New(reopened, folder.New(reopened)).ListDashboards()); got != "held*" {
			t.Errorf("dashboards = %s", got)
		}
	})

	got, ok := s.GetDashboard(first.ID)
	if !ok || got.Saved || got.Refresh != "5m" || got.Tiles[0].Size != "" || got.Tiles[1].Size != config.TileWide {
		t.Errorf("GetDashboard(first) = %+v, %v", got, ok)
	}
	if got, ok := s.GetDashboard(held.ID); !ok || !got.Saved || got.Title != "held" {
		t.Errorf("GetDashboard(held) = %+v, %v", got, ok)
	}
	if _, ok := s.GetDashboard("nope"); ok {
		t.Error("found a dashboard that is not there")
	}
}

func readConfig(t *testing.T, file *config.Store) string {
	t.Helper()
	data, err := os.ReadFile(file.Path())
	if errors.Is(err, os.ErrNotExist) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// Each kind keeps nothing the rules refuse: an unsaved dashboard is checked against the charts saved and not, and
// a saved one by the save.
func TestDashboardRulesInTheStore(t *testing.T) {
	tests := map[string]struct {
		change  func(d *config.Dashboard, onLedger string)
		wantErr string
	}{
		"no title":                        {change: func(d *config.Dashboard, _ string) { d.Title = "" }, wantErr: "title is required"},
		"a chart that is not there":       {change: func(d *config.Dashboard, _ string) { d.Tiles = append(d.Tiles, config.Tile{Chart: "nope"}) }, wantErr: `chart "nope" is not a chart here`},
		"a chart of the other connection": {change: func(d *config.Dashboard, onLedger string) { d.Tiles = append(d.Tiles, config.Tile{Chart: onLedger}) }, wantErr: `is of the connection "ledger", not "notes"`},
	}
	for name, tt := range tests {
		for _, saved := range []bool{false, true} {
			t.Run(name, func(t *testing.T) {
				s, file := newStore(t)
				draft := mustCreate(t, s, bars("draft"), false)
				other := bars("other")
				other.Connection = "ledger"
				onLedger := mustCreate(t, s, other, false)
				d := board("rules", draft.ID)
				tt.change(&d, onLedger.ID)
				_, err := s.CreateDashboard(d, saved, nil)
				if !errors.Is(err, config.ErrInvalid) || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("saved = %v: err = %v, want %q", saved, err, tt.wantErr)
				}
				if len(s.ListDashboards()) != 0 || readConfig(t, file) != "" {
					t.Errorf("a refused dashboard was kept: %s", boards(s.ListDashboards()))
				}
				if got, _ := s.Get(draft.ID); got.Saved {
					t.Error("a refused dashboard saved its chart")
				}
			})
		}
	}
}

func TestUnsavedDashboardsAreCapped(t *testing.T) {
	s, _ := newStore(t)
	kept := mustBoard(t, s, board("kept"), true)
	var first Dashboard
	for i := range dashboardLimit + 3 {
		d := mustBoard(t, s, board("unsaved"), false)
		if i == 0 {
			first = d
		}
	}
	if got := len(s.ListDashboards()); got != dashboardLimit+1 {
		t.Errorf("%d dashboards, want %d unsaved and the saved one", got, dashboardLimit)
	}
	if _, ok := s.GetDashboard(first.ID); ok {
		t.Error("the oldest unsaved dashboard was kept past the limit")
	}
	if _, ok := s.GetDashboard(kept.ID); !ok {
		t.Error("the limit dropped a saved dashboard")
	}
}

func TestSavingADashboard(t *testing.T) {
	s, file := newStore(t)
	kept := mustCreate(t, s, bars("kept"), true)
	a := mustCreate(t, s, bars("a"), false)
	b := mustCreate(t, s, bars("b"), false)
	mustCreate(t, s, bars("left"), false)
	made := mustBoard(t, s, board("draft", a.ID), false)

	t.Run("an unsaved dashboard is changed in memory", func(t *testing.T) {
		changed := made.Dashboard
		changed.Title, changed.Created = "changed", made.Created.AddDate(1, 0, 0)
		got, err := s.UpdateDashboard(changed, false, nil, "")
		if err != nil || got.Saved || got.Title != "changed" || !got.Created.Equal(made.Created) {
			t.Fatalf("update = %+v, %v", got, err)
		}
		if strings.Contains(readConfig(t, file), "dashboards") {
			t.Errorf("the config file:\n%s", readConfig(t, file))
		}
	})

	t.Run("one the rules refuse is left as it was, and saves no chart", func(t *testing.T) {
		bad := made.Dashboard
		bad.Tiles = []config.Tile{{Chart: a.ID}, {Chart: "nope"}}
		for _, saved := range []bool{false, true} {
			if _, err := s.UpdateDashboard(bad, saved, nil, ""); !errors.Is(err, config.ErrInvalid) {
				t.Fatalf("saved = %v: err = %v", saved, err)
			}
		}
		if got, _ := s.GetDashboard(made.ID); got.Saved || got.Title != "changed" || !slices.Equal(tiled(got.Dashboard), []string{a.ID}) {
			t.Errorf("dashboard = %+v", got)
		}
		if got := titles(s.List()); got != "left b a kept*" {
			t.Errorf("charts = %s", got)
		}
	})

	saving := made.Dashboard
	saving.Title = "saved"
	saving.Tiles = []config.Tile{{Chart: a.ID, Size: config.TileWide}, {Chart: kept.ID}, {Chart: b.ID}}
	t.Run("saving it saves its unsaved charts in the same write", func(t *testing.T) {
		got, err := s.UpdateDashboard(saving, true, nil, "")
		if err != nil || !got.Saved || got.ID != made.ID || !got.Created.Equal(made.Created) {
			t.Fatalf("save = %+v, %v", got, err)
		}
		if got := titles(s.List()); got != "left kept* a* b*" {
			t.Errorf("charts = %s", got)
		}
		if got := boards(s.ListDashboards()); got != "saved*" {
			t.Errorf("dashboards = %s", got)
		}
		cfg := file.Config()
		if len(cfg.Dashboards) != 1 || cfg.Dashboards[0].ID != made.ID || cfg.Dashboards[0].Tiles[0].Size != config.TileWide {
			t.Errorf("the config holds %+v", cfg.Dashboards)
		}
	})

	t.Run("a saved dashboard is changed in the file and never unsaved", func(t *testing.T) {
		before := readConfig(t, file)
		unsaving := saving
		unsaving.Title = "unsaved again"
		if _, err := s.UpdateDashboard(unsaving, false, nil, ""); !errors.Is(err, config.ErrInvalid) || !strings.Contains(err.Error(), "stays saved") {
			t.Errorf("err = %v", err)
		}
		if after := readConfig(t, file); after != before {
			t.Errorf("a refused unsave changed the config file:\n%s", after)
		}
		if got, _ := s.GetDashboard(made.ID); !got.Saved || got.Title != "saved" {
			t.Errorf("dashboard = %+v", got)
		}
	})

	t.Run("a saved dashboard given an unsaved chart saves it", func(t *testing.T) {
		later := mustCreate(t, s, bars("later"), false)
		more := saving
		more.Tiles = append(slices.Clone(saving.Tiles), config.Tile{Chart: later.ID, Size: config.TileLarge})
		if _, err := s.UpdateDashboard(more, true, nil, ""); err != nil {
			t.Fatal(err)
		}
		if got, _ := s.Get(later.ID); !got.Saved {
			t.Errorf("later = %+v", got)
		}
		if got := file.Config().Dashboards[0].Tiles; len(got) != 4 || got[3].Chart != later.ID || got[3].Size != config.TileLarge {
			t.Errorf("tiles = %+v", got)
		}
	})

	t.Run("a dashboard made saved saves its unsaved charts", func(t *testing.T) {
		fresh := mustCreate(t, s, bars("fresh"), false)
		made := mustBoard(t, s, board("made saved", fresh.ID), true)
		if got, _ := s.Get(fresh.ID); !got.Saved || !made.Saved {
			t.Errorf("fresh = %+v, dashboard = %+v", got, made)
		}
	})

	t.Run("a dashboard that is not there", func(t *testing.T) {
		gone := saving
		gone.ID = "nope"
		for _, saved := range []bool{false, true} {
			if _, err := s.UpdateDashboard(gone, saved, nil, ""); !errors.Is(err, ErrNoDashboard) {
				t.Errorf("saved = %v: err = %v", saved, err)
			}
		}
	})
}

func TestDeleteDashboard(t *testing.T) {
	s, file := newStore(t)
	kept := mustCreate(t, s, bars("kept"), true)
	unsaved := mustBoard(t, s, board("unsaved", kept.ID), false)
	saved := mustBoard(t, s, board("saved", kept.ID), true)
	left := mustBoard(t, s, board("left"), true)
	for _, id := range []string{unsaved.ID, saved.ID} {
		if err := s.DeleteDashboard(id, ""); err != nil {
			t.Fatal(err)
		}
		if err := s.DeleteDashboard(id, ""); !errors.Is(err, ErrNoDashboard) {
			t.Errorf("a second delete: err = %v", err)
		}
	}
	if got := boards(s.ListDashboards()); got != "left*" {
		t.Errorf("dashboards = %s", got)
	}
	if got := file.Config().Dashboards; len(got) != 1 || got[0].ID != left.ID {
		t.Errorf("the config holds %+v", got)
	}
	if _, ok := s.Get(kept.ID); !ok {
		t.Error("deleting a dashboard deleted its chart")
	}
}

// Deleting a chart drops its tiles from every dashboard, saved or not, in the same save.
func TestDeleteUntiles(t *testing.T) {
	s, file := newStore(t)
	kept := mustCreate(t, s, bars("kept"), true)
	other := mustCreate(t, s, bars("other"), true)
	draft := mustCreate(t, s, bars("draft"), false)
	saved := mustBoard(t, s, board("saved", other.ID, kept.ID), true)
	unsaved := mustBoard(t, s, board("unsaved", kept.ID, draft.ID, other.ID), false)

	if err := s.Delete(kept.ID, ""); err != nil {
		t.Fatal(err)
	}
	if got := tilesOf(t, s, saved.ID); !slices.Equal(got, []string{other.ID}) {
		t.Errorf("the saved dashboard holds %v", got)
	}
	if got := tilesOf(t, s, unsaved.ID); !slices.Equal(got, []string{draft.ID, other.ID}) {
		t.Errorf("the unsaved dashboard holds %v", got)
	}
	if strings.Contains(readConfig(t, file), kept.ID) {
		t.Errorf("the config file still names the chart:\n%s", readConfig(t, file))
	}

	if err := s.Delete(draft.ID, ""); err != nil {
		t.Fatal(err)
	}
	if got := tilesOf(t, s, unsaved.ID); !slices.Equal(got, []string{other.ID}) {
		t.Errorf("after deleting the unsaved chart, the dashboard holds %v", got)
	}
}

// The cap on unsaved charts drops the oldest, and its tiles with it.
func TestTheChartCapUntiles(t *testing.T) {
	s, _ := newStore(t)
	kept := mustCreate(t, s, bars("kept"), true)
	oldest := mustCreate(t, s, bars("oldest"), false)
	next := mustCreate(t, s, bars("next"), false)
	d := mustBoard(t, s, board("board", oldest.ID, kept.ID, next.ID), false)
	for range unsavedLimit - 1 {
		mustCreate(t, s, bars("more"), false)
	}
	if _, ok := s.Get(oldest.ID); ok {
		t.Fatal("the cap kept the oldest chart")
	}
	if got := tilesOf(t, s, d.ID); !slices.Equal(got, []string{kept.ID, next.ID}) {
		t.Errorf("the dashboard holds %v", got)
	}
}

func TestCreateOnDashboard(t *testing.T) {
	s, _ := newStore(t)
	kept := mustCreate(t, s, bars("kept"), true)
	d := mustBoard(t, s, board("board", kept.ID), false)
	made, on, err := s.CreateOnDashboard(bars("on it"), d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if made.Saved || made.ID == "" || on.ID != d.ID || on.Saved {
		t.Errorf("made = %+v, on = %+v", made, on)
	}
	if got := tilesOf(t, s, d.ID); !slices.Equal(got, []string{kept.ID, made.ID}) {
		t.Errorf("the dashboard holds %v", got)
	}
	if got, _ := s.GetDashboard(d.ID); got.Tiles[1].Size != "" {
		t.Errorf("the new tile = %+v", got.Tiles[1])
	}

	saved := mustBoard(t, s, board("saved"), true)
	ledger := mustBoard(t, s, config.Dashboard{Title: "ledger's", Connection: "ledger"}, false)
	noSQL := bars("x")
	noSQL.SQL = ""
	refused := map[string]struct {
		chart     config.Chart
		dashboard string
		want      error
		wantErr   string
	}{
		"a dashboard that is not there":  {chart: bars("x"), dashboard: "nope", want: ErrNoDashboard},
		"a saved dashboard":              {chart: bars("x"), dashboard: saved.ID, want: config.ErrInvalid, wantErr: "only its owner adds to it"},
		"another connection's dashboard": {chart: bars("x"), dashboard: ledger.ID, want: config.ErrInvalid, wantErr: `holds the charts of "ledger", not "notes"`},
		"a chart the rules refuse":       {chart: noSQL, dashboard: d.ID, want: config.ErrInvalid, wantErr: "sql is required"},
	}
	for name, tt := range refused {
		t.Run(name, func(t *testing.T) {
			before := len(s.List())
			_, _, err := s.CreateOnDashboard(tt.chart, tt.dashboard)
			if !errors.Is(err, tt.want) || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("err = %v, want %v %q", err, tt.want, tt.wantErr)
			}
			if got := len(s.List()); got != before {
				t.Errorf("%d charts, want %d", got, before)
			}
			if got := tilesOf(t, s, d.ID); len(got) != 2 {
				t.Errorf("the dashboard holds %v", got)
			}
			for _, id := range []string{saved.ID, ledger.ID} {
				if got := tilesOf(t, s, id); len(got) != 0 {
					t.Errorf("dashboard %s holds %v", id, got)
				}
			}
		})
	}

	t.Run("the cap dropping one of its own charts", func(t *testing.T) {
		s, _ := newStore(t)
		oldest := mustCreate(t, s, bars("oldest"), false)
		d := mustBoard(t, s, board("board", oldest.ID), false)
		for range unsavedLimit - 1 {
			mustCreate(t, s, bars("more"), false)
		}
		made, on, err := s.CreateOnDashboard(bars("newest"), d.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got := tilesOf(t, s, d.ID); !slices.Equal(got, []string{made.ID}) || !slices.Equal(tiled(on.Dashboard), got) {
			t.Errorf("the dashboard holds %v, returned %v", got, tiled(on.Dashboard))
		}
	})
}

func TestUnsavedDashboardsFollowTheirConnection(t *testing.T) {
	s, _ := newStore(t)
	onNotes := mustBoard(t, s, board("on notes"), false)
	mustBoard(t, s, config.Dashboard{Title: "on ledger", Connection: "ledger"}, false)

	s.Renamed("notes", "journal")
	if got, _ := s.GetDashboard(onNotes.ID); got.Connection != "journal" {
		t.Errorf("after the rename the dashboard is of %q", got.Connection)
	}
	s.Dropped("ledger")
	if got := boards(s.ListDashboards()); got != "on notes" {
		t.Errorf("dashboards = %s", got)
	}
}

// A chart whose connection changes leaves the dashboards of the old one, saved or not.
func TestAChartMovedIsUntiled(t *testing.T) {
	moved := func(c Chart) config.Chart {
		out := c.Chart
		out.Connection = "ledger"
		return out
	}

	t.Run("an unsaved chart", func(t *testing.T) {
		s, _ := newStore(t)
		draft := mustCreate(t, s, bars("draft"), false)
		stays := mustCreate(t, s, bars("stays"), false)
		d := mustBoard(t, s, board("board", draft.ID, stays.ID), false)
		renamed := stays.Chart
		renamed.Title = "renamed"
		if _, err := s.Update(renamed, false, nil, ""); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Update(moved(draft), false, nil, ""); err != nil {
			t.Fatal(err)
		}
		if got := tilesOf(t, s, d.ID); !slices.Equal(got, []string{stays.ID}) {
			t.Errorf("the dashboard holds %v", got)
		}
	})

	t.Run("a chart saved as it moves", func(t *testing.T) {
		s, _ := newStore(t)
		draft := mustCreate(t, s, bars("draft"), false)
		d := mustBoard(t, s, board("board", draft.ID), false)
		if _, err := s.Update(moved(draft), true, nil, ""); err != nil {
			t.Fatal(err)
		}
		if got := tilesOf(t, s, d.ID); len(got) != 0 {
			t.Errorf("the dashboard holds %v", got)
		}
	})

	t.Run("a saved chart", func(t *testing.T) {
		s, file := newStore(t)
		kept := mustCreate(t, s, bars("kept"), true)
		stays := mustCreate(t, s, bars("stays"), true)
		saved := mustBoard(t, s, board("saved", kept.ID, stays.ID), true)
		unsaved := mustBoard(t, s, board("unsaved", stays.ID, kept.ID), false)
		if _, err := s.Update(moved(kept), true, nil, ""); err != nil {
			t.Fatal(err)
		}
		if got := tilesOf(t, s, saved.ID); !slices.Equal(got, []string{stays.ID}) {
			t.Errorf("the saved dashboard holds %v", got)
		}
		if got := tilesOf(t, s, unsaved.ID); !slices.Equal(got, []string{stays.ID}) {
			t.Errorf("the unsaved dashboard holds %v", got)
		}
		if got := file.Config().Dashboards[0].Tiles; len(got) != 1 || got[0].Chart != stays.ID {
			t.Errorf("the config's dashboard holds %+v", got)
		}
	})
}
