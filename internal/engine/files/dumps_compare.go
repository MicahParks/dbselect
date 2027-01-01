package files

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"slices"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/dumpfile"
	"github.com/MicahParks/dbselect/internal/engine"
)

var (
	_ engine.DataSource    = (*dumpDB)(nil)
	_ engine.SchemaSource  = (*dumpDB)(nil)
	_ engine.WrittenSource = (*dumpSchema)(nil)
)

// dumpSchema is one schema of a dump, whose tables are compared by their names in it.
type dumpSchema struct {
	*dumpDB
	schema string
}

func (d *dumpDB) InSchema(schema string) engine.DataSource { return &dumpSchema{d, schema} }

func (d *dumpDB) DataTable(ctx context.Context, schema, name string) (engine.DataTable, error) {
	s, release := d.open()
	defer release()
	if err := s.rowsOf(schema, name); err != nil {
		return engine.DataTable{}, err
	}
	t := s.written(schema, name)
	if t == nil {
		return engine.DataTable{}, fmt.Errorf("%w: %s.%s", engine.ErrRelationNotFound, schema, name)
	}
	soon, cancel := context.WithTimeout(ctx, readyWait)
	defer cancel()
	rows := -1.0
	switch err := t.Ready(soon); {
	case err == nil:
		rows = float64(t.Count())
	case ctx.Err() != nil:
		return engine.DataTable{}, ctx.Err()
	case errors.As(err, new(*dumpfile.CutError)), errors.Is(err, dumpfile.ErrStopped), errors.Is(err, context.DeadlineExceeded):
		// Its compare says so, and the other tables' do without it.
	default:
		return engine.DataTable{}, err
	}
	out := engine.DataTable{Schema: schema, Name: name, Rows: rows, NoSync: "a dump is never written"}
	own, key := t.ColumnsNow(), t.Key()
	for i, c := range t.columns {
		column := engine.DataColumn{Name: c.Name, Declared: c.Declared, Nullable: !own[i].NotNull, Type: engine.DataType{Kind: engine.KindWritten}}
		if own[i].Hidden() {
			column.Type = engine.DataType{Kind: engine.KindNone, Why: "dbSelect does not show its secrets"}
		}
		if s.dump.Postgres() {
			column.Native = &engine.NativeType{Engine: dbselectv1.Engine_ENGINE_POSTGRESQL, Own: postgresType(c.Declared)}
		}
		out.Columns = append(out.Columns, column)
	}
	for _, name := range key {
		if i := slices.IndexFunc(own, func(c dumpfile.Column) bool { return c.Name == name }); i >= 0 && i < len(t.columns) {
			out.Key = append(out.Key, t.columns[i].Name)
		}
	}
	return out, nil
}

var modifier = regexp.MustCompile(`\([^)]*\)`)

// postgresType is a type as the server names it where public is searched, which pg_dump names with every schema.
func postgresType(declared string) string {
	name := strings.ReplaceAll(strings.TrimSpace(modifier.ReplaceAllString(declared, "")), "  ", " ")
	if unquoted := strings.ReplaceAll(name, `"`, ""); unquoted == strings.ToLower(unquoted) && unquoted != "char" {
		name = unquoted
	}
	return strings.TrimPrefix(strings.TrimPrefix(name, "pg_catalog."), "public.")
}

// written is a table by the name the dump has it under, by which it is paired with a database's own, or by its name
// here.
func (s *dumpSource) written(schema, name string) *dumpTable {
	for _, t := range s.Tables() {
		if t := t.(*dumpTable); t.schema == schema && t.Table.Name == name {
			return t
		}
	}
	return s.table(schema, name)
}

func (d *dumpDB) DataReader(context.Context, bool) (engine.DataReader, error) {
	return nil, errors.New("a dump's rows are read by its schemas")
}

func (d *dumpSchema) DataReader(context.Context, bool) (engine.DataReader, error) {
	h, release := d.inner.hold()
	return &dumpReader{held: h, schema: d.schema, release: release}, nil
}

func (d *dumpSchema) DataTables() []string {
	s, release := d.open()
	defer release()
	var out []string
	for _, t := range s.Tables() {
		// A partition's rows are its table's.
		if t := t.(*dumpTable); t.schema == d.schema && !t.Partition() && !t.Foreign() {
			out = append(out, t.Table.Name)
		}
	}
	return out
}

func (d *dumpSchema) Opening(string) any {
	s, release := d.open()
	defer release()
	return s.opening
}

func (d *dumpSchema) MatchWritten(ctx context.Context, table string, other engine.WrittenSource, theirs string, how engine.WrittenMatch, progress func(done float64)) (*engine.WrittenMatched, error) {
	if _, backup := other.(*backupSchema); backup {
		return nil, errBackupMatched
	}
	return match(ctx, d, table, other, theirs, how, progress)
}

// dumpReader reads a schema of the dump open as it began.
type dumpReader struct {
	*held
	schema  string
	release func()
}

var _ engine.WrittenReader = (*dumpReader)(nil)

func (r *dumpReader) Close() { r.release() }

func (*dumpReader) Moves() string { return "" }

func (*dumpReader) ReadData(context.Context, engine.DataStatement, []engine.DataColumn, func([][]byte) error) error {
	return errors.New("a dump's rows are read by no SQL")
}

// keptRow is a row a share holds.
type keptRow struct {
	values  [][]byte
	number  int64
	missing []int
	why     string
}

func (r *dumpReader) ReadWritten(ctx context.Context, table, where string, columns []string, key func(out []byte, values [][]byte) []byte, row func(r engine.WrittenRow) error) error {
	t := r.dump.written(r.schema, table)
	if t == nil {
		return fmt.Errorf("%w: %s.%s", engine.ErrRelationNotFound, r.schema, table)
	}
	places := make([]int, len(columns))
	for i, name := range columns {
		var err error
		if places[i], err = t.place(name); err != nil {
			return err
		}
	}
	tests, err := r.tests(ctx, t, r.schema, where)
	if err != nil {
		return err
	}
	// MySQL's BIT is a number to a compare.
	bits := make([]bool, len(places))
	for i, at := range places {
		bits[i] = !r.dump.dump.Postgres() && strings.HasPrefix(strings.ToLower(t.columns[at].Declared), "bit")
	}
	values := make([][]byte, len(places))
	read := func(from *dumpfile.Rows) {
		for i, at := range places {
			v := from.Values()[at]
			if values[i] = t.shown(at, v); bits[i] && v.Kind == dumpfile.Bytes {
				values[i] = new(big.Int).SetBytes(v.Data).Append(nil, 10)
			}
		}
	}
	return shares(ctx, t, tests, func(out []byte, from *dumpfile.Rows) []byte {
		read(from)
		return key(out, values)
	}, func(from *dumpfile.Rows) keptRow {
		out := keptRow{number: from.Number(), values: make([][]byte, len(values))}
		read(from)
		for i, v := range values {
			if v != nil {
				out.values[i] = append([]byte{}, v...)
			} else if from.Values()[places[i]].Kind == dumpfile.Absent {
				out.missing = append(out.missing, i)
			}
		}
		if n := len(from.Extra()); n > 0 {
			out.why = fmt.Sprintf("it has %d values more than the table has columns", n)
		} else if from.Short() {
			out.why = "it has fewer values than its statement names"
		}
		return out
	}, func(kept keptRow) int {
		n := 64 + 24*len(kept.values)
		for _, v := range kept.values {
			n += len(v)
		}
		return n
	}, func(_ []byte, kept keptRow) error {
		return row(engine.WrittenRow{Values: slices.Clone(kept.values), Number: uint64(kept.number), Missing: kept.missing, Malformed: kept.why})
	})
}
