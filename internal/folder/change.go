package folder

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"unicode"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/engine"
)

// Place is where a new file goes, and which connections it is for.
type Place struct {
	// Subfolder is under queries, charts, or dashboards; empty is the top.
	Subfolder string
	// Kind and Engine are the file's own; empty is any.
	Kind   string
	Engine dbselectv1.Engine
}

func (p Place) check() error {
	if p.Kind != "" && !config.ValidKind(p.Kind) {
		return refuse(ErrInvalid, "%q is not a kind: %s.", p.Kind, config.KindRule)
	}
	return nil
}

// pathOf is the file a name makes in a subfolder of dir. A subfolder that is there under another case is that one.
func (l Listing) pathOf(dir, ext, name, subfolder string) (string, error) {
	noun := strings.TrimSuffix(dir, "s")
	if dir == queriesDir {
		noun = "query"
	}
	stem, err := stemOf(name, noun)
	if err != nil {
		return "", err
	}
	sub, err := subfolderOf(subfolder)
	if err != nil {
		return "", err
	}
	for _, there := range l.Subfolders {
		if folded(there) == folded(sub) {
			sub = there
		}
	}
	return path.Join(dir, sub, stem+ext), nil
}

// write makes the changes in the folder the config names now.
func (f *Folder) write(changes ...change) error {
	_, err := f.writeUndoable(changes...)
	return err
}

func (f *Folder) writeUndoable(changes ...change) (func(), error) {
	root := f.Root()
	if root == "" {
		return nil, refuse(ErrUnavailable, "No folder is set.")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.apply(root, changes)
}

// bytesOf is a listed file's bytes, where they are still the revision the caller read.
func (f *Folder) bytesOf(file File, revision string) ([]byte, error) {
	switch {
	case file.State == Newer:
		return nil, refuse(ErrInvalid, "A newer dbSelect wrote %s. Saving it here could drop what this version does not know.", file.Path)
	case file.State == Unread:
		return nil, refuse(ErrInvalid, "%s was not read, so it is not written over. %s", file.Path, file.Problem)
	case file.Revision != revision:
		return nil, refuse(ErrChanged, "%s changed on disk after it was read.", file.Path)
	}
	root, err := os.OpenRoot(f.Root())
	if err != nil {
		return nil, refuse(ErrUnavailable, "%s", missing(f.Root(), err))
	}
	defer func() { _ = root.Close() }()
	data, err := read(root, file.Path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, refuse(ErrNotFound, "%s is no longer in the folder.", file.Path)
	case err != nil:
		return nil, unwritten(file.Path, err)
	case revisionOf(data) != revision:
		return nil, refuse(ErrChanged, "%s changed on disk after it was read.", file.Path)
	}
	return data, nil
}

func gone(id string) error {
	return refuse(ErrNotFound, "%s is no longer in the folder.", id)
}

// checked is data where a later read finds in it what was written, and refuses it otherwise: Git's marks in the text,
// or a file past the size limit, would leave a file no version could open.
func checked(p string, data []byte) (any, error) {
	if len(data) > maxFile {
		return nil, refuse(ErrInvalid, "It is larger than 1 MB, the most a file in the folder holds.")
	}
	item := parse(p, data)
	var file File
	switch item := item.(type) {
	case Query:
		file = item.File
	case Chart:
		file = item.File
	case Dashboard:
		file = item.File
	}
	if file.State != Read {
		return nil, refuse(ErrInvalid, "%s", file.Problem)
	}
	return item, nil
}

func checkQuery(name, sql string) error {
	switch {
	case strings.TrimSpace(name) == "":
		return refuse(ErrInvalid, "A query needs a name.")
	case strings.ContainsFunc(name, unicode.IsControl):
		return refuse(ErrInvalid, "A name cannot hold a control character.")
	case strings.TrimSpace(sql) == "":
		return refuse(ErrInvalid, "There is no statement to save.")
	}
	return nil
}

func (f *Folder) query(id string) (Query, error) {
	queries := f.List().Queries
	i := slices.IndexFunc(queries, func(q Query) bool { return q.Path == id })
	if i < 0 {
		return Query{}, gone(id)
	}
	return queries[i], nil
}

func (f *Folder) CreateQuery(name, sql string, place Place) (Query, error) {
	if err := errors.Join(checkQuery(name, sql), place.check()); err != nil {
		return Query{}, err
	}
	name = strings.TrimSpace(name)
	p, err := f.List().pathOf(queriesDir, queryExt, name, place.Subfolder)
	if err != nil {
		return Query{}, err
	}
	data := queryText{name: name, engine: engine.Name(place.Engine), kind: place.Kind, sql: sql}.bytes(stemOfPath(p))
	if _, err := checked(p, data); err != nil {
		return Query{}, err
	}
	if err := f.write(change{path: p, data: data}); err != nil {
		return Query{}, err
	}
	return f.query(p)
}

// UpdateQuery writes a query's name and SQL over the revision the caller read, and nothing where neither changed. A
// file with Git's marks or a broken head was read as its whole text, so its whole text is what sql replaces, and only
// a text that can be read is taken.
func (f *Folder) UpdateQuery(id, revision, name, sql string) (Query, error) {
	q, err := f.query(id)
	if err != nil {
		return Query{}, err
	}
	was, err := f.bytesOf(q.File, revision)
	if err != nil {
		return Query{}, err
	}
	data, err := updatedQuery(q, was, name, sql)
	if err != nil {
		return Query{}, err
	}
	if !bytes.Equal(data, was) {
		if err := f.write(change{path: id, base: revision, data: data}); err != nil {
			return Query{}, err
		}
	}
	return f.query(id)
}

func updatedQuery(q Query, was []byte, name, sql string) ([]byte, error) {
	var data []byte
	if q.State == Read {
		if name == q.Name && sql == q.SQL {
			return was, nil
		}
		if err := checkQuery(name, sql); err != nil {
			return nil, err
		}
		text, _ := parseQuery(stemOfPath(q.Path), was)
		text.name, text.sql = strings.TrimSpace(name), sql
		data = text.bytes(stemOfPath(q.Path))
	} else {
		data = []byte(strings.TrimSuffix(sql, "\n") + "\n")
	}
	_, err := checked(q.Path, data)
	return data, err
}

// MoveQuery renames a query and moves its file: to the name's own, in the subfolder.
func (f *Folder) MoveQuery(id, revision, name, subfolder string) (Query, error) {
	q, err := f.query(id)
	if err != nil {
		return Query{}, err
	}
	if q.State != Read {
		return Query{}, refuse(ErrInvalid, "%s cannot be moved before it can be read. %s", q.Path, q.Problem)
	}
	if err := checkQuery(name, q.SQL); err != nil {
		return Query{}, err
	}
	name = strings.TrimSpace(name)
	to, err := f.List().pathOf(queriesDir, queryExt, name, subfolder)
	if err != nil {
		return Query{}, err
	}
	// A name kept keeps its file's name too, whoever gave it.
	if name == q.Name {
		to = path.Join(path.Dir(to), path.Base(id))
	}
	if folded(to) == folded(id) {
		return f.UpdateQuery(id, revision, name, q.SQL)
	}
	was, err := f.bytesOf(q.File, revision)
	if err != nil {
		return Query{}, err
	}
	text, _ := parseQuery(stemOfPath(id), was)
	text.name = name
	data := text.bytes(stemOfPath(to))
	if _, err := checked(to, data); err != nil {
		return Query{}, err
	}
	if err := f.write(change{path: to, data: data}, change{path: id, base: revision}); err != nil {
		return Query{}, err
	}
	return f.query(to)
}

func (f *Folder) DeleteQuery(id, revision string) error {
	if _, err := f.query(id); err != nil {
		return err
	}
	return f.write(change{path: id, base: revision})
}

func (f *Folder) Chart(id string) (Chart, error) {
	charts := f.List().Charts
	i := slices.IndexFunc(charts, func(c Chart) bool { return c.Path == id })
	if i < 0 {
		return Chart{}, gone(id)
	}
	return charts[i], nil
}

func chartBytes(c config.Chart, engineName, kind string, was []byte) ([]byte, error) {
	return formatJSON(chartText{
		Format:    Format,
		Title:     strings.TrimSpace(c.Title),
		Engine:    engineName,
		Kind:      kind,
		SQL:       lines(c.SQL),
		ChartSpec: c.ChartSpec,
		ByAI:      c.Author == config.AuthorAI,
		Unknown:   c.Author == config.AuthorUnknown,
	}, was)
}

func dashboardBytes(d config.Dashboard, engineName, kind string, was []byte) ([]byte, error) {
	tiles := make([]config.Tile, len(d.Tiles))
	for i, t := range d.Tiles {
		tiles[i] = config.Tile{Chart: chartName(t.Chart), Size: t.Size}
	}
	return formatJSON(dashboardText{
		Format:  Format,
		Title:   strings.TrimSpace(d.Title),
		Engine:  engineName,
		Kind:    kind,
		Refresh: d.Refresh,
		Tiles:   tiles,
	}, was)
}

// newChart is a new chart's file, not yet written, whose name none of taken has.
func (l Listing) newChart(c config.Chart, place Place, taken []change) (change, error) {
	p, err := l.pathOf(chartsDir, jsonExt, c.Title, place.Subfolder)
	if err != nil {
		return change{}, err
	}
	if slices.ContainsFunc(taken, func(t change) bool { return folded(t.path) == folded(p) }) {
		return change{}, refuse(ErrExists, "Two charts would be %s: give one another title.", path.Base(p))
	}
	data, err := chartBytes(c, engine.Name(place.Engine), place.Kind, nil)
	if err != nil {
		return change{}, err
	}
	_, err = checked(p, data)
	return change{path: p, data: data}, err
}

func (f *Folder) CreateChart(c config.Chart, place Place) (Chart, error) {
	if err := place.check(); err != nil {
		return Chart{}, err
	}
	made, err := f.List().newChart(c, place, nil)
	if err != nil {
		return Chart{}, err
	}
	if err := f.write(made); err != nil {
		return Chart{}, err
	}
	return f.Chart(made.path)
}

// UpdateChart writes a chart over the revision the caller read, and nothing where it did not change.
func (f *Folder) UpdateChart(revision string, c config.Chart) (Chart, error) {
	old, err := f.Chart(c.ID)
	if err != nil {
		return Chart{}, err
	}
	if old.State != Read && old.State != Newer {
		return Chart{}, refuse(ErrInvalid, "%s cannot be read, so it is not written over. %s", old.Path, old.Problem)
	}
	was, err := f.bytesOf(old.File, revision)
	if err != nil {
		return Chart{}, err
	}
	data, err := chartBytes(c, engine.Name(old.Engine), old.Kind, was)
	if err != nil {
		return Chart{}, err
	}
	if _, err := checked(c.ID, data); err != nil {
		return Chart{}, err
	}
	if same, err := sameJSON(data, was); err != nil || !same {
		if err := errors.Join(err, f.write(change{path: c.ID, base: revision, data: data})); err != nil {
			return Chart{}, err
		}
	}
	return f.Chart(c.ID)
}

// sameJSON reports two files that say the same, however a hand laid the second out, so saving what did not change
// writes nothing.
func sameJSON(now, was []byte) (bool, error) {
	text, problem := normal(was)
	if problem != nil {
		return false, nil
	}
	a, err := canonical(now)
	if err != nil {
		return false, err
	}
	b, err := canonical([]byte(text))
	return bytes.Equal(a, b), err
}

// DeleteChart deletes a chart, and takes its tiles off every dashboard that can be read.
func (f *Folder) DeleteChart(id, revision string) error {
	list := f.List()
	if !slices.ContainsFunc(list.Charts, func(c Chart) bool { return c.Path == id }) {
		return gone(id)
	}
	var changes []change
	for _, d := range list.Dashboards {
		if d.State != Read || !d.Holds(id) {
			continue
		}
		was, err := f.bytesOf(d.File, d.Revision)
		if err != nil {
			return err
		}
		data, err := dashboardBytes(d.Untiled(id), engine.Name(d.Engine), d.Kind, was)
		if err != nil {
			return err
		}
		changes = append(changes, change{path: d.Path, base: d.Revision, data: data})
	}
	return f.write(append(changes, change{path: id, base: revision})...)
}

func (f *Folder) Dashboard(id string) (Dashboard, error) {
	dashboards := f.List().Dashboards
	i := slices.IndexFunc(dashboards, func(d Dashboard) bool { return d.Path == id })
	if i < 0 {
		return Dashboard{}, gone(id)
	}
	return dashboards[i], nil
}

// withCharts is the files of the charts a dashboard brings, and the dashboard with its tiles naming them.
func (l Listing) withCharts(d config.Dashboard, charts []config.Chart, place Place) (config.Dashboard, []change, map[string]string, error) {
	var made []change
	ids := map[string]string{}
	for _, c := range charts {
		one, err := l.newChart(c, place, made)
		if err != nil {
			return d, nil, nil, err
		}
		made = append(made, one)
		ids[c.ID] = one.path
	}
	d.Tiles = slices.Clone(d.Tiles)
	for i, t := range d.Tiles {
		if id, ok := ids[t.Chart]; ok {
			d.Tiles[i].Chart = id
		} else if !inside(t.Chart, chartsDir, jsonExt) {
			return d, nil, nil, refuse(ErrInvalid, "A dashboard in the folder holds charts in the folder: move what is saved in the config file into it first, in Settings, Folder.")
		}
	}
	return d, made, ids, nil
}

// CreateDashboard writes a dashboard and the charts it brings, all or none. It answers each chart's new id by its old.
func (f *Folder) CreateDashboard(d config.Dashboard, charts []config.Chart, place Place) (Dashboard, map[string]string, error) {
	if err := place.check(); err != nil {
		return Dashboard{}, nil, err
	}
	list := f.List()
	p, err := list.pathOf(dashboardsDir, jsonExt, d.Title, place.Subfolder)
	if err != nil {
		return Dashboard{}, nil, err
	}
	d, changes, ids, err := list.withCharts(d, charts, place)
	if err != nil {
		return Dashboard{}, nil, err
	}
	data, err := dashboardBytes(d, engine.Name(place.Engine), place.Kind, nil)
	if err != nil {
		return Dashboard{}, nil, err
	}
	if _, err := checked(p, data); err != nil {
		return Dashboard{}, nil, err
	}
	if err := f.write(append(changes, change{path: p, data: data})...); err != nil {
		return Dashboard{}, nil, err
	}
	made, err := f.Dashboard(p)
	return made, ids, err
}

// UpdateDashboard writes a dashboard over the revision the caller read, with the charts it brings.
func (f *Folder) UpdateDashboard(revision string, d config.Dashboard, charts []config.Chart) (Dashboard, map[string]string, error) {
	old, err := f.Dashboard(d.ID)
	if err != nil {
		return Dashboard{}, nil, err
	}
	if old.State != Read && old.State != Newer {
		return Dashboard{}, nil, refuse(ErrInvalid, "%s cannot be read, so it is not written over. %s", old.Path, old.Problem)
	}
	was, err := f.bytesOf(old.File, revision)
	if err != nil {
		return Dashboard{}, nil, err
	}
	d, changes, ids, err := f.List().withCharts(d, charts, Place{Kind: old.Kind, Engine: old.Engine})
	if err != nil {
		return Dashboard{}, nil, err
	}
	data, err := dashboardBytes(d, engine.Name(old.Engine), old.Kind, was)
	if err != nil {
		return Dashboard{}, nil, err
	}
	if _, err := checked(d.ID, data); err != nil {
		return Dashboard{}, nil, err
	}
	same, err := sameJSON(data, was)
	if err != nil {
		return Dashboard{}, nil, err
	}
	if !same {
		changes = append(changes, change{path: d.ID, base: revision, data: data})
	}
	if len(changes) > 0 {
		if err := f.write(changes...); err != nil {
			return Dashboard{}, nil, err
		}
	}
	now, err := f.Dashboard(d.ID)
	return now, ids, err
}

func (f *Folder) DeleteDashboard(id, revision string) error {
	if _, err := f.Dashboard(id); err != nil {
		return err
	}
	return f.write(change{path: id, base: revision})
}
