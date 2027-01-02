package files

import (
	"bytes"
	"cmp"
	"context"
	"encoding/hex"
	"errors"
	"slices"
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/bakfile"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlite/filedb"
)

// plain is a read of a table's rows as they stand, which needs no SQL.
func plain(p engine.RowsParams) bool {
	return len(p.Filters) == 0 && len(p.Sort) == 0 && strings.TrimSpace(p.Where) == ""
}

// appendShown is a value's text, as SQL over the backup shows it too.
func (t *backupTable) appendShown(out []byte, i int, v bakfile.Value) []byte {
	switch t.columns[i].Type {
	case filedb.Integer, filedb.Boolean:
		return strconv.AppendInt(out, v.Integer, 10)
	case filedb.Real:
		return strconv.AppendFloat(out, v.Real, 'g', -1, t.bits(i))
	case filedb.Blob:
		return hex.AppendEncode(append(out, `\x`...), v.Bytes)
	}
	if bakfile.Own(t.Table.Columns[i].Base) {
		return t.appendOwnShown(out, i, v.Bytes)
	}
	return append(out, v.Bytes...)
}

func (t *backupTable) bits(i int) int {
	if t.Table.Columns[i].Base == "real" {
		return 32
	}
	return 64
}

func (t *backupTable) row(r *bakfile.Rows) (*dbselectv1.Row, int, error) {
	cells := make([]*dbselectv1.Cell, len(t.columns))
	size := 0
	for i := range cells {
		v, err := r.Value(i)
		if err != nil {
			return nil, 0, err
		}
		if v.Null {
			cells[i] = dbselectv1.Cell_builder{IsNull: proto.Bool(true)}.Build()
			continue
		}
		text := t.appendShown(nil, i, v)
		size += len(text)
		cells[i] = dbselectv1.Cell_builder{Text: new(string(text))}.Build()
	}
	return dbselectv1.Row_builder{Cells: cells}.Build(), size, nil
}

func (s *backupSource) rowsOf(schema, name string) (*backupTable, error) {
	t := s.table(schema, name)
	if t == nil {
		if view, err := s.module(schema, name, bakfile.View); err == nil {
			return nil, &backupViewError{view}
		}
		_, err := s.module(schema, name)
		return nil, err
	}
	if err := t.Ready(context.Background()); err != nil {
		return nil, &backupError{err}
	}
	return t, nil
}

// backupError is a reason a backup's rows are not read, in words for whoever asked for them.
type backupError struct{ err error }

func (e *backupError) Error() string { return e.err.Error() }
func (e *backupError) Unwrap() error { return e.err }

func (t *backupTable) failed(ctx context.Context, err error) error {
	if err == nil || ctx.Err() != nil {
		return err
	}
	return &backupError{t.said(err)}
}

func (d *backupDB) Rows(ctx context.Context, p engine.RowsParams) (*dbselectv1.ResultSet, *dbselectv1.RowCount, error) {
	s, release := d.open()
	defer release()
	t, err := s.rowsOf(p.Schema, p.Name)
	if err != nil {
		return nil, nil, err
	}
	if !plain(p) {
		return d.inner.Rows(ctx, p)
	}
	rows, count, err := t.browse(ctx, int64(p.Offset), int64(p.Limit))
	if err != nil {
		return nil, nil, t.failed(ctx, err)
	}
	return dbselectv1.ResultSet_builder{Columns: filedb.ResultColumns(t.columns), Rows: rows}.Build(), count, nil
}

// countedAtOnce is how many rows a table has at most for a page of it to say their number for certain, which reads it
// through. The number a longer one keeps of its own is close, and is shown as such.
const countedAtOnce = 200_000

// browse reads a page in the table's own order, which a backup cut short has as far as it goes.
func (t *backupTable) browse(ctx context.Context, offset, limit int64) ([]*dbselectv1.Row, *dbselectv1.RowCount, error) {
	var out []*dbselectv1.Row
	reached, cut := t.source.cut(t)
	if cut && reached > 0 {
		if limit = min(limit, reached-offset); limit <= 0 {
			return nil, dbselectv1.RowCount_builder{Value: proto.Uint64(uint64(reached)), Exact: proto.Bool(true)}.Build(), nil
		}
	}
	rows, err := t.Table.Scan(ctx, offset)
	if err == nil {
		defer rows.Close()
		for int64(len(out)) < limit && rows.Next(ctx) {
			row, _, err := t.row(rows)
			if err != nil {
				return nil, nil, err
			}
			row.SetNumber(uint64(offset) + uint64(len(out)) + 1)
			out = append(out, row)
		}
		err = rows.Err()
	}
	if err == nil {
		err = t.source.backup.Changed()
	}
	n, exact := t.Known()
	if err == nil && !cut && !exact && t.Rows <= countedAtOnce {
		if n, err = t.reach(ctx); err == nil {
			exact = true
		}
	}
	switch {
	case err == nil && cut:
		n, exact = reached, true
	case errors.As(err, new(*bakfile.CutError)) && (len(out) > 0 || offset > 0):
		// What is here is shown, and the table is marked as cut short.
		n, exact = offset+int64(len(out)), false
	case err != nil:
		return nil, nil, err
	case !exact:
		n = max(t.Rows, offset+int64(len(out)))
		if int64(len(out)) == limit && limit > 0 {
			n = max(n, offset+limit+1)
		}
	}
	return out, dbselectv1.RowCount_builder{Value: proto.Uint64(uint64(n)), Exact: &exact}.Build(), nil
}

func (d *backupDB) Count(ctx context.Context, schema, name string, filters []*dbselectv1.ColumnFilter, where string) (uint64, error) {
	s, release := d.open()
	defer release()
	t, err := s.rowsOf(schema, name)
	if err != nil {
		return 0, err
	}
	if !plain(engine.RowsParams{Filters: filters, Where: where}) {
		return d.inner.Count(ctx, schema, name, filters, where)
	}
	n, err := t.counted(ctx)
	return uint64(n), t.failed(ctx, err)
}

// reach is how many rows can be read before the first page that is not in the file.
func (t *backupTable) reach(ctx context.Context) (int64, error) {
	rows, err := t.Table.Scan(ctx, 0)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	n := int64(0)
	for rows.Next(ctx) {
		n++
	}
	return n, rows.Err()
}

// counted reads the table through, but for its values.
func (t *backupTable) counted(ctx context.Context) (int64, error) {
	if n, ok := t.Known(); ok {
		return n, nil
	}
	n, err := t.reach(ctx)
	if err != nil {
		return 0, err
	}
	return n, t.source.backup.Changed()
}

const (
	// exportRows and exportBytes are how much of a table is sent at a time.
	exportRows  = 2000
	exportBytes = 8 << 20
)

func (d *backupDB) ExportRows(ctx context.Context, queryID string, p engine.RowsParams, send func(columns []*dbselectv1.ResultColumn, rows []*dbselectv1.Row) error) error {
	s, release := d.open()
	defer release()
	t, err := s.rowsOf(p.Schema, p.Name)
	if err != nil {
		return err
	}
	if lost, err := t.Lost(ctx); err != nil {
		return t.failed(ctx, err)
	} else if lost > 0 {
		return &backupError{&bakfile.CutError{What: "the backup is cut short, and " + t.name + " is not all in it"}}
	}
	if !plain(p) {
		return d.inner.ExportRows(ctx, queryID, p, send)
	}
	ctx, stop := d.exporting(ctx, queryID)
	defer stop()
	columns := filedb.ResultColumns(t.columns)
	rows, err := t.Table.Scan(ctx, 0)
	if err != nil {
		return t.failed(ctx, err)
	}
	defer rows.Close()
	var batch []*dbselectv1.Row
	held := 0
	for rows.Next(ctx) {
		row, size, err := t.row(rows)
		if err != nil {
			return t.failed(ctx, err)
		}
		batch = append(batch, row)
		if held += size; len(batch) < exportRows && held < exportBytes {
			continue
		}
		if err := send(columns, batch); err != nil {
			return err
		}
		batch, held = nil, 0
	}
	err = rows.Err()
	if err == nil {
		err = s.backup.Changed()
	}
	if err != nil {
		return t.failed(ctx, err)
	}
	return send(columns, batch)
}

// exporting has Cancel stop an export by its query's ID.
func (d *backupDB) exporting(ctx context.Context, queryID string) (context.Context, func()) {
	ctx, cancel := context.WithCancel(ctx)
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.exports == nil {
		d.exports = map[string]context.CancelFunc{}
	}
	d.exports[queryID] = cancel
	return ctx, func() {
		cancel()
		d.mu.Lock()
		defer d.mu.Unlock()
		delete(d.exports, queryID)
	}
}

func (d *backupDB) Cancel(queryID string) bool {
	d.mu.Lock()
	cancel := d.exports[queryID]
	d.mu.Unlock()
	if cancel != nil {
		cancel()
		return true
	}
	return d.inner.Cancel(queryID)
}

// inOrder hands on a table's rows by the order of their keys, those of one key in the table's order. It holds as many of
// the least as fit in memory, and reads the table again for the next, or once for all of them where it is in order.
func (t *backupTable) inOrder(ctx context.Context, keep func(number int64) bool, read func(r *bakfile.Rows) (key []byte, row [][]byte, err error), send func(row [][]byte, number int64) error) error {
	type held struct {
		key    []byte
		number int64
		row    [][]byte
		size   int64
	}
	compare := func(a, b *held) int {
		if c := bytes.Compare(a.key, b.key); c != 0 {
			return c
		}
		return int(a.number - b.number)
	}
	var last *held
	var before []byte
	ordered, first := true, true
	for {
		var least []*held
		var memory int64
		var bound *held
		pass := func() error {
			rows, err := t.Table.Scan(ctx, 0)
			if err != nil {
				return err
			}
			defer rows.Close()
			for number := int64(0); rows.Next(ctx); number++ {
				if keep != nil && !keep(number) {
					continue
				}
				key, row, err := read(rows)
				if err != nil {
					return err
				}
				if first && ordered {
					ordered = bytes.Compare(before, key) <= 0
					before = append(before[:0], key...)
				}
				h := &held{key: key, number: number, row: row, size: int64(len(key)) + 160}
				if last != nil && compare(h, last) <= 0 || bound != nil && compare(h, bound) >= 0 {
					continue
				}
				h.key = bytes.Clone(key)
				h.row = make([][]byte, len(row))
				for i, v := range row {
					if v != nil {
						h.row[i] = append([]byte{}, v...)
					}
					h.size += int64(len(v)) + 24
				}
				least = append(least, h)
				if memory += h.size; memory <= queryMemory {
					continue
				}
				slices.SortFunc(least, compare)
				for memory > queryMemory/2 && len(least) > 1 {
					end := least[len(least)-1]
					memory -= end.size
					bound = &held{key: end.key, number: end.number}
					least[len(least)-1] = nil
					least = least[:len(least)-1]
				}
			}
			return rows.Err()
		}
		if err := pass(); err != nil {
			return err
		}
		slices.SortFunc(least, compare)
		for _, h := range least {
			if err := send(h.row, h.number); err != nil {
				return err
			}
		}
		if bound == nil {
			return t.source.backup.Changed()
		}
		last = least[len(least)-1]
		last.row = nil
		if first && ordered {
			return t.from(ctx, last.number+1, keep, read, send)
		}
		first = false
	}
}

// from hands on a table's rows from one of them on, in the table's order.
func (t *backupTable) from(ctx context.Context, number int64, keep func(number int64) bool, read func(r *bakfile.Rows) (key []byte, row [][]byte, err error), send func(row [][]byte, number int64) error) error {
	rows, err := t.Table.Scan(ctx, number)
	if err != nil {
		return err
	}
	defer rows.Close()
	for ; rows.Next(ctx); number++ {
		if keep != nil && !keep(number) {
			continue
		}
		_, row, err := read(rows)
		if err != nil {
			return err
		}
		if err := send(row, number); err != nil {
			return err
		}
	}
	return cmp.Or(rows.Err(), t.source.backup.Changed())
}
