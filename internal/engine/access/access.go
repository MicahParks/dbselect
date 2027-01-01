// Package access is the engine of a Microsoft Access database, an .mdb or an .accdb: a file that is only read, whose SQL
// is SQLite's. accessfile reads it, and filedb serves its tables.
package access

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/accessfile"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlite/filedb"
	"github.com/MicahParks/dbselect/internal/homedir"
)

type Driver struct{}

var _ engine.Driver = Driver{}

func (Driver) Traits() []engine.Traits {
	return []engine.Traits{{
		Engine:         dbselectv1.Engine_ENGINE_ACCESS,
		Name:           "Microsoft Access",
		File:           true,
		FilePassword:   true,
		EditorDialect:  "SQLite",
		FormatDialect:  "sqlite",
		ExplainAnalyze: true,
		Support:        support(),
	}}
}

func support() []engine.Support {
	out := []engine.Support{
		engine.Partial(dbselectv1.Capability_CAPABILITY_EXPLAIN, "the plan's steps, without estimates or costs"),
		engine.Full(dbselectv1.Capability_CAPABILITY_AI_READ_ONLY, "no statement can write"),
		engine.Full(dbselectv1.Capability_CAPABILITY_READ_ONLY_SESSION, "no statement can write"),
		engine.Full(dbselectv1.Capability_CAPABILITY_ER_DIAGRAM, "the relationships Access keeps"),
		engine.Partial(dbselectv1.Capability_CAPABILITY_DATA_COMPARE, "an Access database is compared with another database's tables and never written"),
		engine.NotApplicable(dbselectv1.Capability_CAPABILITY_RUN_ON_MANY, "a file is one database"),
	}
	named := map[dbselectv1.Capability]bool{dbselectv1.Capability_CAPABILITY_UNSPECIFIED: true}
	for _, s := range out {
		named[s.Capability] = true
	}
	for _, n := range slices.Sorted(maps.Keys(dbselectv1.Capability_name)) {
		if c := dbselectv1.Capability(n); !named[c] {
			out = append(out, engine.NotApplicable(c, "an Access database is only read"))
		}
	}
	return out
}

func (Driver) Describe(err error) *dbselectv1.QueryError { return describe(err) }

// CodePassword is the QueryError's of a file that asks for a password, or for another than it was given.
const CodePassword = "PASSWORD"

// openError is a file refused.
type openError struct {
	path string
	err  error
}

func (e *openError) Unwrap() error { return e.err }

func (e *openError) Error() string {
	var password *accessfile.PasswordError
	switch {
	case errors.As(e.err, &password) && password.Wrong:
		return "The password is not that of " + e.path + "."
	case errors.As(e.err, &password):
		return e.path + " is protected by a password."
	case errors.Is(e.err, fs.ErrNotExist):
		return "There is no file " + e.path + "."
	case errors.Is(e.err, fs.ErrPermission):
		return "The system does not let dbSelect read " + e.path + "."
	}
	return e.path + " was not opened: " + e.err.Error()
}

func describe(err error) *dbselectv1.QueryError {
	if refused, ok := errors.AsType[*openError](err); ok {
		b := dbselectv1.QueryError_builder{Message: proto.String(refused.Error())}
		if errors.As(refused.err, new(*accessfile.PasswordError)) {
			b.Code = proto.String(CodePassword)
		}
		return b.Build()
	}
	if none, ok := errors.AsType[*noRowsError](err); ok {
		return dbselectv1.QueryError_builder{Message: proto.String(none.Error())}.Build()
	}
	return filedb.Describe(err)
}

// DB is an Access database open as a connection.
type DB struct {
	*filedb.DB
	source *source

	mu sync.Mutex
	// exports stop the exports that run, by query ID.
	exports map[string]context.CancelFunc
}

var (
	_ engine.DB          = (*DB)(nil)
	_ engine.RowExporter = (*DB)(nil)
	_ engine.AccessFile  = (*DB)(nil)
)

func (Driver) Open(ctx context.Context, p engine.Params) (engine.DB, error) {
	path := homedir.Expand(strings.TrimSpace(p.File))
	if path == "" {
		return nil, engine.ErrNoTarget
	}
	if full, err := filepath.Abs(path); err == nil {
		path = full
	}
	file, err := accessfile.Open(ctx, path, p.Password)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, &openError{path: path, err: err}
	}
	s := newSource(file, path)
	db, err := filedb.Open(ctx, s)
	if err != nil {
		s.Close()
		return nil, err
	}
	return &DB{DB: db, source: s, exports: map[string]context.CancelFunc{}}, nil
}

// Info names the Access that made the file, where the engine beneath says which SQLite reads it.
func (d *DB) Info() engine.Info {
	info := d.DB.Info()
	info.ServerVersion = strings.TrimPrefix(d.source.file.Version.String(), "Access ")
	return info
}

func (d *DB) Describe(err error) *dbselectv1.QueryError { return d.source.explained(describe(err)) }

// explained is an error with what SQLite does not know: why a name the file has is no table.
func (s *source) explained(e *dbselectv1.QueryError) *dbselectv1.QueryError {
	_, name, ok := strings.Cut(e.GetMessage(), "no such table: ")
	if !ok || e.GetHint() != "" {
		return e
	}
	if none := s.noRows(strings.TrimPrefix(strings.TrimSpace(name), mainSchema+".")); none != nil {
		e.SetHint(none.Error())
	}
	return e
}

func (d *DB) Console(ctx context.Context) (engine.Console, error) {
	c, err := d.DB.Console(ctx)
	if err != nil {
		return nil, err
	}
	return &console{Console: c, source: d.source}, nil
}

type console struct {
	engine.Console
	source *source
}

func (c *console) Execute(ctx context.Context, p engine.ExecParams, send engine.Send) error {
	return c.Console.Execute(ctx, p, func(e *dbselectv1.ExecuteQueryResponse) error {
		if e.HasFailed() {
			e.GetFailed().SetError(c.source.explained(e.GetFailed().GetError()))
		}
		return send(e)
	})
}

// noRowsError is a table that is linked, or a query, neither of which has rows in the file.
type noRowsError struct{ why string }

func (e *noRowsError) Error() string { return e.why }

// noRows says why what has the name, but for the case of its letters, has no rows; nil where it is a table or nothing.
func (s *source) noRows(name string) *noRowsError {
	for i, l := range s.linked {
		if strings.EqualFold(l, name) {
			return &noRowsError{why: l + " is a linked table: its rows are in " + s.file.Linked[i].Where() + ", which dbSelect does not open"}
		}
	}
	for _, q := range s.queries {
		if strings.EqualFold(q, name) {
			return &noRowsError{why: q + " is a query saved in Access: dbSelect shows its SQL, which is Access's own, and does not run it"}
		}
	}
	return nil
}

func (d *DB) table(schema, name string) (*table, error) {
	if schema == mainSchema {
		for _, t := range d.source.tables {
			if t.name == name {
				return t, nil
			}
		}
		if none := d.source.noRows(name); none != nil {
			return nil, none
		}
	}
	return nil, fmt.Errorf("%w: %s.%s", engine.ErrRelationNotFound, schema, name)
}

// readError marks an error of the file's as one to tell whoever asked, but one of a context that ended.
func readError(ctx context.Context, err error) error {
	if err == nil || ctx.Err() != nil {
		return err
	}
	return filedb.Failure(err)
}

func (d *DB) Rows(ctx context.Context, p engine.RowsParams) (*dbselectv1.ResultSet, *dbselectv1.RowCount, error) {
	t, err := d.table(p.Schema, p.Name)
	if err != nil {
		return nil, nil, err
	}
	if len(p.Filters) > 0 || len(p.Sort) > 0 || strings.TrimSpace(p.Where) != "" {
		result, count, err := d.DB.Rows(ctx, p)
		if err == nil {
			// SQL says SQLite's types, and the file Access's.
			result.SetColumns(filedb.ResultColumns(t.columns))
		}
		return result, count, err
	}
	// In the file's own order a page is read where it is, however far down.
	if err := d.source.file.Changed(); err != nil {
		return nil, nil, readError(ctx, err)
	}
	read, err := t.scan(ctx, int64(min(p.Offset, 1<<62)))
	if err != nil {
		return nil, nil, readError(ctx, err)
	}
	var out []*dbselectv1.Row
	room := pageBytes
	for len(out) < int(p.Limit) && read.Next(ctx) {
		out = append(out, read.shown(&room))
	}
	if err := errors.Join(read.Err(), d.source.file.Changed()); err != nil {
		return nil, nil, readError(ctx, err)
	}
	return dbselectv1.ResultSet_builder{Columns: filedb.ResultColumns(t.columns), Rows: out}.Build(),
		dbselectv1.RowCount_builder{Value: proto.Uint64(uint64(t.Count())), Exact: proto.Bool(true)}.Build(), nil
}

// pageBytes is about how much of its rows' values a page of the grid shows.
const pageBytes = 32 << 20

// shown is the row as the grid has it. A value that cannot be read, or that is past what a page holds, says so in its
// cell.
func (r *rows) shown(room *int) *dbselectv1.Row {
	return r.cells(func(i int, v accessfile.Value) *dbselectv1.Cell {
		if v.Kind == accessfile.Bad {
			return dbselectv1.Cell_builder{IsNull: proto.Bool(true), Note: proto.String(v.Err.Error())}.Build()
		}
		n := len(v.Bytes)
		if n > *room {
			note := fmt.Sprintf("%.1f MB, too much for one page: export the table, or read the row by itself in SQL", float64(len(v.Bytes))/1e6)
			if len(v.Bytes) < 1e6 {
				note = fmt.Sprintf("%d bytes, and the page is full: export the table, or read the row by itself in SQL", len(v.Bytes))
			}
			return dbselectv1.Cell_builder{IsNull: proto.Bool(true), Note: &note}.Build()
		}
		*room -= n
		return nil
	})
}

// cells is the row's cells, one of them by instead where that is not nil.
func (r *rows) cells(instead func(i int, v accessfile.Value) *dbselectv1.Cell) *dbselectv1.Row {
	cells := make([]*dbselectv1.Cell, len(r.table.columns))
	for i := range cells {
		v := r.Rows.Value(i)
		if cells[i] = instead(i, v); cells[i] != nil {
			continue
		}
		if v.Kind == accessfile.Null {
			cells[i] = dbselectv1.Cell_builder{IsNull: proto.Bool(true)}.Build()
			continue
		}
		cells[i] = dbselectv1.Cell_builder{Text: proto.String(text(r.table.Table.Columns[i].Type, v))}.Build()
	}
	return dbselectv1.Row_builder{Cells: cells}.Build()
}

// text is a value as SQL's own result shows it.
func text(t accessfile.Type, v accessfile.Value) string {
	switch v.Kind {
	case accessfile.Whole:
		return strconv.FormatInt(v.Whole, 10)
	case accessfile.Real:
		return real(t, v.Real)
	case accessfile.Bytes:
		return `\x` + hex.EncodeToString(v.Bytes)
	}
	return string(v.Bytes)
}

// The most rows an export hands over at once, and about how many bytes.
const (
	exportRows  = 2000
	exportBytes = 8 << 20
)

// ExportRows reads a table in the file's order straight through. What is filtered or sorted is SQL's to read.
func (d *DB) ExportRows(ctx context.Context, queryID string, p engine.RowsParams, send func(columns []*dbselectv1.ResultColumn, rows []*dbselectv1.Row) error) error {
	t, err := d.table(p.Schema, p.Name)
	if err != nil {
		return err
	}
	columns := filedb.ResultColumns(t.columns)
	if len(p.Filters) > 0 || len(p.Sort) > 0 || strings.TrimSpace(p.Where) != "" {
		return d.DB.ExportRows(ctx, queryID, p, func(_ []*dbselectv1.ResultColumn, rows []*dbselectv1.Row) error { return send(columns, rows) })
	}
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	d.mu.Lock()
	d.exports[queryID] = stop
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		delete(d.exports, queryID)
	}()
	read, err := t.scan(ctx, 0)
	if err != nil {
		return readError(ctx, err)
	}
	var out []*dbselectv1.Row
	var bad error
	size := 0
	for read.Next(ctx) {
		out = append(out, read.cells(func(i int, v accessfile.Value) *dbselectv1.Cell {
			if size += len(v.Bytes); v.Kind == accessfile.Bad && bad == nil {
				bad = read.refused(i, v.Err)
			}
			return nil
		}))
		if bad != nil {
			return readError(ctx, bad)
		}
		if len(out) == exportRows || size > exportBytes {
			if err := send(columns, out); err != nil {
				return err
			}
			out, size = nil, 0
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err := read.Err(); err != nil {
		return readError(ctx, err)
	}
	// The last is sent though it is empty: it has the columns.
	return send(columns, out)
}

func (d *DB) Cancel(queryID string) bool {
	d.mu.Lock()
	stop, ok := d.exports[queryID]
	d.mu.Unlock()
	if ok {
		stop()
		return true
	}
	return d.DB.Cancel(queryID)
}

func (d *DB) Count(ctx context.Context, schema, name string, filters []*dbselectv1.ColumnFilter, condition string) (uint64, error) {
	if _, err := d.table(schema, name); err != nil {
		return 0, err
	}
	return d.DB.Count(ctx, schema, name, filters, condition)
}

func (d *DB) DistinctValues(ctx context.Context, schema, name, column string, limit uint32) ([]*dbselectv1.DistinctValue, bool, error) {
	if _, err := d.table(schema, name); err != nil {
		return nil, false, err
	}
	return d.DB.DistinctValues(ctx, schema, name, column, limit)
}

func (d *DB) AccessFile() *dbselectv1.AccessFile {
	f, o := d.source.file, d.source.file.Objects
	out := dbselectv1.AccessFile_builder{
		Path: &d.source.path, Version: proto.String(f.Version.String()), Encryption: &f.Encryption, Size: proto.Uint64(uint64(f.Size())),
		LockFile: proto.String(accessfile.Users(d.source.path)), Queries: proto.Uint32(uint32(len(f.Queries))), Relationships: proto.Uint32(uint32(len(f.Relationships))),
		Forms: proto.Uint32(uint32(o.Forms)), Reports: proto.Uint32(uint32(o.Reports)), Macros: proto.Uint32(uint32(o.Macros)), Modules: proto.Uint32(uint32(o.Modules)),
		Pages: proto.Uint32(uint32(o.Pages)), HiddenQueries: proto.Uint32(uint32(o.Hidden)), Problems: f.Problems,
	}
	if err := f.Changed(); err != nil {
		out.Changed = proto.String(err.Error())
	}
	tables := uint32(0)
	for _, t := range d.source.tables {
		if t.of == nil {
			tables++
		}
	}
	out.Tables = &tables
	for i, l := range f.Linked {
		out.Linked = append(out.Linked, dbselectv1.AccessLinkedTable_builder{Name: &d.source.linked[i], Source: &l.Table, Where: proto.String(l.Where())}.Build())
	}
	return out.Build()
}
