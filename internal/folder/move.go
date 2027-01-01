package folder

import (
	"crypto/rand"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/engine"
)

// Item is one thing the config file keeps, and the file it would become.
type Item struct {
	// ID is its id in the config file.
	ID, Name, Connection string
	// Path is the file it becomes.
	Path string
	// Problem is why it stays in the config file, unless it is written Beside.
	Problem string
	// Beside is the free path it could take where Path is another file's.
	Beside string
	// Renamed reports a name a file cannot bear, which is then kept inside the file alone.
	Renamed bool

	query     *config.SavedQuery
	chart     *config.Chart
	dashboard *config.Dashboard
	// there is the file that already holds the same: a move that was cut short is taken up by it.
	there bool
}

// Choice is what a move takes.
type Choice struct {
	// IDs are the items moved; none is all of them.
	IDs []string
	// Kinds are the words given to connections that had none, by the connection's name.
	Kinds map[string]string
	// Every names the connections whose files are for every connection of their engine.
	Every []string
	// Beside are the items written beside the file that has their name.
	Beside []string
}

// Set chooses the folder, or with an empty path none. create makes one that is not there.
func (f *Folder) Set(root string, create bool) error {
	root = strings.TrimSpace(root)
	if root != "" {
		if !filepath.IsAbs(root) {
			return refuse(ErrInvalid, "%q is not a full path.", root)
		}
		root = filepath.Clean(root)
		if create {
			if err := os.MkdirAll(root, 0o755); err != nil {
				return refuse(ErrInvalid, "The folder was not created: %v.", reason(err))
			}
		}
		dir, err := os.OpenRoot(root)
		if err != nil {
			return refuse(ErrInvalid, "%s", missing(root, err))
		}
		_ = dir.Close()
	}
	_, err := f.config.Update(func(c *config.Config) error {
		c.SavedFolder = root
		return nil
	})
	return err
}

// InRepository reports a folder in a Git repository, by the .git it or a folder over it holds.
func InRepository(root string) bool {
	for {
		if _, err := os.Lstat(filepath.Join(root, ".git")); err == nil {
			return true
		}
		up := filepath.Dir(root)
		if up == root {
			return false
		}
		root = up
	}
}

// Plan is what a move of everything in the config file would write, as the folder is now.
func (f *Folder) Plan() []Item {
	cfg := f.config.Config()
	return plan(cfg, f.List(), func(connection string, file File) bool {
		conn, ok := cfg.Connection(connection)
		return !ok || file.Engine == conn.EngineOf() && (conn.Kind == "" || strings.EqualFold(file.Kind, conn.Kind))
	})
}

// plan is each item's file. meant reports a file that is for what the item's is to be for: one that says the same and
// is meant so is the item's own, written by a move that was cut short, and any other is in its way.
func plan(cfg config.Config, list Listing, meant func(connection string, file File) bool) []Item {
	taken := map[string]string{}
	for _, q := range list.Queries {
		taken[folded(q.Path)] = q.Path
	}
	for _, c := range list.Charts {
		taken[folded(c.Path)] = c.Path
	}
	for _, d := range list.Dashboards {
		taken[folded(d.Path)] = d.Path
	}
	given := map[string]bool{}
	next := func(p string) string {
		ext := path.Ext(p)
		for n := 2; ; n++ {
			other := fmt.Sprintf("%s-%d%s", strings.TrimSuffix(p, ext), n, ext)
			if taken[folded(other)] == "" && !given[folded(other)] {
				return other
			}
		}
	}
	var out []Item
	add := func(item Item, dir, ext string, same func(p string) bool) {
		item.Renamed = strings.ContainsAny(item.Name, illegal)
		p, err := list.pathOf(dir, ext, item.Name, "")
		if err != nil {
			item.Problem = err.Error()
			out = append(out, item)
			return
		}
		item.Path = p
		if given[folded(p)] {
			// Two of the config file's own make one name: the later is numbered.
			item.Path = next(p)
		}
		if there := taken[folded(item.Path)]; there != "" {
			if same(there) {
				item.Path, item.there = there, true
			} else {
				item.Problem = path.Base(there) + " is already there."
				item.Beside = next(item.Path)
				given[folded(item.Beside)] = true
			}
		}
		given[folded(item.Path)] = true
		out = append(out, item)
	}
	for _, q := range cfg.SavedQueries {
		add(Item{ID: q.ID, Name: q.Name, Connection: q.Connection, query: &q}, queriesDir, queryExt, func(p string) bool {
			return slices.ContainsFunc(list.Queries, func(o Query) bool {
				return o.Path == p && o.State == Read && o.Name == strings.TrimSpace(q.Name) && o.SQL == withLF(q.SQL) && meant(q.Connection, o.File) &&
					(o.Engine == dbselectv1.Engine_ENGINE_ACROSS) == q.Across
			})
		})
	}
	ids := map[string]string{}
	for _, c := range cfg.Charts {
		add(Item{ID: c.ID, Name: c.Title, Connection: c.Connection, chart: &c}, chartsDir, jsonExt, func(p string) bool {
			return slices.ContainsFunc(list.Charts, func(o Chart) bool {
				return o.Path == p && o.State == Read && sameChart(o.Chart, c) && meant(c.Connection, o.File)
			})
		})
		if last := out[len(out)-1]; last.there {
			ids[c.ID] = last.Path
		}
	}
	for _, d := range cfg.Dashboards {
		add(Item{ID: d.ID, Name: d.Title, Connection: d.Connection, dashboard: &d}, dashboardsDir, jsonExt, func(p string) bool {
			return slices.ContainsFunc(list.Dashboards, func(o Dashboard) bool {
				return o.Path == p && o.State == Read && o.Title == strings.TrimSpace(d.Title) && o.Refresh == d.Refresh &&
					slices.Equal(o.Tiles, retiled(d, ids).Tiles) && meant(d.Connection, o.File)
			})
		})
	}
	return out
}

func sameChart(a, b config.Chart) bool {
	x, errX := chartBytes(a, "", "", nil)
	y, errY := chartBytes(b, "", "", nil)
	return errX == nil && errY == nil && slices.Equal(x, y)
}

// retiled is the dashboard with each chart that has a new id named by it.
func retiled(d config.Dashboard, ids map[string]string) config.Dashboard {
	d.Tiles = slices.Clone(d.Tiles)
	for i, t := range d.Tiles {
		if id, ok := ids[t.Chart]; ok {
			d.Tiles[i].Chart = id
		}
	}
	return d
}

// MoveIn writes what the config file keeps as files, and takes from the config file what was written, all or nothing.
// What the choice leaves, or what a file is in the way of, stays in the config file. ids are the new id of each chart
// moved, by its old.
func (f *Folder) MoveIn(choice Choice) (moved, left int, ids map[string]string, err error) {
	cfg, list := f.config.Config(), f.List()
	switch list.Status {
	case Unused:
		return 0, 0, nil, refuse(ErrUnavailable, "No folder is set.")
	case Missing:
		return 0, 0, nil, refuse(ErrUnavailable, "%s", strings.Join(list.Notes, " "))
	}
	placeOf := func(connection string) (Place, error) {
		conn, ok := cfg.Connection(connection)
		if !ok {
			return Place{}, nil
		}
		place := Place{Engine: conn.EngineOf()}
		if slices.Contains(choice.Every, connection) {
			return place, nil
		}
		if place.Kind = strings.TrimSpace(choice.Kinds[connection]); place.Kind == "" {
			place.Kind = conn.Kind
		}
		if place.Kind == "" {
			return Place{}, refuse(ErrInvalid, "Give %s a kind, or tick Every connection.", connection)
		}
		return place, place.check()
	}
	items := plan(cfg, list, func(connection string, file File) bool {
		place, err := placeOf(connection)
		return err == nil && file.Engine == place.Engine && strings.EqualFold(file.Kind, place.Kind)
	})
	going := map[string]bool{}
	for i, item := range items {
		if item.Problem != "" && item.Beside != "" && slices.Contains(choice.Beside, item.ID) {
			items[i].Path, items[i].Problem = item.Beside, ""
		}
		going[item.ID] = items[i].Problem == "" && (len(choice.IDs) == 0 || slices.Contains(choice.IDs, item.ID))
	}
	settleTogether(items, going)

	ids = map[string]string{}
	var changes []change
	for _, item := range items {
		if !going[item.ID] {
			left++
			continue
		}
		moved++
		if item.chart != nil {
			ids[item.ID] = item.Path
		}
		place, err := placeOf(item.Connection)
		if err != nil {
			return 0, 0, nil, err
		}
		if item.there {
			continue
		}
		if item.query != nil && item.query.Across {
			place.Engine = dbselectv1.Engine_ENGINE_ACROSS
		}
		var data []byte
		name := engine.Name(place.Engine)
		switch {
		case item.query != nil:
			data = queryText{name: strings.TrimSpace(item.Name), engine: name, kind: place.Kind, sql: item.query.SQL}.bytes(stemOfPath(item.Path))
		case item.chart != nil:
			data, err = chartBytes(*item.chart, name, place.Kind, nil)
		default:
			data, err = dashboardBytes(retiled(*item.dashboard, ids), name, place.Kind, nil)
		}
		if err == nil {
			_, err = checked(item.Path, data)
		}
		if err != nil {
			return 0, 0, nil, refuse(ErrInvalid, "%q was not moved, and nothing was: %v", item.Name, err)
		}
		changes = append(changes, change{path: item.Path, data: data})
	}
	undo, err := f.writeUndoable(changes...)
	if err != nil {
		return 0, 0, nil, err
	}
	_, err = f.config.Update(func(c *config.Config) error {
		for _, item := range items {
			if going[item.ID] && !item.in(*c) {
				return refuse(ErrChanged, "The config file changed while %q was being moved: try again.", item.Name)
			}
		}
		c.SavedQueries = slices.DeleteFunc(c.SavedQueries, func(q config.SavedQuery) bool { return going[q.ID] })
		c.Charts = slices.DeleteFunc(c.Charts, func(o config.Chart) bool { return going[o.ID] })
		c.Dashboards = slices.DeleteFunc(c.Dashboards, func(d config.Dashboard) bool { return going[d.ID] })
		for i, conn := range c.Connections {
			if kind := strings.TrimSpace(choice.Kinds[conn.Name]); kind != "" && !slices.Contains(choice.Every, conn.Name) {
				c.Connections[i].Kind = kind
			}
		}
		return nil
	})
	if err != nil {
		undo()
		return 0, 0, nil, err
	}
	return moved, left, ids, nil
}

// in reports the item in c as it was when the move began.
func (i Item) in(c config.Config) bool {
	switch {
	case i.query != nil:
		return slices.Contains(c.SavedQueries, *i.query)
	case i.chart != nil:
		return slices.ContainsFunc(c.Charts, func(o config.Chart) bool { return reflect.DeepEqual(o, *i.chart) })
	}
	return slices.ContainsFunc(c.Dashboards, func(o config.Dashboard) bool { return reflect.DeepEqual(o, *i.dashboard) })
}

// settleTogether keeps a dashboard and its charts in one place: where one of them stays, all of them do.
func settleTogether(items []Item, going map[string]bool) {
	for again := true; again; {
		again = false
		for _, item := range items {
			if item.dashboard == nil {
				continue
			}
			together := append([]string{item.ID}, tileCharts(*item.dashboard)...)
			if slices.ContainsFunc(together, func(id string) bool { return !going[id] }) {
				for _, id := range together {
					again = again || going[id]
					going[id] = false
				}
			}
		}
	}
}

func tileCharts(d config.Dashboard) []string {
	out := make([]string, len(d.Tiles))
	for i, t := range d.Tiles {
		out[i] = t.Chart
	}
	return out
}

// Stays are the files MoveOut cannot take into the config file.
func (l Listing) Stays() []File {
	var out []File
	for _, q := range l.Queries {
		if q.State != Read {
			out = append(out, q.File)
		}
	}
	for _, c := range l.Charts {
		if c.State != Read || len(c.Connections) == 0 {
			out = append(out, c.File)
		}
	}
	for _, d := range l.Dashboards {
		if d.State != Read || len(d.Connections) == 0 {
			out = append(out, d.File)
		}
	}
	return out
}

// MoveOut copies what the folder holds into the config file, which then names no folder. The files stay as they are.
// A query of a kind one connection here has becomes that connection's, and any other every connection's. A chart is
// one connection's in the config file, so it becomes the first's of those it is for, and stays a file with none.
func (f *Folder) MoveOut() (moved int, err error) {
	list := f.List()
	switch list.Status {
	case Unused:
		return 0, refuse(ErrUnavailable, "No folder is set.")
	case Missing:
		return 0, refuse(ErrUnavailable, "%s", strings.Join(list.Notes, " "))
	}
	_, err = f.config.Update(func(c *config.Config) error {
		moved = 0
		c.SavedFolder = ""
		for _, q := range list.Queries {
			if q.State != Read {
				continue
			}
			moved++
			saved := config.SavedQuery{ID: rand.Text(), Name: q.Name, Across: q.Engine == dbselectv1.Engine_ENGINE_ACROSS, SQL: q.SQL}
			if q.Kind != "" && len(q.Connections) == 1 {
				saved.Connection = q.Connections[0]
			}
			c.SavedQueries = append(c.SavedQueries, saved)
		}
		type copied struct{ chart, connection string }
		ids := map[copied]string{}
		copyFor := func(chart Chart, connection string) string {
			key := copied{chart.Path, connection}
			if ids[key] == "" {
				ids[key] = rand.Text()
				saved := chart.Chart
				saved.ID, saved.Connection = ids[key], connection
				c.Charts = append(c.Charts, saved)
			}
			return ids[key]
		}
		for _, d := range list.Dashboards {
			if d.State != Read || len(d.Connections) == 0 {
				continue
			}
			moved++
			saved := d.Dashboard
			saved.ID, saved.Connection, saved.Tiles = rand.Text(), d.Connections[0], nil
			for _, t := range d.Tiles {
				i := slices.IndexFunc(list.Charts, func(o Chart) bool { return o.Path == t.Chart && o.State == Read })
				if i >= 0 && slices.Contains(list.Charts[i].Connections, saved.Connection) {
					saved.Tiles = append(saved.Tiles, config.Tile{Chart: copyFor(list.Charts[i], saved.Connection), Size: t.Size})
				}
			}
			c.Dashboards = append(c.Dashboards, saved)
		}
		for _, chart := range list.Charts {
			if chart.State != Read || len(chart.Connections) == 0 {
				continue
			}
			moved++
			if !slices.ContainsFunc(slices.Collect(maps.Keys(ids)), func(k copied) bool { return k.chart == chart.Path }) {
				copyFor(chart, chart.Connections[0])
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return moved, nil
}

// SetKind gives a saved connection a kind, or takes it away. No file is written.
func (f *Folder) SetKind(connection, kind string) error {
	_, err := f.config.Update(func(c *config.Config) error {
		i := slices.IndexFunc(c.Connections, func(o config.Connection) bool { return o.Name == connection })
		if i < 0 {
			return refuse(ErrInvalid, "No saved connection is named %q.", connection)
		}
		c.Connections[i].Kind = strings.TrimSpace(kind)
		return nil
	})
	return err
}
