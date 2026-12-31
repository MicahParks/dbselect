package folder

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/config"
)

var postgres = Place{Kind: "billing", Engine: dbselectv1.Engine_ENGINE_POSTGRESQL}

func bar(title string) config.Chart {
	return config.Chart{Title: title, SQL: "SELECT 1", ChartSpec: config.ChartSpec{Type: config.ChartBar, X: "a", Y: []string{"b"}}}
}

// opened is a folder and the config beside it, with two connections of the kind billing and one of none.
func opened(t *testing.T) (*Folder, string) {
	t.Helper()
	cfg := config.Default()
	cfg.SavedFolder = t.TempDir()
	cfg.Connections = []config.Connection{
		{Name: "eu", Engine: "postgresql", Host: "eu.example.com", Port: 5432, Database: "app", Username: "me", Kind: "billing"},
		{Name: "us", Engine: "postgresql", Host: "us.example.com", Port: 5432, Database: "app", Username: "me", Kind: "Billing"},
		{Name: "shop", Engine: "mysql", Host: "shop.example.com", Port: 3306, Database: "app", Username: "me"},
	}
	return New(config.New(filepath.Join(t.TempDir(), "config.json"), cfg)), cfg.SavedFolder
}

func write(t *testing.T, root, p, text string) {
	t.Helper()
	p = filepath.Join(root, filepath.FromSlash(p))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func text(t *testing.T, root, p string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(p)))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// files is every file under root, those with a dot first among them.
func files(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(root, p)
			out = append(out, filepath.ToSlash(rel))
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestQueries(t *testing.T) {
	t.Parallel()
	f, root := opened(t)
	made, err := f.CreateQuery("Monthly revenue", "SELECT 1", Place{Subfolder: "finance", Kind: "billing", Engine: dbselectv1.Engine_ENGINE_POSTGRESQL})
	if err != nil {
		t.Fatal(err)
	}
	if made.Path != "queries/finance/monthly-revenue.sql" || !slices.Equal(made.Connections, []string{"eu", "us"}) {
		t.Errorf("made %+v", made)
	}
	if got := text(t, root, made.Path); got != "-- dbselect: 1\n-- name: Monthly revenue\n-- engine: postgresql\n-- kind: billing\n\nSELECT 1\n" {
		t.Errorf("wrote\n%s", got)
	}
	_, err = f.CreateQuery("Monthly: Revenue", "SELECT 2", Place{Subfolder: "Finance"})
	if !errors.Is(err, ErrExists) {
		t.Errorf("a second file of the name: %v", err)
	}

	// Saving what did not change writes nothing.
	old := time.Now().Add(-time.Hour)
	full := filepath.Join(root, filepath.FromSlash(made.Path))
	if err := os.Chtimes(full, old, old); err != nil {
		t.Fatal(err)
	}
	if _, err := f.UpdateQuery(made.Path, made.Revision, made.Name, made.SQL); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(full); err != nil || !info.ModTime().Equal(old) {
		t.Errorf("the file was written again: %v, %v", info, err)
	}

	next, err := f.UpdateQuery(made.Path, made.Revision, "Revenue", "SELECT 3")
	if err != nil || next.Path != made.Path || next.Name != "Revenue" || next.SQL != "SELECT 3" {
		t.Fatalf("updated to %+v, %v", next, err)
	}
	if _, err := f.UpdateQuery(made.Path, made.Revision, "Revenue", "SELECT 4"); !errors.Is(err, ErrChanged) {
		t.Errorf("an update over a revision that is gone: %v", err)
	}
	if err := f.DeleteQuery(made.Path, made.Revision); !errors.Is(err, ErrChanged) {
		t.Errorf("a delete over a revision that is gone: %v", err)
	}
	if err := f.DeleteQuery(made.Path, ""); !errors.Is(err, ErrChanged) {
		t.Errorf("a delete with no revision: %v", err)
	}

	moved, err := f.MoveQuery(next.Path, next.Revision, "Yearly revenue", "")
	if err != nil || moved.Path != "queries/yearly-revenue.sql" || moved.Name != "Yearly revenue" || moved.SQL != "SELECT 3" {
		t.Fatalf("moved to %+v, %v", moved, err)
	}
	if got := files(t, root); !slices.Equal(got, []string{moved.Path}) {
		t.Errorf("the folder holds %v", got)
	}
	if err := f.DeleteQuery(moved.Path, moved.Revision); err != nil || len(files(t, root)) != 0 {
		t.Errorf("after the delete: %v, %v", files(t, root), err)
	}
}

// A file written by hand is a query of its name, and stays without a head until there is something to say in one.
func TestQueryByHand(t *testing.T) {
	t.Parallel()
	f, root := opened(t)
	write(t, root, "queries/top_customers.sql", "select 1\r\nfrom t\r\n")
	q := f.List().Queries[0]
	if q.Name != "top_customers" || q.SQL != "select 1\nfrom t" || !slices.Equal(q.Connections, []string{"eu", "us", "shop"}) {
		t.Errorf("read %+v", q)
	}
	if _, err := f.UpdateQuery(q.Path, q.Revision, q.Name, "select 2"); err != nil {
		t.Fatal(err)
	}
	if got := text(t, root, q.Path); got != "select 2\n" {
		t.Errorf("wrote %q", got)
	}
}

func TestChangedOutside(t *testing.T) {
	t.Parallel()
	f, root := opened(t)
	q, err := f.CreateQuery("A", "SELECT 1", postgres)
	if err != nil {
		t.Fatal(err)
	}
	// The same size within the same tick of the clock: only the bytes tell them apart.
	write(t, root, q.Path, strings.Replace(text(t, root, q.Path), "SELECT 1", "SELECT 2", 1))
	if now := f.List().Queries[0]; now.SQL != "SELECT 2" || now.Revision == q.Revision {
		t.Errorf("the list still reads %q", now.SQL)
	}
	if _, err := f.UpdateQuery(q.Path, q.Revision, q.Name, "SELECT 3"); !errors.Is(err, ErrChanged) {
		t.Errorf("saving over it: %v", err)
	}
	if got := text(t, root, q.Path); !strings.Contains(got, "SELECT 2") {
		t.Errorf("it was overwritten:\n%s", got)
	}
	if err := os.Rename(filepath.Join(root, "queries", "a.sql"), filepath.Join(root, "queries", "b.sql")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.UpdateQuery(q.Path, q.Revision, q.Name, "SELECT 3"); !errors.Is(err, ErrNotFound) {
		t.Errorf("saving a file renamed outside: %v", err)
	}
	if now := f.List().Queries; len(now) != 1 || now[0].Path != "queries/b.sql" || now[0].Name != "A" {
		t.Errorf("listed %+v", now)
	}
	if err := os.Remove(filepath.Join(root, "queries", "b.sql")); err != nil {
		t.Fatal(err)
	}
	if now := f.List().Queries; len(now) != 0 {
		t.Errorf("listed %+v", now)
	}
}

// A file that could not be read whole is left alone until its text is mended, and one of a later format always.
func TestMending(t *testing.T) {
	t.Parallel()
	f, root := opened(t)
	const conflict = "-- dbselect: 1\n-- name: A\n-- owner: me\n\n<<<<<<< HEAD\nSELECT 1\n=======\nSELECT 2\n>>>>>>> main\n"
	write(t, root, "queries/a.sql", conflict)
	write(t, root, "queries/newer.sql", "-- dbselect: 9\n-- name: N\n\nSELECT 1\n")
	write(t, root, "charts/a.json", "{\n<<<<<<< HEAD\n")
	list := f.List()
	a, newer, chart := list.Queries[0], list.Queries[1], list.Charts[0]
	if a.State != Conflict || a.Name != "a" || a.SQL+"\n" != conflict {
		t.Errorf("read %+v", a)
	}
	if _, err := f.UpdateQuery(a.Path, a.Revision, a.Name, strings.Replace(a.SQL, "<<<<<<< HEAD\n", "", 1)); !errors.Is(err, ErrInvalid) {
		t.Errorf("a text with a mark left: %v", err)
	}
	if text(t, root, a.Path) != conflict {
		t.Error("the file was written over")
	}
	mended, err := f.UpdateQuery(a.Path, a.Revision, a.Name, "-- dbselect: 1\n-- name: A\n-- owner: me\n\nSELECT 2")
	if err != nil || mended.State != Read || mended.Name != "A" || mended.SQL != "SELECT 2" || !strings.Contains(text(t, root, a.Path), "-- owner: me\n") {
		t.Errorf("mended to %+v, %v", mended, err)
	}
	if _, err := f.UpdateQuery(newer.Path, newer.Revision, newer.Name, "SELECT 2"); !errors.Is(err, ErrInvalid) {
		t.Errorf("saving a later format: %v", err)
	}
	c := bar("A")
	c.ID = chart.Path
	if _, err := f.UpdateChart(chart.Revision, c); !errors.Is(err, ErrInvalid) {
		t.Errorf("saving over a chart that cannot be read: %v", err)
	}
	if text(t, root, chart.Path) != "{\n<<<<<<< HEAD\n" {
		t.Error("the chart was written over")
	}
}

func TestHostileFolder(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("another system cannot hold these files")
	}
	f, root := opened(t)
	outside := t.TempDir()
	write(t, outside, "secret.sql", "SELECT 'secret'")
	link := func(to, from string) {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, from)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(to, filepath.Join(root, from)); err != nil {
			t.Fatal(err)
		}
	}
	link(filepath.Join(outside, "secret.sql"), "queries/file.sql")
	link(outside, "queries/folder")
	link(outside, "charts")
	write(t, root, ".git/HEAD", "ref")
	link("../.git", "queries/within")
	write(t, root, "queries/large.sql", strings.Repeat("-", maxFile+1))
	write(t, root, "queries/Same.sql", "SELECT 1")
	write(t, root, "queries/same.sql", "SELECT 2")
	write(t, root, "queries/a:b.sql", "SELECT 3")
	write(t, root, "queries/.hidden.sql", "SELECT 4")
	write(t, root, "queries/.git/x.sql", "SELECT 5")
	write(t, root, "queries/note.txt", "nothing")
	write(t, root, "elsewhere.sql", "SELECT 6")
	write(t, root, "queries/1/2/3/4/5/6/7/8/deep.sql", "SELECT 7")

	list := f.List()
	got := map[string]Query{}
	for _, q := range list.Queries {
		got[q.Path] = q
		if strings.Contains(q.SQL, "secret") {
			t.Errorf("read %s from outside the folder", q.Path)
		}
	}
	for p, want := range map[string]struct {
		state   State
		problem string
	}{
		"queries/file.sql":  {Unread, "link"},
		"queries/large.sql": {Unread, "larger than 1 MB"},
		"queries/Same.sql":  {Read, ""},
		"queries/same.sql":  {Read, "Same.sql"},
		"queries/a:b.sql":   {Read, "Windows"},
	} {
		if q, ok := got[p]; !ok || q.State != want.state || !strings.Contains(q.Problem, want.problem) || (q.Problem == "") != (want.problem == "") {
			t.Errorf("%s: %+v", p, q)
		}
	}
	if len(got) != 5 || len(list.Charts) != 0 {
		t.Errorf("listed %v and %v", got, list.Charts)
	}
	notes := strings.Join(list.Notes, "\n")
	for _, want := range []string{"queries/folder was not read", "charts is not a folder", "8 deep"} {
		if !strings.Contains(notes, want) {
			t.Errorf("no note says %q:\n%s", want, notes)
		}
	}
	// No id names a file that is not listed, and no write goes through a link.
	for _, id := range []string{"elsewhere.sql", "queries/../elsewhere.sql", "../" + filepath.Base(outside) + "/secret.sql", filepath.Join(outside, "secret.sql"), "queries/folder/secret.sql", "queries/note.txt"} {
		if _, err := f.UpdateQuery(id, revisionOf([]byte("SELECT 'secret'")), "x", "SELECT 0"); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s: %v", id, err)
		}
	}
	if _, err := f.CreateChart(bar("Out"), postgres); err == nil || len(files(t, outside)) != 1 {
		t.Errorf("a chart was written through a link: %v, %v", err, files(t, outside))
	}
	for _, sub := range []string{"../up", ".git", "within", "within/hooks", "a:b", "con", "1/2/3/4/5/6/7/8"} {
		if _, err := f.CreateQuery("New", "SELECT 1", Place{Subfolder: sub}); !errors.Is(err, ErrInvalid) {
			t.Errorf("subfolder %q: %v", sub, err)
		}
	}
	file := got["queries/file.sql"]
	if err := f.DeleteQuery(file.Path, file.Revision); err == nil {
		t.Error("a link was deleted")
	}
}

func TestLimits(t *testing.T) {
	t.Parallel()
	f, root := opened(t)
	for i := range maxFiles + 3 {
		write(t, root, fmt.Sprintf("queries/%d/%d.sql", i%7, i), "SELECT 1")
	}
	list := f.List()
	if len(list.Queries) != maxFiles || len(list.Notes) != 1 || !strings.Contains(list.Notes[0], "5000") {
		t.Errorf("read %d files: %v", len(list.Queries), list.Notes)
	}
}

func TestFolderStatus(t *testing.T) {
	t.Parallel()
	f, root := opened(t)
	q, err := f.CreateQuery("A", "SELECT 1", postgres)
	if err != nil {
		t.Fatal(err)
	}
	if status := f.List().Status; status != Ready {
		t.Errorf("status %d", status)
	}
	if os.Geteuid() > 0 {
		for _, dir := range []string{root, filepath.Join(root, "queries")} {
			if err := os.Chmod(dir, 0o555); err != nil {
				t.Fatal(err)
			}
		}
		if list := f.List(); list.Status != ReadOnly || len(list.Queries) != 1 {
			t.Errorf("a read-only folder: %+v", list)
		}
		if _, err := f.UpdateQuery(q.Path, q.Revision, q.Name, "SELECT 2"); !errors.Is(err, ErrUnavailable) || !strings.Contains(err.Error(), "may not write") {
			t.Errorf("saving in it: %v", err)
		}
		for _, dir := range []string{root, filepath.Join(root, "queries")} {
			if err := os.Chmod(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := os.Rename(root, root+"-away"); err != nil {
		t.Fatal(err)
	}
	if list := f.List(); list.Status != Missing || len(list.Notes) != 1 {
		t.Errorf("a missing folder: %+v", list)
	}
	if _, err := f.CreateQuery("B", "SELECT 1", postgres); !errors.Is(err, ErrUnavailable) {
		t.Errorf("saving in it: %v", err)
	}
	if _, err := os.Stat(root); err == nil {
		t.Error("the missing folder was made")
	}
}

// Two of the same start, each with a store of its own as two windows of two copies have, and one alone is kept.
func TestTwoWriters(t *testing.T) {
	t.Parallel()
	f, root := opened(t)
	q, err := f.CreateQuery("Counter", "0", postgres)
	if err != nil {
		t.Fatal(err)
	}
	const writers, turns = 4, 12
	var wg sync.WaitGroup
	for range writers {
		wg.Go(func() {
			other := New(f.config)
			for done := 0; done < turns; {
				now, err := other.query(q.Path)
				if err != nil {
					t.Error(err)
					return
				}
				var n int
				_, _ = fmt.Sscan(now.SQL, &n)
				_, err = other.UpdateQuery(now.Path, now.Revision, now.Name, fmt.Sprint(n+1))
				switch {
				case err == nil:
					done++
				case !errors.Is(err, ErrChanged):
					t.Error(err)
					return
				}
			}
		})
	}
	wg.Wait()
	if now, err := f.query(q.Path); err != nil || now.SQL != fmt.Sprint(writers*turns) {
		t.Errorf("counted to %q, %v: a write was lost", now.SQL, err)
	}
	if got := files(t, root); !slices.Equal(got, []string{q.Path}) {
		t.Errorf("left behind %v", got)
	}
}

func TestDashboards(t *testing.T) {
	t.Parallel()
	f, root := opened(t)
	first, err := f.CreateChart(bar("First"), postgres)
	if err != nil {
		t.Fatal(err)
	}
	second := bar("Second")
	second.ID = "unsaved"
	d, ids, err := f.CreateDashboard(config.Dashboard{Title: "Board", Tiles: []config.Tile{{Chart: first.Path, Size: "wide"}, {Chart: "unsaved"}}}, []config.Chart{second}, postgres)
	if err != nil {
		t.Fatal(err)
	}
	if ids["unsaved"] != "charts/second.json" || len(d.Tiles) != 2 || d.Tiles[1].Chart != "charts/second.json" {
		t.Errorf("made %+v, %v", d, ids)
	}
	if _, _, err := f.CreateDashboard(config.Dashboard{Title: "Other", Tiles: []config.Tile{{Chart: "in-the-config"}}}, nil, postgres); !errors.Is(err, ErrInvalid) {
		t.Errorf("a tile of a chart in the config file: %v", err)
	}

	// A chart renamed outside leaves its tile in the file, for whoever mends it.
	if err := os.Rename(filepath.Join(root, "charts", "second.json"), filepath.Join(root, "charts", "third.json")); err != nil {
		t.Fatal(err)
	}
	d.Refresh = "1m"
	d, _, err = f.UpdateDashboard(d.Revision, d.Dashboard, nil)
	if err != nil || len(d.Tiles) != 2 {
		t.Errorf("updated to %+v, %v", d, err)
	}
	// A chart deleted here takes its tile along.
	if err := f.DeleteChart(first.Path, first.Revision); err != nil {
		t.Fatal(err)
	}
	if d, err = f.Dashboard(d.Path); err != nil || len(d.Tiles) != 1 {
		t.Errorf("after the delete %+v, %v", d, err)
	}
	if got := files(t, root); !slices.Equal(got, []string{"charts/third.json", "dashboards/board.json"}) {
		t.Errorf("the folder holds %v", got)
	}
}

// A chart laid out by hand is written again only when it says something else.
func TestUpdateChart(t *testing.T) {
	t.Parallel()
	f, root := opened(t)
	const hand = `{"dbselect": 1, "x": "a", "y": ["b"], "type": "bar", "sql": "SELECT 1", "title": "A", "note": "ours"}`
	write(t, root, "charts/a.json", hand)
	c, err := f.Chart("charts/a.json")
	if err != nil || c.State != Read {
		t.Fatalf("%+v, %v", c, err)
	}
	if _, err := f.UpdateChart(c.Revision, c.Chart); err != nil || text(t, root, c.Path) != hand {
		t.Errorf("wrote %v\n%s", err, text(t, root, c.Path))
	}
	c.Stacked = true
	if _, err := f.UpdateChart(c.Revision, c.Chart); err != nil {
		t.Fatal(err)
	}
	if got := text(t, root, c.Path); !strings.Contains(got, `"stacked": true`) || !strings.HasSuffix(got, "  \"note\": \"ours\"\n}\n") {
		t.Errorf("wrote\n%s", got)
	}
}
