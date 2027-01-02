package files

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
	"weak"

	"github.com/MicahParks/dbselect/internal/csvfile"
	"github.com/MicahParks/dbselect/internal/editbook"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlite"
	"github.com/MicahParks/dbselect/internal/engine/sqlite/filedb"
)

// readyWait is how long the list of a compare's tables waits for a file to be read to its end.
const readyWait = time.Second

var _ engine.WrittenSource = (*DB)(nil)

// pickedBytes is about how much of two files' rows a match holds as it hands on each difference, and pickedRows how many
// at most.
const (
	pickedBytes = 32 << 20
	pickedRows  = 1 << 16
)

// writtenTable is an open file whose rows are compared as it has them.
type writtenTable interface {
	fileTable
	// opening is WrittenSource.Opening, and keeps no file in memory.
	opening() any
	// readWritten is WrittenReader.ReadWritten of the rows in where, every row where it is nil.
	readWritten(ctx context.Context, where *filedb.RowSet, columns []string, key func(out []byte, values [][]byte) []byte, row func(r engine.WrittenRow) error) error
}

func (h *held) written(table string) (writtenTable, error) {
	f, err := h.file(table)
	if err != nil {
		return nil, err
	}
	c, ok := f.(writtenTable)
	if !ok {
		return nil, fmt.Errorf("%s holds no rows that can be compared", table)
	}
	return c, nil
}

// matching are the rows of a table under a condition in SQL, nil where there is none.
func (h *held) matching(ctx context.Context, schema, table, where string) (*filedb.RowSet, error) {
	if strings.TrimSpace(where) == "" {
		return nil, nil
	}
	return h.db.Matching(ctx, schema, table, where)
}

func (d *DB) DataTables() []string {
	h, release := d.hold()
	defer release()
	var out []string
	for _, f := range h.source.open {
		for _, t := range f.tables() {
			if _, ok := t.(writtenTable); ok {
				out = append(out, t.Name())
			}
		}
	}
	return out
}

func (d *DB) Opening(table string) any {
	h, release := d.hold()
	defer release()
	f, err := h.written(table)
	if err != nil {
		return nil
	}
	return f.opening()
}

func (t *csvTable) opening() any { return weak.Make(t.file) }

func (d *DB) DataTable(ctx context.Context, schema, name string) (engine.DataTable, error) {
	h, release := d.hold()
	defer release()
	f, err := h.written(name)
	if err != nil {
		return engine.DataTable{}, err
	}
	// Its first rows say enough of a long file's columns to pair them: a compare waits for the rest itself.
	soon, cancel := context.WithTimeout(ctx, readyWait)
	defer cancel()
	rows := -1.0
	switch err := f.Ready(soon); {
	case err == nil:
		rows = float64(f.Count())
	case ctx.Err() != nil || !errors.Is(err, context.DeadlineExceeded):
		return engine.DataTable{}, err
	}
	out := engine.DataTable{Schema: schema, Name: name, Rows: rows, NoSync: "a file is never written"}
	excel, edited := false, false
	if t, ok := f.(*csvTable); ok {
		_, excel = t.format.(*sheet)
		edited = t.edited() != nil
	}
	for _, c := range filedb.ResultColumns(f.Columns()) {
		if edited && c.GetName() == editbook.MarkColumn {
			continue
		}
		out.Columns = append(out.Columns, engine.DataColumn{
			Name: c.GetName(), Declared: c.GetDataType(), Nullable: true, Type: engine.DataType{Kind: engine.KindWritten}, Excel: excel,
		})
	}
	return out, nil
}

func (d *DB) DataReader(context.Context, bool) (engine.DataReader, error) {
	h, release := d.hold()
	return &writtenReader{held: h, release: release}, nil
}

// writtenReader reads the files open as it began. One that changes on disk ends a read with an error, so all it reads
// is of one moment.
type writtenReader struct {
	*held
	release func()
}

func (r *writtenReader) Close() { r.release() }

func (*writtenReader) Moves() string { return "" }

func (*writtenReader) ReadData(context.Context, engine.DataStatement, []engine.DataColumn, func([][]byte) error) error {
	return errors.New("a file's rows are read by no SQL")
}

func (r *writtenReader) ReadWritten(ctx context.Context, table, where string, columns []string, key func(out []byte, values [][]byte) []byte, row func(r engine.WrittenRow) error) error {
	f, err := r.written(table)
	if err != nil {
		return err
	}
	rows, err := r.matching(ctx, sqlite.Schema, table, where)
	if err != nil {
		return err
	}
	return f.readWritten(ctx, rows, columns, key, row)
}

func (t *csvTable) places(columns []string) ([]int, error) {
	have := t.file.Columns()
	out := make([]int, len(columns))
	for i, name := range columns {
		if out[i] = slices.IndexFunc(have, func(c csvfile.Column) bool { return c.Name == name }); out[i] < 0 {
			return nil, fmt.Errorf("%s has no column %s now", t.name, name)
		}
	}
	return out, nil
}

func among(rows *filedb.RowSet) []csvfile.Filter {
	if rows == nil {
		return nil
	}
	return []csvfile.Filter{{Test: func(r *csvfile.Row) bool { return rows.Has(r.Number) }}}
}

func (t *csvTable) readWritten(ctx context.Context, where *filedb.RowSet, columns []string, key func(out []byte, values [][]byte) []byte, row func(r engine.WrittenRow) error) error {
	if err := t.file.Wait(ctx); err != nil {
		return err
	}
	places, err := t.places(columns)
	if err != nil {
		return err
	}
	fields := t.file.Stats().Fields
	scratch := sync.Pool{New: func() any { return new(make([][]byte, len(places))) }}
	out := engine.WrittenRow{Values: make([][]byte, len(places))}
	return t.file.Sorted(ctx, among(where), func(k []byte, r *csvfile.Row) ([]byte, error) {
		values := scratch.Get().(*[][]byte)
		defer scratch.Put(values)
		for i, at := range places {
			(*values)[i] = r.Value(at)
		}
		return key(k, *values), nil
	}, func(r *csvfile.Row) error {
		for i, at := range places {
			out.Values[i] = r.Value(at)
		}
		out.Number, out.Malformed = uint64(r.Label), t.malformed(r, fields)
		return row(out)
	})
}

const unreadBytes = "it has bytes its encoding cannot read"

// malformed says why a row's fields may stand under other columns than their own, or not read as they were written.
func (t *csvTable) malformed(r *csvfile.Row, fields int) string {
	if t.format != nil {
		if why := t.format.malformed(r); why != "" {
			return why
		}
		if slices.ContainsFunc(r.Problems(), func(p csvfile.CellProblem) bool { return t.format.issue(p.Kind) == "unreadable" }) {
			return unreadBytes
		}
		return ""
	}
	n := r.Len()
	extra := false
	for i := fields; i < n && !extra; i++ {
		// A delimiter at the end of each row moves no field.
		extra = r.Value(i) != nil
	}
	switch {
	case n < fields, extra:
		return fmt.Sprintf("it has %d fields where the file has %d columns", n, fields)
	case !r.Readable():
		return unreadBytes
	}
	return ""
}

func (d *DB) MatchWritten(ctx context.Context, table string, other engine.WrittenSource, theirs string, how engine.WrittenMatch, progress func(done float64)) (*engine.WrittenMatched, error) {
	if _, typed := other.(typedSource); typed {
		return match(ctx, d, table, other, theirs, how, progress)
	}
	o, ok := other.(*DB)
	if !ok {
		return nil, errors.New("only two files are compared with each other")
	}
	c := csvfile.Comparison{Key: how.Key, Progress: progress}
	var tables [2]*csvTable
	var columns [2][]string
	for _, p := range how.Columns {
		columns[0], columns[1] = append(columns[0], p.Own), append(columns[1], p.Other)
	}
	var places [2][]int
	for i, side := range []struct {
		db           *DB
		table, where string
	}{{d, table, how.Where}, {o, theirs, how.TheirWhere}} {
		h, release := side.db.hold()
		defer release()
		f, err := h.written(side.table)
		if err != nil {
			return nil, err
		}
		if tables[i], ok = f.(*csvTable); !ok {
			return nil, fmt.Errorf("%s is compared with no other file", side.table)
		}
		if err := tables[i].file.Wait(ctx); err != nil {
			return nil, err
		}
		rows, err := h.matching(ctx, sqlite.Schema, side.table, side.where)
		if err != nil {
			return nil, err
		}
		if places[i], err = tables[i].places(columns[i]); err != nil {
			return nil, err
		}
		if i == 0 {
			c.AFilters = among(rows)
		} else {
			c.BFilters = among(rows)
		}
	}
	for i, p := range how.Columns {
		c.Pairs = append(c.Pairs, csvfile.Pair{A: places[0][i], B: places[1][i], Numbers: p.Numbers, Dates: p.Dates, FoldCase: p.IgnoreCase, TrimSpace: p.TrimSpace})
	}
	a, b := tables[0].file, tables[1].file
	if how.Each != nil {
		c.Each = func(found *csvfile.Compared) error { return each(ctx, a, b, c.Pairs, found, how.Each) }
	}
	found, err := csvfile.Compare(ctx, a, b, c)
	if err != nil {
		return nil, err
	}
	out := &engine.WrittenMatched{
		Same: uint64(found.Same), Different: uint64(found.Different), OnlyOwn: uint64(found.OnlyA), OnlyOther: uint64(found.OnlyB), Repeated: uint64(found.RepeatedKeys),
	}
	if out.Differ, err = differences(ctx, a, b, c.Pairs, found.Differences, how.Shown); err != nil {
		return nil, err
	}
	if out.Own, err = differences(ctx, a, b, c.Pairs, found.InA, how.Shown); err != nil {
		return nil, err
	}
	if out.Other, err = differences(ctx, a, b, c.Pairs, found.InB, how.Shown); err != nil {
		return nil, err
	}
	for _, r := range found.Repeats[:min(len(found.Repeats), how.Shown)] {
		repeat := engine.WrittenRepeat{OwnRows: uint64(r.ARows), OtherRows: uint64(r.BRows)}
		if repeat.Own, err = writtenRows(ctx, a, r.A, places[0]); err != nil {
			return nil, err
		}
		if repeat.Other, err = writtenRows(ctx, b, r.B, places[1]); err != nil {
			return nil, err
		}
		out.Repeats = append(out.Repeats, repeat)
	}
	return out, nil
}

// each reads the rows of all that was found and hands on, a part of them at a time.
func each(ctx context.Context, a, b *csvfile.File, pairs []csvfile.Pair, found *csvfile.Compared, on func(d engine.WrittenDifference) error) error {
	size := int64(1)
	for _, f := range []*csvfile.File{a, b} {
		s := f.Stats()
		size += s.Size / max(1, s.Rows)
	}
	part := int(min(pickedRows, max(1, pickedBytes/size)))
	hand := func(list []csvfile.Difference, repeated bool) error {
		for some := range slices.Chunk(list, part) {
			read, err := differences(ctx, a, b, pairs, some, len(some))
			if err != nil {
				return err
			}
			for _, d := range read {
				d.Repeated = repeated
				if err := on(d); err != nil {
					return err
				}
			}
		}
		return nil
	}
	for _, list := range [][]csvfile.Difference{found.InA, found.Differences, found.InB} {
		if err := hand(list, false); err != nil {
			return err
		}
	}
	var rows []csvfile.Difference
	for i, r := range found.Repeats {
		for _, at := range r.A {
			rows = append(rows, csvfile.Difference{A: at, B: -1, Times: 1})
		}
		for _, at := range r.B {
			rows = append(rows, csvfile.Difference{A: -1, B: at, Times: 1})
		}
		if len(rows) >= part || i == len(found.Repeats)-1 {
			if err := hand(rows, true); err != nil {
				return err
			}
			rows = rows[:0]
		}
	}
	return nil
}

// writtenRows reads the rows that begin at offsets, their values their own.
func writtenRows(ctx context.Context, f *csvfile.File, offsets []int64, places []int) ([]engine.WrittenRow, error) {
	out := make([]engine.WrittenRow, len(offsets))
	err := f.Pick(ctx, offsets, func(i int, r *csvfile.Row) error {
		values := make([][]byte, len(places))
		for j, at := range places {
			values[j] = r.Value(at)
			if !r.Has(at) {
				out[i].Missing = append(out[i].Missing, j)
			}
		}
		out[i].Values, out[i].Number = engine.CloneValues(values), uint64(r.Label)
		return nil
	})
	return out, err
}

func differences(ctx context.Context, a, b *csvfile.File, pairs []csvfile.Pair, found []csvfile.Difference, shown int) ([]engine.WrittenDifference, error) {
	found = found[:min(len(found), shown)]
	out := make([]engine.WrittenDifference, len(found))
	for i, d := range found {
		out[i].Times = uint64(d.Times)
	}
	for _, side := range []struct {
		file   *csvfile.File
		offset func(csvfile.Difference) int64
		place  func(csvfile.Pair) int
		row    func(*engine.WrittenDifference) **engine.WrittenRow
	}{
		{a, func(d csvfile.Difference) int64 { return d.A }, func(p csvfile.Pair) int { return p.A }, func(d *engine.WrittenDifference) **engine.WrittenRow { return &d.Own }},
		{b, func(d csvfile.Difference) int64 { return d.B }, func(p csvfile.Pair) int { return p.B }, func(d *engine.WrittenDifference) **engine.WrittenRow { return &d.Other }},
	} {
		var offsets []int64
		var of []int
		for i, d := range found {
			if at := side.offset(d); at >= 0 {
				offsets, of = append(offsets, at), append(of, i)
			}
		}
		places := make([]int, len(pairs))
		for i, p := range pairs {
			places[i] = side.place(p)
		}
		rows, err := writtenRows(ctx, side.file, offsets, places)
		if err != nil {
			return nil, err
		}
		for i := range rows {
			*side.row(&out[of[i]]) = &rows[i]
		}
	}
	for i := range out {
		d := &out[i]
		if d.Own == nil || d.Other == nil {
			continue
		}
		for j, p := range pairs {
			if slices.Contains(d.Own.Missing, j) != slices.Contains(d.Other.Missing, j) || !p.Equal(d.Own.Values[j], d.Other.Values[j]) {
				d.Changed = append(d.Changed, j)
			}
		}
	}
	return out, nil
}
