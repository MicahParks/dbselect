package files

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/bakfile"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlite/filedb"
)

var (
	_ engine.DataSource    = (*backupDB)(nil)
	_ engine.SchemaSource  = (*backupDB)(nil)
	_ engine.WrittenSource = (*backupSchema)(nil)
	_ engine.WrittenReader = (*backupReader)(nil)
)

var errBackupMatched = errors.New("a backup is compared with a database's tables, and not yet with a file, a dump, or another backup")

// backupSchema is one schema of a backup, whose tables are compared by their names in it.
type backupSchema struct {
	*backupDB
	schema string
}

func (d *backupDB) InSchema(schema string) engine.DataSource { return &backupSchema{d, schema} }

// written is a table by its own name, by which it is paired with a database's, or by its name here.
func (s *backupSource) written(schema, name string) *backupTable {
	for _, t := range s.tables {
		if t := t.(*backupTable); t.schema == schema && t.Table.Name == name {
			return t
		}
	}
	return s.table(schema, name)
}

func (d *backupDB) DataTable(ctx context.Context, schema, name string) (engine.DataTable, error) {
	s, release := d.open()
	defer release()
	t := s.written(schema, name)
	if t == nil {
		_, err := s.rowsOf(schema, name)
		return engine.DataTable{}, err
	}
	if err := t.Ready(ctx); err != nil {
		return engine.DataTable{}, &backupError{err}
	}
	out := engine.DataTable{Schema: schema, Name: name, Rows: float64(t.Count()), NoSync: "a backup is never written"}
	for i, c := range t.columns {
		own := t.Table.Columns[i]
		out.Columns = append(out.Columns, engine.DataColumn{
			Name: c.Name, Declared: c.Declared, Nullable: own.Nullable, Type: engine.DataType{Kind: engine.KindWritten},
			Native: &engine.NativeType{Engine: dbselectv1.Engine_ENGINE_SQLSERVER, Own: own.Base},
		})
		if t.Key != nil && slices.Contains(t.Key.Columns, own.Name) {
			out.Key = append(out.Key, c.Name)
		}
	}
	if t.Key != nil && len(out.Key) != len(t.Key.Columns) {
		out.Key = nil
	}
	return out, nil
}

func (d *backupDB) DataReader(context.Context, bool) (engine.DataReader, error) {
	return nil, errors.New("a backup's rows are read by its schemas")
}

func (d *backupSchema) DataReader(ctx context.Context, _ bool) (engine.DataReader, error) {
	h, release := d.inner.hold()
	select {
	case <-h.backup.settled:
	case <-ctx.Done():
		release()
		return nil, ctx.Err()
	}
	return &backupReader{held: h, schema: d.schema, release: release}, nil
}

func (d *backupSchema) DataTables() []string {
	s, release := d.open()
	defer release()
	var out []string
	for _, t := range s.tables {
		if t := t.(*backupTable); t.schema == d.schema {
			out = append(out, t.Table.Name)
		}
	}
	return out
}

func (d *backupSchema) Opening(string) any {
	s, release := d.open()
	defer release()
	return s.opening
}

func (d *backupSchema) MatchWritten(context.Context, string, engine.WrittenSource, string, engine.WrittenMatch, func(done float64)) (*engine.WrittenMatched, error) {
	return nil, errBackupMatched
}

// backupReader reads a schema of the backup open as it began.
type backupReader struct {
	*held
	schema  string
	release func()
}

func (r *backupReader) Close() { r.release() }

// Moves names the tables whose rows a restore may give otherwise.
func (r *backupReader) Moves() string {
	s := r.backup
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failed != nil {
		return "the backup's log can't be read, which says whether its tables were written to while it was taken: " + s.failed.Error()
	}
	var names []string
	n := 0
	for _, t := range s.tables {
		if t := t.(*backupTable); t.schema == r.schema && s.doubts[t] != "" {
			if n++; n <= doubtsNamed {
				names = append(names, t.name)
			}
		}
	}
	if n == 0 {
		return ""
	}
	if n > doubtsNamed {
		names = append(names, fmt.Sprintf("%d more tables", n-doubtsNamed))
	}
	return "some rows may not be those a restore of the backup would give, in " + strings.Join(names, ", ")
}

// doubtsNamed is how many of the tables in doubt a compare names.
const doubtsNamed = 5

func (*backupReader) ReadData(context.Context, engine.DataStatement, []engine.DataColumn, func([][]byte) error) error {
	return errors.New("a backup's rows are read by no SQL")
}

// appendWritten is a value's text for a compare: a type of SQL Server's own as its driver there reads it.
func (t *backupTable) appendWritten(out []byte, i int, v bakfile.Value) []byte {
	switch t.Table.Columns[i].Base {
	case "hierarchyid", "geometry", "geography":
		return append(out, bytes.ToUpper(hex.AppendEncode(nil, v.Bytes))...)
	}
	if t.columns[i].Type == filedb.Boolean {
		return strconv.AppendInt(out, v.Integer, 10)
	}
	return t.appendShown(out, i, v)
}

func (r *backupReader) ReadWritten(ctx context.Context, table, where string, columns []string, key func(out []byte, values [][]byte) []byte, row func(r engine.WrittenRow) error) error {
	t := r.backup.written(r.schema, table)
	if t == nil {
		return fmt.Errorf("%w: %s.%s", engine.ErrRelationNotFound, r.schema, table)
	}
	places := make([]int, len(columns))
	for i, name := range columns {
		if places[i] = slices.IndexFunc(t.columns, func(c filedb.Column) bool { return c.Name == name }); places[i] < 0 {
			return fmt.Errorf("%s.%s has no column %s", r.schema, table, name)
		}
	}
	var keep func(number int64) bool
	if where != "" {
		set, err := r.db.MatchingOf(ctx, r.schema, t.name, where)
		if err != nil {
			return err
		}
		keep = set.Has
	}
	values, room, ends := make([][]byte, len(places)), []byte(nil), make([]int, len(places))
	var made []byte
	err := t.inOrder(ctx, keep, func(from *bakfile.Rows) ([]byte, [][]byte, error) {
		room = room[:0]
		for i, at := range places {
			v, err := from.Value(at)
			if err != nil {
				return nil, nil, err
			}
			if ends[i] = -1; !v.Null {
				room = t.appendWritten(room, at, v)
				ends[i] = len(room)
			}
		}
		begin := 0
		for i, end := range ends {
			if values[i] = nil; end >= 0 {
				values[i] = room[begin:end:end]
				begin = end
			}
		}
		made = key(made[:0], values)
		return made, values, nil
	}, func(kept [][]byte, number int64) error {
		return row(engine.WrittenRow{Values: kept, Number: uint64(number) + 1})
	})
	if err != nil && ctx.Err() == nil {
		return &backupError{err}
	}
	return err
}
