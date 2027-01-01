package folder

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/engine"
)

// The limits a folder from someone else is read within.
const (
	maxFile  = 1 << 20
	maxFiles = 5000
	maxBytes = 64 << 20
)

// settle is how old a file's last change must be before its size and time are trusted to say it did not change again.
const settle = 2 * time.Second

const (
	lockName   = ".dbselect.lock"
	lockWait   = 5 * time.Second
	lockIsLeft = 2 * time.Minute
)

var (
	// ErrInvalid marks what the folder's rules refuse, in words for the customer.
	ErrInvalid = errors.New("the file cannot be made")
	// ErrExists is a new file whose name is taken.
	ErrExists = errors.New("a file of that name is there")
	// ErrChanged is a file that is not as the caller last read it.
	ErrChanged = errors.New("the file changed on disk")
	// ErrNotFound is a file that is no longer there.
	ErrNotFound = errors.New("the file is not in the folder")
	// ErrUnavailable is a folder that is missing, or that dbSelect may not write in.
	ErrUnavailable = errors.New("the folder cannot be written")
)

// refusal is one of the errors above with its own words.
type refusal struct {
	kind error
	text string
}

func (r *refusal) Error() string        { return r.text }
func (r *refusal) Is(target error) bool { return target == r.kind }

func refuse(kind error, format string, args ...any) error {
	return &refusal{kind, fmt.Sprintf(format, args...)}
}

// Status is how the folder stands.
type Status int

const (
	// Unused is a config with no folder: everything is saved in the config file.
	Unused Status = iota
	Ready
	ReadOnly
	// Missing is a folder that is not there, or cannot be opened.
	Missing
)

// File is what is known of one file beside what it holds.
type File struct {
	// Path is the file under the folder, with slashes on every system, and what names it.
	Path string
	// Revision names the bytes read. A change is made only over the revision it was made from.
	Revision string
	// Kind and Engine say which connections the file is for; empty is any.
	Kind   string
	Engine dbselectv1.Engine
	// Connections are the saved connections here it is for.
	Connections []string
	State       State
	// Problem is why the file was not read whole. On a file that was, it is why another system could not hold it.
	Problem string
}

type Query struct {
	File
	Name string
	// SQL is the statement, or the whole file's text while State is Conflict or Broken.
	SQL string
}

// Chart is a chart's file. Its ID is its Path, and its Connection is empty.
type Chart struct {
	File
	config.Chart
}

// Dashboard is a dashboard's file. Its tiles name charts by their ids, whether or not the charts are there.
type Dashboard struct {
	File
	config.Dashboard
}

// Listing is everything in the folder, each list by its path.
type Listing struct {
	Root       string
	Status     Status
	Queries    []Query
	Charts     []Chart
	Dashboards []Dashboard
	// Subfolders are those of queries, charts, and dashboards, by their names under each.
	Subfolders []string
	// Notes say what was left out, and why.
	Notes []string
}

// Folder reads and writes the folder the config names.
type Folder struct {
	config *config.Store

	// mu also orders this process's writes. Another dbSelect's are held off by the lock file.
	mu     sync.Mutex
	root   string
	cached map[string]cached
}

// cached is a file as it was last parsed.
type cached struct {
	size     int64
	modified time.Time
	read     time.Time
	item     any
	bytes    int
}

func New(store *config.Store) *Folder {
	return &Folder{config: store}
}

// Root is the folder's path, empty where the config names none.
func (f *Folder) Root() string {
	return f.config.Config().SavedFolder
}

// List reads the folder as it is now. It opens a file again only where its size or its time changed.
func (f *Folder) List() Listing {
	cfg := f.config.Config()
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.list(cfg)
}

func (f *Folder) list(cfg config.Config) Listing {
	out := Listing{Root: cfg.SavedFolder}
	if out.Root == "" {
		return out
	}
	if f.root != out.Root {
		f.root, f.cached = out.Root, nil
	}
	root, err := os.OpenRoot(out.Root)
	if err != nil {
		out.Status = Missing
		out.Notes = []string{missing(out.Root, err)}
		return out
	}
	defer func() { _ = root.Close() }()
	out.Status = Ready
	if !writable(out.Root) {
		out.Status = ReadOnly
	}
	w := &walk{root: root, was: f.cached, now: map[string]cached{}, out: &out}
	w.top(queriesDir, queryExt)
	w.top(chartsDir, jsonExt)
	w.top(dashboardsDir, jsonExt)
	f.cached = w.now
	slices.Sort(out.Subfolders)
	out.Subfolders = slices.Compact(out.Subfolders)
	resolve(&out, cfg.Connections)
	return out
}

func missing(root string, err error) string {
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Sprintf("There is no folder at %s.", root)
	}
	if info, statErr := os.Stat(root); statErr == nil && !info.IsDir() {
		return fmt.Sprintf("%s is a file, not a folder.", root)
	}
	return fmt.Sprintf("%s cannot be opened: %v.", root, reason(err))
}

// reason is a system's error without the path it repeats.
func reason(err error) error {
	if pathErr, ok := errors.AsType[*fs.PathError](err); ok {
		return pathErr.Err
	}
	if linkErr, ok := errors.AsType[*os.LinkError](err); ok {
		return linkErr.Err
	}
	return err
}

// walk reads one listing.
type walk struct {
	root  *os.Root
	was   map[string]cached
	now   map[string]cached
	out   *Listing
	files int
	bytes int
	full  bool
}

func (w *walk) note(format string, args ...any) {
	w.out.Notes = append(w.out.Notes, fmt.Sprintf(format, args...))
}

func (w *walk) top(dir, ext string) {
	info, err := w.root.Lstat(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		w.note("%s was not read: %v.", dir, reason(err))
	case !info.IsDir():
		w.note("%s is not a folder of its own, so it was not read: dbSelect follows no link.", dir)
	default:
		w.dir(dir, ext, 1)
	}
}

// dir reads a folder's files of ext and the folders in it. It follows no link, so nothing outside is reached.
func (w *walk) dir(dir, ext string, depth int) {
	entries, err := w.entries(dir)
	if err != nil {
		w.note("%s was not read: %v.", dir, reason(err))
		return
	}
	seen := map[string]string{}
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") || w.full {
			continue
		}
		p := path.Join(dir, name)
		if entry.IsDir() {
			if depth >= maxDepth {
				w.note("%s was not read: dbSelect reads folders %d deep.", p, maxDepth)
				continue
			}
			_, sub, _ := strings.Cut(p, "/")
			w.out.Subfolders = append(w.out.Subfolders, sub)
			w.dir(p, ext, depth+1)
			continue
		}
		if path.Ext(name) != ext {
			if entry.Type()&fs.ModeSymlink != 0 && path.Ext(name) == "" {
				w.note("%s was not read: it is a link, and dbSelect follows none.", p)
			}
			continue
		}
		if w.files++; w.files > maxFiles {
			w.full = true
			w.note("The folder holds more than %d files, and the rest were not read.", maxFiles)
			continue
		}
		warning := unportable(name)
		if warning != "" {
			warning = "Not every system can hold this file: " + warning + "."
		}
		if twin, taken := seen[folded(name)]; taken {
			warning = fmt.Sprintf("On Windows and macOS this file and %s are one.", twin)
		}
		seen[folded(name)] = name
		w.file(p, entry, warning)
	}
}

func (w *walk) entries(dir string) ([]fs.DirEntry, error) {
	d, err := w.root.Open(filepath.FromSlash(dir))
	if err != nil {
		return nil, err
	}
	defer func() { _ = d.Close() }()
	entries, err := d.ReadDir(-1)
	slices.SortFunc(entries, func(a, b fs.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	return entries, err
}

func (w *walk) file(p string, entry fs.DirEntry, warning string) {
	var item any
	info, err := entry.Info()
	was, known := w.was[p]
	switch {
	case err != nil:
		// It went between the listing and now.
		return
	case !info.Mode().IsRegular():
		item = unread(p, "It is a link or a device, and dbSelect opens only files.")
	case info.Size() > maxFile:
		item = unread(p, "It is larger than 1 MB.")
	case known && was.size == info.Size() && was.modified.Equal(info.ModTime()) && was.read.Sub(was.modified) > settle:
		item = was.item
		w.now[p] = was
		w.bytes += was.bytes
	default:
		at := time.Now()
		data, err := read(w.root, p)
		if errors.Is(err, fs.ErrNotExist) {
			return
		}
		if err != nil {
			item = unread(p, fmt.Sprintf("It cannot be read: %v.", reason(err)))
			break
		}
		item = parse(p, data)
		w.now[p] = cached{size: info.Size(), modified: info.ModTime(), read: at, item: item, bytes: len(data)}
		w.bytes += len(data)
	}
	if w.bytes > maxBytes {
		w.full = true
		w.note("The folder's files hold more than %d MB, and the rest were not read.", maxBytes>>20)
		return
	}
	warn := func(file *File) {
		if file.State == Read && warning != "" {
			file.Problem = warning
		}
	}
	switch item := item.(type) {
	case Query:
		warn(&item.File)
		w.out.Queries = append(w.out.Queries, item)
	case Chart:
		warn(&item.File)
		w.out.Charts = append(w.out.Charts, item)
	case Dashboard:
		warn(&item.File)
		w.out.Dashboards = append(w.out.Dashboards, item)
	}
}

// read is a file's bytes: a regular one's alone, and never more than the limit, whatever its size said.
func read(root *os.Root, p string) ([]byte, error) {
	info, err := root.Lstat(filepath.FromSlash(p))
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("it is not a regular file")
	}
	file, err := root.Open(filepath.FromSlash(p))
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, maxFile+1))
	if err == nil && len(data) > maxFile {
		err = errors.New("it is larger than 1 MB")
	}
	return data, err
}

func unread(p, why string) any {
	return itemOf(p, File{Path: p, State: Unread, Problem: why}, "")
}

// itemOf is a file with nothing read of it but its text, of the type its folder says.
func itemOf(p string, file File, text string) any {
	switch dir, _, _ := strings.Cut(p, "/"); dir {
	case queriesDir:
		return Query{File: file, Name: stemOfPath(p), SQL: text}
	case chartsDir:
		return Chart{File: file, Chart: config.Chart{ID: p, Title: stemOfPath(p)}}
	default:
		return Dashboard{File: file, Dashboard: config.Dashboard{ID: p, Title: stemOfPath(p)}}
	}
}

func revisionOf(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:16])
}

// parse reads a file's bytes as its folder says to.
func parse(p string, data []byte) any {
	file := File{Path: p, Revision: revisionOf(data)}
	fill := func(engineName, kind string, problem *Problem) {
		file.Kind = kind
		file.Engine, _ = engine.ByName(engineName)
		if problem != nil {
			file.State, file.Problem = problem.State, problem.Error()
		}
	}
	switch dir, _, _ := strings.Cut(p, "/"); dir {
	case queriesDir:
		q, problem := parseQuery(stemOfPath(p), data)
		fill(q.engine, q.kind, problem)
		return Query{File: file, Name: q.name, SQL: q.sql}
	case chartsDir:
		c, problem := parseJSON[chartText](data)
		fill(c.Engine, c.Kind, problem)
		if c.Title == "" {
			return itemOf(p, file, "")
		}
		return Chart{File: file, Chart: config.Chart{ID: p, Title: c.Title, SQL: string(c.SQL), ChartSpec: c.ChartSpec, Author: c.author()}}
	default:
		d, problem := parseJSON[dashboardText](data)
		fill(d.Engine, d.Kind, problem)
		if d.Title == "" {
			return itemOf(p, file, "")
		}
		tiles := make([]config.Tile, len(d.Tiles))
		for i, t := range d.Tiles {
			tiles[i] = config.Tile{Chart: chartID(t.Chart), Size: t.Size}
		}
		return Dashboard{File: file, Dashboard: config.Dashboard{ID: p, Title: d.Title, Refresh: d.Refresh, Tiles: tiles}}
	}
}

// families are engines whose statements are near enough alike that a file for one is offered on the other.
var families = [][]dbselectv1.Engine{
	{dbselectv1.Engine_ENGINE_MYSQL, dbselectv1.Engine_ENGINE_MARIADB},
	{dbselectv1.Engine_ENGINE_POSTGRESQL, dbselectv1.Engine_ENGINE_COCKROACHDB},
	{dbselectv1.Engine_ENGINE_REDIS, dbselectv1.Engine_ENGINE_VALKEY},
	{dbselectv1.Engine_ENGINE_ELASTICSEARCH, dbselectv1.Engine_ENGINE_OPENSEARCH},
}

func akin(a, b dbselectv1.Engine) bool {
	return a == b || a == dbselectv1.Engine_ENGINE_UNSPECIFIED ||
		slices.ContainsFunc(families, func(f []dbselectv1.Engine) bool { return slices.Contains(f, a) && slices.Contains(f, b) })
}

// connectionsOf are the saved connections a file is for: those of its kind, or with none every one, of its engine.
func connectionsOf(file File, connections []config.Connection) []string {
	var out []string
	for _, conn := range connections {
		if akin(file.Engine, conn.EngineOf()) && (file.Kind == "" || strings.EqualFold(file.Kind, conn.Kind)) {
			out = append(out, conn.Name)
		}
	}
	return out
}

// resolve says of each file which connections here it is for. The config can change under a file that does not.
func resolve(out *Listing, connections []config.Connection) {
	for i := range out.Queries {
		out.Queries[i].Connections = connectionsOf(out.Queries[i].File, connections)
	}
	for i := range out.Charts {
		out.Charts[i].Connections = connectionsOf(out.Charts[i].File, connections)
	}
	for i := range out.Dashboards {
		out.Dashboards[i].Connections = connectionsOf(out.Dashboards[i].File, connections)
	}
}

// change is one file written or deleted.
type change struct {
	path string
	// base is the revision the change was made from: empty makes a new file, which must not be there.
	base string
	// data is what the file will hold; nil deletes it.
	data []byte
}

// apply makes every change or none: each file is as its change expects before the first is written, and a write that
// fails puts back what the ones before it replaced. What it returns puts all of them back.
func (f *Folder) apply(rootPath string, changes []change) (undo func(), err error) {
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return nil, refuse(ErrUnavailable, "%s", missing(rootPath, err))
	}
	defer func() { _ = root.Close() }()
	unlock, err := lock(root)
	if err != nil {
		return nil, unwritten(rootPath, err)
	}
	defer unlock()
	was := make([][]byte, len(changes))
	for i, c := range changes {
		if err := unlinked(root, path.Dir(c.path)); err != nil {
			return nil, err
		}
		if was[i], err = expected(root, c); err != nil {
			return nil, err
		}
	}
	type done struct {
		change
		was []byte
	}
	var made []done
	back := func(root *os.Root) {
		for _, d := range slices.Backward(made) {
			// Only what this change wrote is put back over: a file changed since is someone else's.
			now, err := read(root, d.path)
			if d.data == nil && errors.Is(err, fs.ErrNotExist) || err == nil && revisionOf(now) == revisionOf(d.data) {
				_ = put(root, d.path, d.was)
			}
		}
	}
	for i, c := range changes {
		if err := put(root, c.path, c.data); err != nil {
			back(root)
			return nil, unwritten(c.path, err)
		}
		made = append(made, done{c, was[i]})
	}
	return func() {
		if root, err := os.OpenRoot(rootPath); err == nil {
			defer func() { _ = root.Close() }()
			back(root)
		}
	}, nil
}

func unwritten(p string, err error) error {
	if errors.Is(err, fs.ErrPermission) {
		return refuse(ErrUnavailable, "dbSelect may not write %s: %v.", p, reason(err))
	}
	return refuse(ErrUnavailable, "%s was not written: %v.", p, reason(err))
}

// unlinked refuses a folder reached through a link. A link within the folder would let a subfolder's name reach what
// dbSelect reads none of, such as .git.
func unlinked(root *os.Root, dir string) error {
	for ; dir != "."; dir = path.Dir(dir) {
		info, err := root.Lstat(filepath.FromSlash(dir))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return unwritten(dir, err)
		}
		if !info.IsDir() {
			return refuse(ErrInvalid, "%s is not a folder of its own, and dbSelect follows no link.", dir)
		}
	}
	return nil
}

// expected is a file's bytes as they are, where they are what the change was made from.
func expected(root *os.Root, c change) ([]byte, error) {
	now, err := read(root, c.path)
	switch {
	case c.base == "" && c.data != nil:
		return nil, free(root, c.path)
	case errors.Is(err, fs.ErrNotExist):
		return nil, refuse(ErrNotFound, "%s is no longer in the folder.", c.path)
	case err != nil:
		return nil, unwritten(c.path, err)
	case revisionOf(now) != c.base:
		return nil, refuse(ErrChanged, "%s changed on disk after it was read.", c.path)
	}
	return now, nil
}

// free refuses a new file whose name is taken, by one of the same letters in another case too: on Windows and macOS
// the two would be one.
func free(root *os.Root, p string) error {
	dir, err := root.Open(filepath.FromSlash(path.Dir(p)))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return unwritten(p, err)
	}
	defer func() { _ = dir.Close() }()
	names, err := dir.Readdirnames(-1)
	if err != nil {
		return unwritten(p, err)
	}
	for _, name := range names {
		switch {
		case name == path.Base(p):
			return refuse(ErrExists, "%s is already there.", name)
		case folded(name) == folded(path.Base(p)):
			return refuse(ErrExists, "%s is there, and on Windows and macOS the two would be one file.", name)
		}
	}
	return nil
}

// put replaces a file in one rename, so no reader sees half of it, or deletes it where data is nil.
func put(root *os.Root, p string, data []byte) error {
	p = filepath.FromSlash(p)
	if data == nil {
		if err := root.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	mode := fs.FileMode(0o644)
	if info, err := root.Lstat(p); err == nil {
		mode = info.Mode().Perm()
		// A rename needs no leave of the file it replaces, and a file made read-only was made so on purpose.
		if mode&0o200 == 0 {
			return fs.ErrPermission
		}
	}
	if err := root.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	tmp := filepath.Join(filepath.Dir(p), ".dbselect-"+rand.Text()+".tmp")
	file, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	_, err = file.Write(data)
	if err = errors.Join(err, file.Sync(), file.Close()); err == nil {
		err = root.Rename(tmp, p)
	}
	if err != nil {
		_ = root.Remove(tmp)
	}
	return err
}

// lock holds off another dbSelect that writes in the folder, on this machine or through a share. One left behind by a
// crash is taken over.
func lock(root *os.Root) (func(), error) {
	deadline := time.Now().Add(lockWait)
	for {
		file, err := root.OpenFile(lockName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err == nil {
			_ = file.Close()
			return func() { _ = root.Remove(lockName) }, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
		if info, err := root.Lstat(lockName); err == nil && time.Since(info.ModTime()) > lockIsLeft {
			_ = root.Remove(lockName)
			continue
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("another dbSelect is writing in the folder: try again, or delete %s there", lockName)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
