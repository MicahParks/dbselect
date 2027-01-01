package folder

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/config"
)

// kept fills the config file with two connections' queries, charts, and a dashboard.
func kept(t *testing.T, f *Folder) {
	t.Helper()
	_, err := f.config.Update(func(c *config.Config) error {
		c.SavedQueries = []config.SavedQuery{
			{ID: "q1", Name: "Revenue: Q3", Connection: "eu", SQL: "SELECT 1"},
			{ID: "q2", Name: "revenue q3", Connection: "shop", SQL: "SELECT 2"},
			{ID: "q3", Name: "Now", SQL: "SELECT now()"},
			{ID: "q4", Name: "Both", Across: true, SQL: "SELECT 4"},
		}
		one, two := bar("One"), bar("Two")
		one.ID, one.Connection, two.ID, two.Connection = "c1", "eu", "c2", "eu"
		c.Charts = []config.Chart{one, two}
		c.Dashboards = []config.Dashboard{{ID: "d1", Title: "Board", Connection: "eu", Tiles: []config.Tile{{Chart: "c1"}, {Chart: "c2", Size: "tall"}}}}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestMoveInAndOut(t *testing.T) {
	t.Parallel()
	f, root := opened(t)
	kept(t, f)
	var paths []string
	for _, item := range f.Plan() {
		paths = append(paths, item.Path)
		if item.Problem != "" || item.Renamed != (item.ID == "q1") {
			t.Errorf("planned %+v", item)
		}
	}
	want := []string{"queries/revenue-q3.sql", "queries/revenue-q3-2.sql", "queries/now.sql", "queries/both.sql", "charts/one.json", "charts/two.json", "dashboards/board.json"}
	if !slices.Equal(paths, want) {
		t.Errorf("planned %v", paths)
	}
	if len(files(t, root)) != 0 {
		t.Error("a plan wrote something")
	}
	if _, _, _, err := f.MoveIn(Choice{}); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "Give shop a kind") {
		t.Errorf("a move with no kind for shop: %v", err)
	}
	moved, left, ids, err := f.MoveIn(Choice{Kinds: map[string]string{"shop": "web shop"}})
	if err != nil || moved != 7 || left != 0 || ids["c2"] != "charts/two.json" {
		t.Fatalf("moved %d, left %d, %v, %v", moved, left, ids, err)
	}
	if got := text(t, root, "queries/both.sql"); !strings.Contains(got, "-- engine: across\n") {
		t.Errorf("the query across connections is %q", got)
	}
	slices.Sort(want)
	if got := files(t, root); !slices.Equal(got, want) {
		t.Errorf("wrote %v", got)
	}
	for _, p := range want {
		// No connection's name, host, or login is in any file.
		for _, secret := range []string{"example.com", `"eu"`, "shop.", ": me\n", "5432"} {
			if strings.Contains(text(t, root, p), secret) {
				t.Errorf("%s holds %q:\n%s", p, secret, text(t, root, p))
			}
		}
	}
	cfg := f.config.Config()
	shop, _ := cfg.Connection("shop")
	if len(cfg.SavedQueries)+len(cfg.Charts)+len(cfg.Dashboards) != 0 || shop.Kind != "web shop" {
		t.Errorf("the config file still holds %+v", cfg)
	}
	list := f.List()
	if d := list.Dashboards[0]; len(d.Tiles) != 2 || d.Tiles[1].Chart != "charts/two.json" || d.Tiles[1].Size != "tall" {
		t.Errorf("the dashboard is %+v", d)
	}

	before := files(t, root)
	if moved, err = f.MoveOut(); err != nil || moved != 7 {
		t.Fatalf("moved %d back, %v", moved, err)
	}
	cfg = f.config.Config()
	if cfg.SavedFolder != "" || len(cfg.SavedQueries) != 4 || len(cfg.Charts) != 2 || len(cfg.Dashboards) != 1 {
		t.Fatalf("the config file holds %+v", cfg)
	}
	d := cfg.Dashboards[0]
	if len(d.Tiles) != 2 || d.Connection != "eu" || d.Tiles[0].Chart != cfg.Charts[0].ID {
		t.Errorf("the dashboard came back as %+v", d)
	}
	for _, q := range cfg.SavedQueries {
		// billing is two connections' kind here, so its query comes back as every connection's.
		if want := map[string]string{"revenue q3": "shop"}[q.Name]; q.Connection != want {
			t.Errorf("%s came back on %q", q.Name, q.Connection)
		}
		if q.Across != (q.Name == "Both") {
			t.Errorf("%s came back across connections: %v", q.Name, q.Across)
		}
	}
	if !slices.Equal(files(t, root), before) {
		t.Error("moving back touched the folder")
	}
}

func TestMoveInBesideAndLeft(t *testing.T) {
	t.Parallel()
	f, root := opened(t)
	kept(t, f)
	write(t, root, "queries/now.sql", "SELECT 'theirs'\n")
	write(t, root, "charts/Two.json", "theirs")
	every := []string{"shop"}
	plan := f.Plan()
	now, two := plan[2], plan[5]
	if now.Problem != "now.sql is already there." || now.Beside != "queries/now-2.sql" || two.Beside != "charts/two-2.json" {
		t.Errorf("planned %+v and %+v", now, two)
	}
	moved, left, _, err := f.MoveIn(Choice{Every: every})
	// The chart that stays keeps its dashboard and the dashboard's other chart.
	if err != nil || moved != 3 || left != 4 {
		t.Fatalf("moved %d, left %d, %v", moved, left, err)
	}
	if cfg := f.config.Config(); len(cfg.Charts) != 2 || len(cfg.Dashboards) != 1 || len(cfg.SavedQueries) != 1 {
		t.Errorf("the config file holds %+v", cfg)
	}
	moved, left, _, err = f.MoveIn(Choice{Every: every, Beside: []string{"q3", "c2"}})
	if err != nil || moved != 4 || left != 0 {
		t.Fatalf("moved %d, left %d, %v", moved, left, err)
	}
	if text(t, root, "queries/now.sql") != "SELECT 'theirs'\n" || text(t, root, "charts/Two.json") != "theirs" {
		t.Error("a file that was there was written over")
	}
}

// A move that fails halfway leaves the folder and the config file as they were, and one cut short by a crash is taken
// up where it stopped.
func TestMoveInFails(t *testing.T) {
	t.Parallel()
	f, root := opened(t)
	kept(t, f)
	choice := Choice{Every: []string{"shop"}}
	unchanged := func(when string, want ...string) {
		t.Helper()
		if cfg := f.config.Config(); len(cfg.SavedQueries) != 4 || len(cfg.Charts) != 2 || len(cfg.Dashboards) != 1 {
			t.Errorf("%s, the config file holds %+v", when, cfg)
		}
		if got := files(t, root); !slices.Equal(got, want) {
			t.Errorf("%s, the folder holds %v", when, got)
		}
	}
	if os.Geteuid() > 0 {
		// refused is a move while dir takes no new file.
		refused := func(dir string) error {
			t.Helper()
			if err := os.Chmod(dir, 0o555); err != nil {
				t.Fatal(err)
			}
			_, _, _, err := f.MoveIn(choice)
			if err := os.Chmod(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			return err
		}
		// The dashboard is written last, so five files are there when it fails.
		dashboards := filepath.Join(root, "dashboards")
		if err := os.Mkdir(dashboards, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := refused(dashboards); !errors.Is(err, ErrUnavailable) || !strings.Contains(err.Error(), "dashboards/") {
			t.Fatalf("the move: %v", err)
		}
		unchanged("after a write that failed")
		// The files are written and then the config file cannot be.
		if err := refused(filepath.Dir(f.config.Path())); err == nil {
			t.Fatal("the move went through")
		}
		unchanged("after a config file that could not be written")
	}

	// A crash between the two leaves files that say what the config file does.
	write(t, root, "queries/now.sql", "SELECT now()\n")
	write(t, root, "queries/revenue-q3.sql", "-- dbselect: 1\n-- name: Revenue: Q3\n-- engine: postgresql\n-- kind: billing\n\nSELECT 1\n")
	list := f.List()
	if list.Queries[0].Name != "now" {
		t.Fatalf("read %+v", list.Queries)
	}
	write(t, root, "queries/now.sql", "-- dbselect: 1\n-- name: Now\n\nSELECT now()\n")
	if moved, left, _, err := f.MoveIn(choice); err != nil || moved != 7 || left != 0 {
		t.Errorf("moved %d, left %d, %v", moved, left, err)
	}
	if got := files(t, root); len(got) != 7 {
		t.Errorf("the folder holds %v", got)
	}
}

// A file that says the same for other connections is not the item's own: taking it would offer the query on more, or
// on others, than was chosen.
func TestMoveInKeepsToWhatWasChosen(t *testing.T) {
	t.Parallel()
	f, root := opened(t)
	kept(t, f)
	write(t, root, "queries/revenue-q3.sql", "-- dbselect: 1\n-- name: Revenue: Q3\n-- engine: postgresql\n\nSELECT 1\n")
	if item := f.Plan()[0]; item.Problem == "" || item.Beside != "queries/revenue-q3-2.sql" {
		t.Errorf("planned %+v", item)
	}
	if _, left, _, err := f.MoveIn(Choice{Every: []string{"shop"}}); err != nil || left != 1 {
		t.Errorf("left %d, %v", left, err)
	}
}

func TestSet(t *testing.T) {
	t.Parallel()
	f, _ := opened(t)
	base := t.TempDir()
	write(t, base, "file", "x")
	for name, test := range map[string]struct {
		path    string
		create  bool
		problem string
	}{
		"not a full path": {"here", false, "not a full path"},
		"not there":       {filepath.Join(base, "new"), false, "There is no folder at"},
		"a file":          {filepath.Join(base, "file"), false, "is a file"},
		"made":            {filepath.Join(base, "made", "deep"), true, ""},
		"none":            {"", false, ""},
	} {
		t.Run(name, func(t *testing.T) {
			err := f.Set(test.path, test.create)
			if (err == nil) != (test.problem == "") || err != nil && !strings.Contains(err.Error(), test.problem) {
				t.Errorf("set %q: %v", test.path, err)
			}
			if err == nil && f.Root() != test.path {
				t.Errorf("the folder is %q", f.Root())
			}
		})
	}
}
