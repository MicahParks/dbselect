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

func (d *backupSchema) MatchWritten(ctx context.Context, table string, other engine.WrittenSource, theirs string, how engine.WrittenMatch, progress func(done float64)) (*engine.WrittenMatched, error) {
	return match(ctx, d, table, other, theirs, how, progress)
}

func (d *backupSchema) inSchema() string { return d.schema }

func (d *backupSchema) writtenKinds(ctx context.Context, table string, columns []string) ([]engine.DataType, error) {
	named, err := d.typesOf(d.schema).DataTable(ctx, d.schema, table)
	if err != nil {
		return nil, err
	}
	out := make([]engine.DataType, len(columns))
	for i, name := range columns {
		at := slices.IndexFunc(named.Columns, func(c engine.DataColumn) bool { return c.Name == name })
		if at < 0 {
			return nil, fmt.Errorf("%s.%s has no column %s", d.schema, table, name)
		}
		out[i] = writtenKind(named.Columns[at].Type)
	}
	return out, nil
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
	why := r.backup.doubtOf(r.schema, func(*backupTable) bool { return true })
	return strings.TrimSuffix(why, ".")
}

// doubtOf says which of a schema's tables may have other rows once the backup is restored, and is empty where none may.
func (s *backupSource) doubtOf(schema string, among func(t *backupTable) bool) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failed != nil {
		return "The backup's log can't be read, which says whether its tables were written to while it was taken: " + s.failed.Error() + "."
	}
	var names []string
	n := 0
	for _, t := range s.tables {
		if t := t.(*backupTable); t.schema == schema && s.doubts[t] != "" && among(t) {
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
	return "Some rows may not be those a restore of the backup would give, in " + strings.Join(names, ", ") + ": what was written to while the backup was taken, holds rows of transactions that were rolled back, or keeps the history of a memory-optimized table."
}

// doubtsNamed is how many of the tables in doubt a compare names.
const doubtsNamed = 5

func (*backupReader) ReadData(context.Context, engine.DataStatement, []engine.DataColumn, func([][]byte) error) error {
	return errors.New("a backup's rows are read by no SQL")
}

// appendWritten is a value's text for a compare: a type of SQL Server's own as its driver there reads it.
func (t *backupTable) appendWritten(out []byte, i int, v bakfile.Value) []byte {
	if bakfile.Own(t.Table.Columns[i].Base) {
		return append(out, bytes.ToUpper(hex.AppendEncode(nil, v.Bytes))...)
	}
	if t.columns[i].Type == filedb.Boolean {
		return strconv.AppendInt(out, v.Integer, 10)
	}
	return t.appendShown(out, i, v)
}

// valuesOf reads a row's values at places, nil for NULL, each as text writes it, which is given the value's place in the
// table and in places. They hold until the next row's are read.
func (t *backupTable) valuesOf(places []int, text func(out []byte, at, i int, v bakfile.Value) ([]byte, error)) func(from *bakfile.Rows) ([][]byte, error) {
	// room is never nil: an empty value is a slice of it, and nil is NULL.
	values, room, ends := make([][]byte, len(places)), []byte{}, make([]int, len(places))
	return func(from *bakfile.Rows) ([][]byte, error) {
		room = room[:0]
		for i, at := range places {
			v, err := from.Value(at)
			if err != nil {
				return nil, err
			}
			if ends[i] = -1; !v.Null {
				if room, err = text(room, at, i, v); err != nil {
					return nil, err
				}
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
		return values, nil
	}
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
	values := t.valuesOf(places, func(out []byte, at, _ int, v bakfile.Value) ([]byte, error) { return t.appendWritten(out, at, v), nil })
	var made []byte
	err := t.inOrder(ctx, keep, func(from *bakfile.Rows) ([]byte, [][]byte, error) {
		read, err := values(from)
		if err != nil {
			return nil, nil, err
		}
		made = key(made[:0], read)
		return made, read, nil
	}, func(kept [][]byte, number int64) error {
		return row(engine.WrittenRow{Values: kept, Number: uint64(number) + 1})
	})
	if err != nil && ctx.Err() == nil {
		return &backupError{t.said(err)}
	}
	return err
}
