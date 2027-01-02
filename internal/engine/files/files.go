// Package files is the engine of the customer's own data files: each a table of one read-only connection, whose SQL is
// SQLite's. filedb serves them, and a format here is what reads a file as a table of it.
package files

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/bakfile"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlite/filedb"
	"github.com/MicahParks/dbselect/internal/homedir"
)

// opened is an open file, whatever its format: a table, or several.
type opened interface {
	// tables are always the same, in the file's order.
	tables() []fileTable
	// changed is an error where the file is not as it was when it was opened.
	changed() error
	close()
}

// fileTable is a table of a file.
type fileTable interface {
	filedb.Table
	// status is the whole of its OpenFile.
	status() dbselectv1.OpenFile_builder
	problems(ctx context.Context) ([]*dbselectv1.FileProblem, error)
	summarize(ctx context.Context, column string) (*dbselectv1.ColumnSummary, error)
	// place is how many rows come before the first whose number is number or more, and whether there is one of that.
	place(ctx context.Context, number uint64) (uint64, bool, error)
}

type Driver struct{}

var (
	_ engine.Driver        = Driver{}
	_ engine.FilePreviewer = Driver{}
)

func (Driver) Traits() []engine.Traits {
	return []engine.Traits{{
		Engine:         dbselectv1.Engine_ENGINE_FILES,
		Name:           "Data files",
		File:           true,
		Files:          true,
		EditorDialect:  "SQLite",
		FormatDialect:  "sqlite",
		ExplainAnalyze: true,
		Support:        support(),
	}}
}

const readOnly = "a data file is only read"

func support() []engine.Support {
	out := []engine.Support{
		engine.Partial(dbselectv1.Capability_CAPABILITY_DATA_COMPARE, "with another file, and as the source of a table's rows"),
		engine.Partial(dbselectv1.Capability_CAPABILITY_EXPLAIN, "the plan's steps, without estimates or costs"),
		engine.Full(dbselectv1.Capability_CAPABILITY_AI_READ_ONLY, "no statement can write"),
		engine.Full(dbselectv1.Capability_CAPABILITY_READ_ONLY_SESSION, "no statement can write"),
		engine.NotApplicable(dbselectv1.Capability_CAPABILITY_RUN_ON_MANY, "a statement reads every open file at once"),
	}
	named := map[dbselectv1.Capability]bool{dbselectv1.Capability_CAPABILITY_UNSPECIFIED: true}
	for _, s := range out {
		named[s.Capability] = true
	}
	for _, n := range slices.Sorted(maps.Keys(dbselectv1.Capability_name)) {
		if c := dbselectv1.Capability(n); !named[c] {
			out = append(out, engine.NotApplicable(c, readOnly))
		}
	}
	return out
}

func (Driver) Describe(err error) *dbselectv1.QueryError { return describe(err) }

func describe(err error) *dbselectv1.QueryError {
	if refused, ok := errors.AsType[*openError](err); ok {
		out := dbselectv1.QueryError_builder{Message: proto.String(refused.Error())}
		if errors.As(refused.why, new(*bakfile.KeyError)) {
			out.Code = proto.String(backupKeyCode)
		}
		for _, f := range refused.files {
			if f.GetLocked() {
				out.LockedFiles = append(out.LockedFiles, f.GetPath())
			}
		}
		return out.Build()
	}
	return filedb.Describe(err)
}

// openError is every file of a connection refused.
type openError struct {
	files []*dbselectv1.UnopenedFile
	// why is the error of one that was asked for by itself.
	why error
}

func refusedFile(path string, err error) *openError {
	return &openError{files: []*dbselectv1.UnopenedFile{unopenedFile(path, err)}, why: err}
}

func (e *openError) Error() string {
	if len(e.files) == 1 {
		return e.files[0].GetPath() + " was not opened: " + e.files[0].GetReason()
	}
	var b strings.Builder
	fmt.Fprintf(&b, "None of the %d files was opened:", len(e.files))
	for _, f := range e.files {
		b.WriteString("\n" + f.GetPath() + ": " + f.GetReason())
	}
	return b.String()
}

// DB is a connection to data files. Its files can be changed while it is open: a call, and a console's statement, reads
// the files it began with to its end.
type DB struct {
	mu       sync.Mutex
	current  *held
	live     []*held
	consoles map[*console]struct{}
	unopened []*dbselectv1.UnopenedFile
	closed   bool
}

var (
	_ engine.DB          = (*DB)(nil)
	_ engine.DataFiles   = (*DB)(nil)
	_ engine.RowExporter = (*DB)(nil)

	_ engine.FilePreviewer = (*DB)(nil)

	_ engine.RowsProgresser = (*DB)(nil)
)

// held are the files open together at one time, closed once a change has retired them and no call reads them.
type held struct {
	db     *filedb.DB
	source *source
	// dump is the one file open, where it is a dump.
	dump *dumpSource
	// backup is the one open, where the files are one.
	backup  *backupSource
	users   int
	retired bool
}

// source is the files open together. open and files are in one order.
type source struct {
	open  []*shared
	files []*dbselectv1.DataFile
	// passwords are the files' that have one, by path. They are given to no one.
	passwords map[string]string
}

// shared is a file that a connection's files before and after a change may both hold.
type shared struct {
	opened
	// name is what its tables are named for.
	name  string
	users atomic.Int32
}

func (s *shared) release() {
	if s.users.Add(-1) == 0 {
		s.close()
	}
}

func (s *source) Tables() []filedb.Table {
	var out []filedb.Table
	for _, f := range s.open {
		for _, t := range f.tables() {
			out = append(out, t)
		}
	}
	return out
}

func (s *source) Info() engine.Info {
	info := engine.Info{Engine: dbselectv1.Engine_ENGINE_FILES, Database: fmt.Sprintf("%d files", len(s.files))}
	if len(s.files) == 1 {
		info.File = s.files[0].GetPath()
		info.Database = filepath.Base(info.File)
	}
	return info
}

func (s *source) Close() {
	for _, f := range s.open {
		f.release()
	}
}

// kept is the place of a file already open that a request asks for again as it is, below zero where there is none.
func (s *source) kept(file *dbselectv1.DataFile) int {
	return slices.IndexFunc(s.files, func(f *dbselectv1.DataFile) bool { return proto.Equal(f, file) })
}

// Open opens each file it can. It fails where it can open none.
func (Driver) Open(ctx context.Context, p engine.Params) (engine.DB, error) {
	if db, ok, err := openBackup(ctx, p.Files, p.Password); ok {
		return db, err
	}
	if db, ok, err := openDump(ctx, p.Files); ok {
		return db, err
	}
	h, unopened, err := openAll(ctx, p.Files, p.FilePasswords, nil)
	if err != nil {
		return nil, err
	}
	return openHeld(h, unopened), nil
}

func openHeld(h *held, unopened []*dbselectv1.UnopenedFile) *DB {
	return &DB{current: h, live: []*held{h}, consoles: map[*console]struct{}{}, unopened: unopened}
}

// openAll opens files together. One that before has open as it is asked for is not read again, unless it changed on
// disk, and each file before had keeps its table's name.
func openAll(ctx context.Context, files []*dbselectv1.DataFile, passwords map[string]string, before *source) (*held, []*dbselectv1.UnopenedFile, error) {
	if len(files) == 0 {
		return nil, nil, engine.ErrNoTarget
	}
	if before == nil {
		before = &source{}
	}
	files, unopened := inFolders(files)
	s := &source{passwords: map[string]string{}}
	given := maps.Clone(before.passwords)
	if given == nil {
		given = map[string]string{}
	}
	for path, password := range passwords {
		given[absolute(path)] = password
	}
	taken, names, seen := map[string]bool{}, map[string]string{}, map[string]bool{}
	for i, f := range before.files {
		names[f.GetPath()] = before.open[i].name
	}
	for _, file := range files {
		if name, ok := names[absolute(file.GetPath())]; ok {
			taken[strings.ToLower(name)] = true
		}
	}
	used := func(name string) bool { return taken[strings.ToLower(name)] }
	var lost []*dbselectv1.UnopenedFile
	for _, file := range files {
		path := absolute(file.GetPath())
		if seen[path] {
			continue
		}
		seen[path] = true
		name, wasOpen := names[path]
		if !wasOpen {
			name = tableName(path, taken)
		}
		asked := file.GetPath()
		file = proto.CloneOf(file)
		file.SetPath(path)
		var f *shared
		if at := before.kept(file); at >= 0 && before.open[at].changed() == nil {
			f = before.open[at]
		} else {
			o, err := openFile(file, given[path], name, func(name string) string {
				name = unique(name, used)
				taken[strings.ToLower(name)] = true
				return name
			})
			if err != nil {
				refused := unopenedFile(asked, err)
				refused.SetFile(file)
				unopened = append(unopened, refused)
				if wasOpen {
					lost = append(lost, refused)
				}
				continue
			}
			f = &shared{opened: o, name: name}
		}
		f.users.Add(1)
		taken[strings.ToLower(name)] = true
		for _, t := range f.tables() {
			taken[strings.ToLower(t.Name())] = true
		}
		s.open, s.files = append(s.open, f), append(s.files, file)
		if password := given[path]; password != "" {
			s.passwords[path] = password
		}
	}
	if len(lost) > 0 {
		unopened = lost
	}
	if len(s.open) == 0 || len(lost) > 0 {
		s.Close()
		return nil, nil, &openError{files: unopened}
	}
	db, err := filedb.Open(ctx, s)
	if err != nil {
		s.Close()
		return nil, nil, err
	}
	return &held{db: db, source: s}, unopened, nil
}

// SetFiles makes files the ones open, and is an error that changes nothing where one that was open cannot be again.
func (d *DB) SetFiles(ctx context.Context, files []*dbselectv1.DataFile, passwords map[string]string) error {
	before, release := d.hold()
	defer release()
	next, unopened, err := openAll(ctx, files, passwords, before.source)
	if err != nil {
		return err
	}
	return d.replace(before, next, unopened)
}

// replace has the connection read next from now on.
func (d *DB) replace(before, next *held, unopened []*dbselectv1.UnopenedFile) error {
	d.mu.Lock()
	if d.closed || d.current != before {
		d.mu.Unlock()
		next.db.Close()
		return errors.New("the connection's files were changed at the same time")
	}
	d.current, d.unopened = next, unopened
	d.live = append(d.live, next)
	before.retired = true
	consoles := slices.Collect(maps.Keys(d.consoles))
	d.mu.Unlock()
	for _, c := range consoles {
		c.leave()
	}
	return nil
}

// hold is the files open now, which stay open until release.
func (d *DB) hold() (*held, func()) {
	d.mu.Lock()
	defer d.mu.Unlock()
	h := d.current
	h.users++
	return h, sync.OnceFunc(func() {
		d.mu.Lock()
		h.users--
		done := h.retired && h.users == 0 && !d.closed
		if done {
			d.live = slices.DeleteFunc(d.live, func(other *held) bool { return other == h })
		}
		d.mu.Unlock()
		if done {
			h.db.Close()
		}
	})
}

// Hold is a filedb.Holder's.
func (d *DB) Hold() (filedb.Source, func()) {
	h, release := d.hold()
	return h.db.Source(), release
}

func (d *DB) Close() {
	d.mu.Lock()
	d.closed = true
	live, consoles := d.live, slices.Collect(maps.Keys(d.consoles))
	d.live = nil
	d.mu.Unlock()
	for _, c := range consoles {
		c.Close()
	}
	for _, h := range live {
		h.db.Close()
	}
}

func (d *DB) Explains()        {}
func (d *DB) QueriesReadOnly() {}
func (d *DB) OpensReadOnly()   {}

func (d *DB) Info() engine.Info {
	h, release := d.hold()
	defer release()
	return h.db.Info()
}

func (d *DB) Catalog(ctx context.Context, includeSystem bool) ([]*dbselectv1.Schema, error) {
	h, release := d.hold()
	defer release()
	return h.db.Catalog(ctx, includeSystem)
}

func (d *DB) Relation(ctx context.Context, schema, name string) (*dbselectv1.RelationDetails, error) {
	h, release := d.hold()
	defer release()
	return h.db.Relation(ctx, schema, name)
}

func (d *DB) Rows(ctx context.Context, p engine.RowsParams) (*dbselectv1.ResultSet, *dbselectv1.RowCount, error) {
	h, release := d.hold()
	defer release()
	return h.db.Rows(ctx, p)
}

func (d *DB) Count(ctx context.Context, schema, name string, filters []*dbselectv1.ColumnFilter, where string) (uint64, error) {
	h, release := d.hold()
	defer release()
	return h.db.Count(ctx, schema, name, filters, where)
}

func (d *DB) RowsProgress(schema, name string) (float64, bool) {
	h, release := d.hold()
	defer release()
	return h.db.RowsProgress(schema, name)
}

func (d *DB) DistinctValues(ctx context.Context, schema, name, column string, limit uint32) ([]*dbselectv1.DistinctValue, bool, error) {
	h, release := d.hold()
	defer release()
	return h.db.DistinctValues(ctx, schema, name, column, limit)
}

func (d *DB) ExportRows(ctx context.Context, queryID string, p engine.RowsParams, send func(columns []*dbselectv1.ResultColumn, rows []*dbselectv1.Row) error) error {
	h, release := d.hold()
	defer release()
	return h.db.ExportRows(ctx, queryID, p, send)
}

func (d *DB) Cancel(queryID string) bool {
	d.mu.Lock()
	live := slices.Clone(d.live)
	d.mu.Unlock()
	return slices.ContainsFunc(live, func(h *held) bool { return h.db.Cancel(queryID) })
}

// console is a connection for the customer's SQL that moves to the files open when a statement begins.
type console struct {
	db      *DB
	mu      sync.Mutex
	inner   engine.Console
	held    *held
	release func()
	closed  bool
}

func (d *DB) Console(ctx context.Context) (engine.Console, error) {
	c := &console{db: d}
	if err := c.open(ctx); err != nil {
		return nil, err
	}
	d.mu.Lock()
	d.consoles[c] = struct{}{}
	d.mu.Unlock()
	return c, nil
}

func (c *console) open(ctx context.Context) error {
	h, release := c.db.hold()
	inner, err := h.db.Console(ctx)
	if err != nil {
		release()
		return err
	}
	c.inner, c.held, c.release = inner, h, release
	return nil
}

func (c *console) drop() {
	if c.inner != nil {
		c.inner.Close()
		c.release()
		c.inner = nil
	}
}

// leave lets go of files no longer the connection's, unless a statement is reading them: it lets go once it ends.
func (c *console) leave() {
	if c.mu.TryLock() {
		c.drop()
		c.mu.Unlock()
	}
}

func (c *console) retired() bool {
	c.db.mu.Lock()
	defer c.db.mu.Unlock()
	return c.held.retired
}

func (c *console) Execute(ctx context.Context, p engine.ExecParams, send engine.Send) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return errors.New("the console is closed")
	}
	if c.inner != nil && c.retired() {
		c.drop()
	}
	if c.inner == nil {
		if err := c.open(ctx); err != nil {
			return err
		}
	}
	defer func() {
		if c.retired() {
			c.drop()
		}
	}()
	return c.inner.Execute(ctx, p, send)
}

func (c *console) Lost() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.inner != nil && c.inner.Lost()
}

func (c *console) Close() {
	c.db.mu.Lock()
	delete(c.db.consoles, c)
	c.db.mu.Unlock()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	c.drop()
}

func absolute(path string) string {
	path = homedir.Expand(strings.TrimSpace(path))
	if full, err := filepath.Abs(path); err == nil {
		return full
	}
	return path
}

// unopenedFile is a file by the path it was asked for by, and why it was not opened.
func unopenedFile(path string, err error) *dbselectv1.UnopenedFile {
	_, locked := errors.AsType[*lockedError](err)
	return dbselectv1.UnopenedFile_builder{Path: &path, Reason: proto.String(reason(err)), Locked: &locked}.Build()
}

// reason is an error of opening a file, which says no path: the path stands beside it.
func reason(err error) string {
	if errors.Is(err, fs.ErrNotExist) {
		return "there is no such file"
	}
	if refused, ok := errors.AsType[*fs.PathError](err); ok {
		return refused.Err.Error()
	}
	return err.Error()
}

// tableName is a file's name without its extension, and told apart where another file's is the same.
func tableName(path string, taken map[string]bool) string {
	base := filepath.Base(path)
	name := strings.TrimSpace(strings.TrimSuffix(base, filepath.Ext(base)))
	if name == "" {
		name = base
	}
	if strings.HasPrefix(strings.ToLower(name), "sqlite_") {
		// SQLite keeps these names for itself.
		name = "file_" + name
	}
	return unique(name, func(name string) bool { return taken[strings.ToLower(name)] })
}

func (d *DB) Describe(err error) *dbselectv1.QueryError { return describe(err) }

func (d *DB) OpenFiles() ([]*dbselectv1.DataFile, []*dbselectv1.UnopenedFile) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.current.source.files, d.unopened
}

// file is the table of a file by its name.
func (h *held) file(table string) (fileTable, error) {
	for _, f := range h.source.open {
		for _, t := range f.tables() {
			if t.Name() == table {
				return t, nil
			}
		}
	}
	return nil, fmt.Errorf("%w: %s", engine.ErrRelationNotFound, table)
}

func (d *DB) OpenFile(table string) (*dbselectv1.OpenFile, error) {
	h, release := d.hold()
	defer release()
	f, err := h.file(table)
	if err != nil {
		return nil, err
	}
	return f.status().Build(), nil
}

func (d *DB) FileProblems(ctx context.Context, table string) ([]*dbselectv1.FileProblem, error) {
	h, release := d.hold()
	defer release()
	f, err := h.file(table)
	if err != nil {
		return nil, err
	}
	return f.problems(ctx)
}

func (d *DB) FindRow(ctx context.Context, table string, number uint64) (uint64, bool, error) {
	h, release := d.hold()
	defer release()
	f, err := h.file(table)
	if err != nil {
		return 0, false, err
	}
	return f.place(ctx, number)
}

func (d *DB) SummarizeColumn(ctx context.Context, table, column string) (*dbselectv1.ColumnSummary, error) {
	h, release := d.hold()
	defer release()
	f, err := h.file(table)
	if err != nil {
		return nil, err
	}
	return f.summarize(ctx, column)
}

func (Driver) PreviewFile(ctx context.Context, file *dbselectv1.DataFile, rows int) (*dbselectv1.FilePreview, error) {
	return preview(ctx, file, nil, rows)
}

func (d *DB) PreviewFile(ctx context.Context, file *dbselectv1.DataFile, rows int) (*dbselectv1.FilePreview, error) {
	h, release := d.hold()
	defer release()
	return preview(ctx, file, h.source.passwords, rows)
}

func preview(ctx context.Context, file *dbselectv1.DataFile, passwords map[string]string, rows int) (*dbselectv1.FilePreview, error) {
	path := file.GetPath()
	file = proto.CloneOf(file)
	file.SetPath(absolute(path))
	preview, err := previewFile(ctx, file, passwords[file.GetPath()], rows)
	if err == nil {
		return preview, nil
	}
	return nil, refusedFile(path, err)
}
