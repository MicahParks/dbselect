package chart

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/folder"
)

// inFolder is a store whose config names a folder.
func inFolder(t *testing.T) (*Store, *config.Store, string) {
	t.Helper()
	s, file := newStore(t)
	root := t.TempDir()
	if err := s.folder.Set(root, false); err != nil {
		t.Fatal(err)
	}
	return s, file, root
}

// A chart saved into the folder is known by its path from then on, on every unsaved dashboard it is on too, and one
// the folder cannot take stays as it was.
func TestSaveChartIntoFolder(t *testing.T) {
	s, file, root := inFolder(t)
	byAI := bars("Scores")
	byAI.Author = config.AuthorAI
	made, err := s.Create(byAI, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	board, err := s.CreateDashboard(config.Dashboard{Title: "Board", Connection: "notes", Tiles: []config.Tile{{Chart: made.ID}}}, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Update(made.Chart, true, &folder.Place{Subfolder: ".git"}, ""); !errors.Is(err, folder.ErrInvalid) {
		t.Fatalf("a hidden subfolder: %v", err)
	}
	if got := titles(s.List()); got != "Scores" {
		t.Errorf("after a refusal, the list = %s", got)
	}
	kept, err := s.Update(made.Chart, true, &folder.Place{Subfolder: "eu"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if kept.ID != "charts/eu/scores.json" || kept.File == nil || !kept.On("notes") || !kept.On("ledger") || kept.On("other") {
		t.Errorf("kept = %+v", kept)
	}
	if got := titles(s.List()); got != "Scores*" || len(file.Config().Charts) != 0 {
		t.Errorf("list = %s, and the config file holds %v", got, file.Config().Charts)
	}
	if got := tilesOf(t, s, board.ID); !slices.Equal(got, []string{kept.ID}) {
		t.Errorf("the dashboard holds %q", got)
	}

	kept.Title, kept.Author = "Totals", config.AuthorPerson
	if _, err := s.Update(kept.Chart, true, nil, "stale"); !errors.Is(err, folder.ErrChanged) {
		t.Errorf("a save over another revision: %v", err)
	}
	if _, err := s.Update(kept.Chart, true, nil, kept.File.Revision); err != nil {
		t.Fatal(err)
	}
	now, _ := s.Get(kept.ID)
	if now.Title != "Totals" || now.Author != config.AuthorAI {
		t.Errorf("after a save, the chart an AI client wrote = %+v", now)
	}
	if err := s.Delete(kept.ID, now.File.Revision); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "charts", "eu", "scores.json")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the deleted chart's file: %v", err)
	}
	if got := tilesOf(t, s, board.ID); len(got) != 0 {
		t.Errorf("the dashboard holds %q after the delete", got)
	}
}

// A dashboard takes the unsaved charts it holds into the folder with it, or none where one cannot go.
func TestSaveDashboardIntoFolder(t *testing.T) {
	s, _, root := inFolder(t)
	a, errA := s.Create(bars("One"), false, nil)
	b, errB := s.Create(bars("One"), false, nil)
	inConfig, errC := s.Create(bars("Config"), true, nil)
	if err := errors.Join(errA, errB, errC); err != nil {
		t.Fatal(err)
	}
	board, err := s.CreateDashboard(config.Dashboard{Title: "Board", Connection: "notes", Tiles: []config.Tile{{Chart: a.ID}, {Chart: b.ID}}}, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateDashboard(board.Dashboard, true, &folder.Place{}, ""); !errors.Is(err, folder.ErrExists) {
		t.Errorf("two charts of one name: %v", err)
	}
	b.Title = "Two"
	if _, err := s.Update(b.Chart, false, nil, ""); err != nil {
		t.Fatal(err)
	}
	mixed := board.Dashboard
	mixed.Tiles = []config.Tile{{Chart: a.ID}, {Chart: inConfig.ID}}
	if _, err := s.UpdateDashboard(mixed, true, &folder.Place{}, ""); !errors.Is(err, folder.ErrInvalid) {
		t.Errorf("a chart of the config file on a dashboard of the folder: %v", err)
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
		t.Errorf("the refused saves left %v, %v", entries, err)
	}
	kept, err := s.UpdateDashboard(board.Dashboard, true, &folder.Place{}, "")
	if err != nil {
		t.Fatal(err)
	}
	if kept.ID != "dashboards/board.json" || !slices.Equal(tiled(kept.Dashboard), []string{"charts/one.json", "charts/two.json"}) {
		t.Errorf("kept = %+v", kept)
	}
	if len(s.ListDashboards()) != 1 || titles(s.List()) != "Config* One* Two*" {
		t.Errorf("the lists = %+v, %s", s.ListDashboards(), titles(s.List()))
	}
	if err := os.Rename(root, root+"-away"); err != nil {
		t.Fatal(err)
	}
	if !s.FolderMissing() || titles(s.List()) != "Config*" {
		t.Errorf("with the folder away: missing = %v, list = %s", s.FolderMissing(), titles(s.List()))
	}
}
