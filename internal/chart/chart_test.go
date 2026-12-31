package chart

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/folder"
)

func newStore(t *testing.T) (*Store, *config.Store) {
	t.Helper()
	cfg := config.Default()
	cfg.Connections = []config.Connection{
		{Name: "notes", Engine: "sqlite", File: "/data/notes.db"},
		{Name: "ledger", Engine: "sqlite", File: "/data/ledger.db"},
	}
	file := config.New(filepath.Join(t.TempDir(), "config.json"), cfg)
	s := New(file, folder.New(file))
	now := time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC)
	s.now = func() time.Time {
		now = now.Add(time.Minute)
		return now
	}
	return s, file
}

func bars(title string) config.Chart {
	return config.Chart{Title: title, Connection: "notes", SQL: "SELECT name, score FROM people", Type: config.ChartBar, X: "name", Y: []string{"score"}}
}

func titles(charts []Chart) string {
	out := make([]string, len(charts))
	for i, c := range charts {
		out[i] = c.Title
		if c.Saved {
			out[i] += "*"
		}
	}
	return strings.Join(out, " ")
}

func TestCreateAndList(t *testing.T) {
	s, file := newStore(t)
	first, err := s.Create(bars("first"), false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(first.ID) != 16 || first.Saved || first.Created.IsZero() {
		t.Errorf("first = %+v", first)
	}
	if _, err := os.Stat(file.Path()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("an unsaved chart wrote the config file: %v", err)
	}
	kept, err := s.Create(bars("kept"), true, nil)
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.Create(bars("second"), false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if first.ID == second.ID || first.ID == kept.ID {
		t.Error("two charts share an id")
	}
	if got := titles(s.List()); got != "second first kept*" {
		t.Errorf("list = %s", got)
	}
	if got := file.Config().Charts; len(got) != 1 || got[0].ID != kept.ID || !got[0].Created.Equal(kept.Created) {
		t.Errorf("the config holds %+v", got)
	}
	data, err := os.ReadFile(file.Path())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"title": "kept"`, `"connection": "notes"`, `"type": "bar"`, `"created": "2026-11-14T12:02:00Z"`} {
		if !strings.Contains(string(data), want) {
			t.Errorf("the config file lacks %s:\n%s", want, data)
		}
	}
	if strings.Contains(string(data), "first") || strings.Contains(string(data), "second") {
		t.Errorf("the config file holds an unsaved chart:\n%s", data)
	}

	t.Run("a saved chart is there for the next start", func(t *testing.T) {
		reopened, err := config.Open(file.Path(), "")
		if err != nil {
			t.Fatal(err)
		}
		if got := titles(New(reopened, folder.New(reopened)).List()); got != "kept*" {
			t.Errorf("list = %s", got)
		}
	})

	for _, c := range []Chart{first, kept, second} {
		if got, ok := s.Get(c.ID); !ok || got.Title != c.Title || got.Saved != c.Saved {
			t.Errorf("Get(%s) = %+v, %v", c.Title, got, ok)
		}
	}
	if _, ok := s.Get("nope"); ok {
		t.Error("found a chart that is not there")
	}
}

func TestRules(t *testing.T) {
	tests := map[string]struct {
		change  func(c *config.Chart)
		wantErr string
	}{
		"no title":                        {change: func(c *config.Chart) { c.Title = " " }, wantErr: "title is required"},
		"a connection that is not saved":  {change: func(c *config.Chart) { c.Connection = "gone" }, wantErr: `connection "gone" is not a saved connection`},
		"no SQL":                          {change: func(c *config.Chart) { c.SQL = "" }, wantErr: "sql is required"},
		"a type that is not one":          {change: func(c *config.Chart) { c.Type = "sunburst" }, wantErr: `type "sunburst" is not one of`},
		"no x":                            {change: func(c *config.Chart) { c.X = "" }, wantErr: "x is required"},
		"no y":                            {change: func(c *config.Chart) { c.Y = nil }, wantErr: "y needs at least one column"},
		"an empty y":                      {change: func(c *config.Chart) { c.Y = []string{"score", ""} }, wantErr: "y needs at least one column"},
		"a y named twice":                 {change: func(c *config.Chart) { c.Y = []string{"score", "score"} }, wantErr: "y names a column twice"},
		"a series over two y columns":     {change: func(c *config.Chart) { c.Y, c.Series = []string{"a", "b"}, "kind" }, wantErr: "series splits one y column"},
		"a pie of two y columns":          {change: func(c *config.Chart) { c.Type, c.Y = config.ChartPie, []string{"a", "b"} }, wantErr: "a pie takes one y column and no series"},
		"a doughnut with a series":        {change: func(c *config.Chart) { c.Type, c.Series = config.ChartDoughnut, "kind" }, wantErr: "a doughnut takes one y column and no series"},
		"a series over one y column":      {change: func(c *config.Chart) { c.Series = "kind" }},
		"lines of several y columns":      {change: func(c *config.Chart) { c.Type, c.Y = config.ChartLine, []string{"a", "b", "c"} }},
		"a scatter stacked and sideways":  {change: func(c *config.Chart) { c.Type, c.Stacked, c.Horizontal = config.ChartScatter, true, true }},
		"a pie of one y column":           {change: func(c *config.Chart) { c.Type = config.ChartPie }},
		"a chart of the other connection": {change: func(c *config.Chart) { c.Connection = "ledger" }},
	}
	for name, tt := range tests {
		for _, saved := range []bool{false, true} {
			t.Run(name, func(t *testing.T) {
				s, file := newStore(t)
				c := bars("rules")
				tt.change(&c)
				_, err := s.Create(c, saved, nil)
				if tt.wantErr == "" {
					if err != nil {
						t.Fatal(err)
					}
					return
				}
				if !errors.Is(err, config.ErrInvalid) || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("saved = %v: err = %v, want %q", saved, err, tt.wantErr)
				}
				if len(s.List()) != 0 || len(file.Config().Charts) != 0 {
					t.Errorf("a refused chart was kept: %s", titles(s.List()))
				}
			})
		}
	}
}

func TestUnsavedChartsAreCapped(t *testing.T) {
	s, _ := newStore(t)
	kept, err := s.Create(bars("kept"), true, nil)
	if err != nil {
		t.Fatal(err)
	}
	var first Chart
	for i := range unsavedLimit + 3 {
		c, err := s.Create(bars("unsaved"), false, nil)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first = c
		}
	}
	if got := len(s.List()); got != unsavedLimit+1 {
		t.Errorf("%d charts, want %d unsaved and the saved one", got, unsavedLimit)
	}
	if _, ok := s.Get(first.ID); ok {
		t.Error("the oldest unsaved chart was kept past the limit")
	}
	if _, ok := s.Get(kept.ID); !ok {
		t.Error("the limit dropped a saved chart")
	}
}

func TestUpdate(t *testing.T) {
	s, file := newStore(t)
	made, err := s.Create(bars("draft"), false, nil)
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.Create(bars("other"), false, nil)
	if err != nil {
		t.Fatal(err)
	}

	lines := made.Chart
	lines.Title, lines.Type, lines.Created = "lines", config.ChartLine, time.Time{}
	got, err := s.Update(lines, false, nil, "")
	if err != nil || got.Title != "lines" || got.Type != config.ChartLine || got.Saved || !got.Created.Equal(made.Created) {
		t.Fatalf("update = %+v, %v", got, err)
	}
	if got := titles(s.List()); got != "other lines" {
		t.Errorf("list = %s", got)
	}

	t.Run("a chart the rules refuse is left as it was", func(t *testing.T) {
		bad := lines
		bad.Y = nil
		if _, err := s.Update(bad, false, nil, ""); !errors.Is(err, config.ErrInvalid) {
			t.Fatalf("err = %v", err)
		}
		if _, err := s.Update(bad, true, nil, ""); !errors.Is(err, config.ErrInvalid) {
			t.Fatalf("saving it: err = %v", err)
		}
		if got, _ := s.Get(made.ID); !slices.Equal(got.Y, []string{"score"}) || got.Saved {
			t.Errorf("chart = %+v", got)
		}
	})

	t.Run("saving moves it to the config file", func(t *testing.T) {
		saved, err := s.Update(lines, true, nil, "")
		if err != nil || !saved.Saved {
			t.Fatalf("save = %+v, %v", saved, err)
		}
		if got := titles(s.List()); got != "other lines*" {
			t.Errorf("list = %s", got)
		}
		if got := file.Config().Charts; len(got) != 1 || got[0].ID != made.ID || !got[0].Created.Equal(made.Created) {
			t.Errorf("the config holds %+v", got)
		}
	})

	t.Run("a saved chart is changed in the file and never unsaved", func(t *testing.T) {
		renamed := lines
		renamed.Title = "renamed"
		if got, err := s.Update(renamed, true, nil, ""); err != nil || got.Title != "renamed" {
			t.Fatalf("update = %+v, %v", got, err)
		}
		if got := file.Config().Charts; len(got) != 1 || got[0].Title != "renamed" {
			t.Errorf("the config holds %+v", got)
		}
		if _, err := s.Update(renamed, false, nil, ""); !errors.Is(err, config.ErrInvalid) || !strings.Contains(err.Error(), "stays saved") {
			t.Errorf("err = %v", err)
		}
	})

	t.Run("a chart that is not there", func(t *testing.T) {
		gone := lines
		gone.ID = "nope"
		if _, err := s.Update(gone, false, nil, ""); !errors.Is(err, ErrNotFound) {
			t.Errorf("err = %v", err)
		}
	})
	if _, ok := s.Get(other.ID); !ok {
		t.Error("the other chart is gone")
	}
}

func TestDelete(t *testing.T) {
	s, file := newStore(t)
	unsaved, _ := s.Create(bars("unsaved"), false, nil)
	saved, _ := s.Create(bars("saved"), true, nil)
	left, _ := s.Create(bars("left"), true, nil)
	for _, id := range []string{unsaved.ID, saved.ID} {
		if err := s.Delete(id, ""); err != nil {
			t.Fatal(err)
		}
		if err := s.Delete(id, ""); !errors.Is(err, ErrNotFound) {
			t.Errorf("a second delete: err = %v", err)
		}
	}
	if got := titles(s.List()); got != "left*" {
		t.Errorf("list = %s", got)
	}
	if got := file.Config().Charts; len(got) != 1 || got[0].ID != left.ID {
		t.Errorf("the config holds %+v", got)
	}
}

func TestUnsavedChartsFollowTheirConnection(t *testing.T) {
	s, _ := newStore(t)
	onNotes, _ := s.Create(bars("on notes"), false, nil)
	onLedger := bars("on ledger")
	onLedger.Connection = "ledger"
	if _, err := s.Create(onLedger, false, nil); err != nil {
		t.Fatal(err)
	}

	s.Renamed("notes", "journal")
	if got, _ := s.Get(onNotes.ID); got.Connection != "journal" {
		t.Errorf("after the rename the chart is of %q", got.Connection)
	}
	s.Dropped("ledger")
	if got := titles(s.List()); got != "on notes" {
		t.Errorf("list = %s", got)
	}
}
