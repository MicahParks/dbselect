package config

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestDashboardRules(t *testing.T) {
	connections := []Connection{
		{Name: "notes", Engine: "sqlite", File: "/data/notes.db"},
		{Name: "ledger", Engine: "sqlite", File: "/data/ledger.db"},
	}
	charts := []Chart{
		{ID: "c1", Title: "Scores", Connection: "notes"},
		{ID: "c2", Title: "Ages", Connection: "notes"},
		{ID: "c3", Title: "Totals", Connection: "ledger"},
	}
	tests := map[string]struct {
		change  func(d *Dashboard)
		wantErr string
	}{
		"two small tiles":  {change: func(*Dashboard) {}},
		"no tiles":         {change: func(d *Dashboard) { d.Tiles = nil }},
		"every tile size":  {change: func(d *Dashboard) { d.Tiles = []Tile{{Chart: "c1", Size: TileWide}, {Chart: "c2", Size: TileTall}} }},
		"a large tile":     {change: func(d *Dashboard) { d.Tiles[0].Size = TileLarge }},
		"a refresh":        {change: func(d *Dashboard) { d.Refresh = "30s" }},
		"an hourly one":    {change: func(d *Dashboard) { d.Refresh = "1h" }},
		"ledger's own":     {change: func(d *Dashboard) { d.Connection, d.Tiles = "ledger", []Tile{{Chart: "c3"}} }},
		"no title":         {change: func(d *Dashboard) { d.Title = " " }, wantErr: "title is required"},
		"a refresh of two": {change: func(d *Dashboard) { d.Refresh = "2m" }, wantErr: `refresh "2m" is not one of [30s 1m 5m 15m 1h]`},
		"a size of small":  {change: func(d *Dashboard) { d.Tiles[1].Size = "small" }, wantErr: `tiles[1]: size "small" is not one of [wide tall large]`},
		"a connection that is not saved": {
			change:  func(d *Dashboard) { d.Connection = "gone" },
			wantErr: `connection "gone" is not a saved connection`,
		},
		"a chart that is not there": {
			change:  func(d *Dashboard) { d.Tiles[0].Chart = "gone" },
			wantErr: `tiles[0]: chart "gone" is not a chart here`,
		},
		"a chart of another connection": {
			change:  func(d *Dashboard) { d.Tiles = append(d.Tiles, Tile{Chart: "c3"}) },
			wantErr: `tiles[2]: chart "Totals" is of the connection "ledger", not "notes"`,
		},
		"a chart twice": {
			change:  func(d *Dashboard) { d.Tiles = append(d.Tiles, Tile{Chart: "c1", Size: TileWide}) },
			wantErr: `tiles[2]: chart "Scores" is on the dashboard already`,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			d := Dashboard{ID: "d1", Title: "Board", Connection: "notes", Tiles: []Tile{{Chart: "c1"}, {Chart: "c2"}}}
			tt.change(&d)
			err := d.Validate(connections, charts)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("err = %v, want ErrInvalid containing %q", err, tt.wantErr)
			}
		})
	}
}

func TestUntiled(t *testing.T) {
	d := Dashboard{Title: "Board", Tiles: []Tile{{Chart: "c1"}, {Chart: "c2", Size: TileWide}, {Chart: "c3"}}}
	got := d.Untiled("c2")
	if got.Holds("c2") || !got.Holds("c1") || len(got.Tiles) != 2 || got.Tiles[1].Chart != "c3" {
		t.Errorf("untiled = %+v", got)
	}
	if !d.Holds("c2") || !slices.Equal(d.Tiles, []Tile{{Chart: "c1"}, {Chart: "c2", Size: TileWide}, {Chart: "c3"}}) {
		t.Errorf("Untiled changed the dashboard it was given: %+v", d)
	}
	if got := d.Untiled("c9"); len(got.Tiles) != 3 {
		t.Errorf("untiling a chart it lacks = %+v", got)
	}
}
