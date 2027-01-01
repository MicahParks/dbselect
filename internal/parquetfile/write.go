package parquetfile

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"

	"github.com/parquet-go/parquet-go"
	"github.com/parquet-go/parquet-go/compress"
	"github.com/parquet-go/parquet-go/compress/snappy"
	"github.com/parquet-go/parquet-go/encoding"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

const (
	// planRows are held before the first is written: most of what a type does not say shows in them.
	planRows = 1000
	// A row group ends at groupRows rows or groupBytes of text, and is held compressed until then.
	groupRows  = 500_000
	groupBytes = 64 << 20
	// dictionaryBytes is where a column of text stops looking its values up.
	dictionaryBytes = 1 << 20
)

// target is where a Writer's file goes, which it starts again where a type gives way.
type target interface {
	io.Writer
	// restart empties the target, and keeps what it held for the reader it returns; nil where it held nothing.
	restart(keep bool) (io.Closer, string, error)
	written() uint64
}

// Writer writes one result as a Parquet file: its columns once, its rows as they come, and its end. A column is
// written as the type the database gives it. A value that type does not hold makes the column's type give way to a
// wider one, and to text at last: the rows so far are read back and written again, so the statement never runs twice.
type Writer struct {
	engine  dbselectv1.Engine
	columns []outColumn
	out     target
	w       *parquet.GenericWriter[any]
	waiting []*dbselectv1.Row
	rows    []parquet.Row
	// written counts the rows given to w, group and size those of its open row group and their text.
	written uint64
	group   int
	size    int
	count   uint64
}

type outColumn struct {
	name string
	declared
	so span
	// truths are the texts that false and true had.
	truths [2]string
}

// NewWriter writes to a file, which it may read back.
func NewWriter(engine dbselectv1.Engine, file *os.File) *Writer {
	return &Writer{engine: valuesOf(engine), out: &diskFile{f: file}}
}

// valuesOf is the engine whose types a result of one has: a query across connections is SQLite's.
func valuesOf(engine dbselectv1.Engine) dbselectv1.Engine {
	if engine == dbselectv1.Engine_ENGINE_ACROSS {
		return dbselectv1.Engine_ENGINE_SQLITE
	}
	return engine
}

// Encode is a result whose every row is held, as the bytes of a file.
func Encode(engine dbselectv1.Engine, columns []*dbselectv1.ResultColumn, rows []*dbselectv1.Row) (file []byte, losses *dbselectv1.ParquetLosses, err error) {
	out := &memoryFile{}
	w := &Writer{engine: valuesOf(engine), out: out}
	if err := w.Columns(columns); err != nil {
		return nil, nil, err
	}
	w.waiting, w.count = rows, uint64(len(rows))
	if err := w.End(); err != nil {
		return nil, nil, err
	}
	return out.Bytes(), w.Losses(), nil
}

func (w *Writer) Columns(columns []*dbselectv1.ResultColumn) error {
	if len(columns) == 0 {
		return errors.New("a Parquet file holds at least one column, and this result has none")
	}
	names := map[string]bool{}
	for _, c := range columns {
		names[c.GetName()] = true
	}
	used := map[string]bool{}
	for i, c := range columns {
		name := c.GetName()
		if name == "" {
			name = fmt.Sprintf("column_%d", i+1)
		}
		// Most readers refuse a file that names two columns alike.
		for n, base := 2, name; used[name]; n++ {
			if next := fmt.Sprintf("%s_%d", base, n); !names[next] {
				name = next
			}
		}
		used[name] = true
		w.columns = append(w.columns, outColumn{name: name, declared: typeOf(w.engine, c)})
	}
	return nil
}

func (w *Writer) Rows(rows []*dbselectv1.Row) error {
	w.count += uint64(len(rows))
	if w.w == nil {
		w.waiting = append(w.waiting, rows...)
		if len(w.waiting) < planRows {
			return nil
		}
		return w.begin()
	}
	return w.write(rows)
}

// Count is how many rows the file holds.
func (w *Writer) Count() uint64 { return w.count }

// Written is how many bytes have reached the file, which are none until its first row group is full.
func (w *Writer) Written() uint64 { return w.out.written() }

// Losses are the columns whose type the file does not keep.
func (w *Writer) Losses() *dbselectv1.ParquetLosses {
	out := &dbselectv1.ParquetLosses{}
	for _, c := range w.columns {
		switch {
		case c.kind == kindText && !c.plain:
			out.SetAsText(append(out.GetAsText(), c.name))
		case c.kind == kindJSON && c.nested:
			out.SetNested(append(out.GetNested(), c.name))
		}
	}
	return out
}

func (w *Writer) End() (err error) {
	defer func() { err = failed(err, recover()) }()
	if w.w == nil {
		if err := w.begin(); err != nil {
			return err
		}
	}
	return w.w.Close()
}

// begin settles each column's type by the rows that wait, and writes them.
func (w *Writer) begin() (err error) {
	defer func() { err = failed(err, recover()) }()
	rows := w.waiting
	w.waiting = nil
	for i := range w.columns {
		// A type that gives way for one value may not hold one before it.
		for changed := true; changed; {
			changed = false
			for _, row := range rows {
				if text, null := cell(row, i); !null && w.columns[i].fit(text) {
					changed = true
				}
			}
		}
	}
	w.open()
	return w.write(rows)
}

// value is the type's, which for a boolean of a column that may hold anything takes one text for each truth: the rows
// before one that is no boolean are written again as the text they had.
func (c *outColumn) value(text string) (parquet.Value, bool) {
	v, ok := c.columnType.value(text)
	if !ok || !c.exact || c.kind != kindBoolean {
		return v, ok
	}
	had := &c.truths[0]
	if v.Boolean() {
		had = &c.truths[1]
	}
	if *had == "" {
		*had = text
	}
	return v, *had == text
}

// fit makes the column's type hold text, and reports whether it had to change.
func (c *outColumn) fit(text string) (changed bool) {
	for c.kind != kindText {
		if _, ok := c.value(text); ok {
			c.so.add(c.columnType, text)
			return changed
		}
		c.columnType, changed = c.widened(text, c.so), true
	}
	return changed
}

func cell(row *dbselectv1.Row, i int) (text string, null bool) {
	cells := row.GetCells()
	if i >= len(cells) || cells[i].GetIsNull() || cells[i].GetAbsent() {
		return "", true
	}
	return cells[i].GetText(), false
}

func (w *Writer) open() {
	root := make(record, len(w.columns))
	options := []parquet.WriterOption{
		parquet.Compression(&snappy.Codec{}),
		// Older readers know no other version of a page.
		parquet.DataPageVersion(1),
		parquet.DictionaryMaxBytes(dictionaryBytes),
		// Each page's header would hold its least and its greatest value whole, however long. The footer has them.
		parquet.DataPageStatistics(false),
	}
	for i, c := range w.columns {
		root[i] = field{Node: parquet.Optional(c.node()), name: c.name}
		if c.kind == kindText || c.kind == kindJSON || c.kind == kindBytes {
			// The footer would hold the least and the greatest value whole.
			options = append(options, parquet.SkipPageBounds(c.name))
		}
	}
	w.written, w.group, w.size = 0, 0, 0
	w.w = parquet.NewGenericWriter[any](w.out, append(options, parquet.NewSchema("schema", root))...)
}

func (w *Writer) write(rows []*dbselectv1.Row) (err error) {
	defer func() { err = failed(err, recover()) }()
	for _, row := range rows {
		values, size, misfit, err := w.encode(row)
		if err != nil {
			return err
		}
		if misfit {
			if err := w.again(row); err != nil {
				return err
			}
			if values, size, misfit, err = w.encode(row); err != nil || misfit {
				return errors.Join(err, errors.New("a value fits no type"))
			}
		}
		w.rows = append(w.rows, values)
		w.size += size
		w.group++
		if len(w.rows) == batchRows || w.group >= groupRows || w.size >= groupBytes {
			if err := w.flush(); err != nil {
				return err
			}
		}
	}
	return w.flush()
}

// encode is a row's values, or misfit where a column's type does not hold one.
func (w *Writer) encode(row *dbselectv1.Row) (values parquet.Row, size int, misfit bool, err error) {
	values = make(parquet.Row, len(w.columns))
	for i := range w.columns {
		c := &w.columns[i]
		text, null := cell(row, i)
		if null {
			values[i] = parquet.NullValue().Level(0, 0, i)
			continue
		}
		v, ok := c.value(text)
		if !ok {
			if c.kind == kindText {
				return nil, 0, false, fmt.Errorf("a value of %s is not UTF-8 text", c.name)
			}
			return nil, 0, true, nil
		}
		c.so.add(c.columnType, text)
		values[i] = v.Level(0, 1, i)
		size += len(text)
	}
	return values, size, false, nil
}

func (w *Writer) flush() error {
	if len(w.rows) > 0 {
		n, err := w.w.WriteRows(w.rows)
		w.written += uint64(n)
		if err != nil {
			return err
		}
		clear(w.rows)
		w.rows = w.rows[:0]
	}
	if w.group >= groupRows || w.size >= groupBytes {
		w.group, w.size = 0, 0
		return w.w.Flush()
	}
	return nil
}

// again makes the columns' types hold row, and writes the rows before it once more as those types.
func (w *Writer) again(row *dbselectv1.Row) error {
	if err := w.flush(); err != nil {
		return err
	}
	for i := range w.columns {
		if text, null := cell(row, i); !null {
			w.columns[i].fit(text)
		}
	}
	before := w.written
	if err := w.w.Close(); err != nil {
		return err
	}
	held, path, err := w.out.restart(before > 0)
	if err != nil {
		return err
	}
	w.open()
	if held == nil {
		return nil
	}
	defer func() { _ = held.Close() }()
	return w.replay(path)
}

func (w *Writer) replay(path string) error {
	file, err := open(path, true)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	all := make([]int, len(file.Columns))
	fit := make([]func(string) string, len(all))
	for i := range all {
		all[i] = i
		switch had := w.columns[i].truths; {
		case had != [2]string{}:
			fit[i] = func(text string) string {
				if text == "true" {
					return had[1]
				}
				return had[0]
			}
		case !w.columns[i].inUTC:
			fit[i] = Fit(file.Columns[i], nil, w.engine)
		}
	}
	return file.Read(context.Background(), all, 0, fit, w.write)
}

// failed is a panic of the library as an error.
func failed(err error, panicked any) error {
	if panicked == nil {
		return err
	}
	return fmt.Errorf("the rows could not be written as Parquet: %v", panicked)
}

// diskFile is a file on disk. What it held while it is written again waits in another beside it.
type diskFile struct {
	f *os.File
	n uint64
}

func (d *diskFile) Write(p []byte) (int, error) {
	n, err := d.f.Write(p)
	d.n += uint64(n)
	return n, err
}

func (d *diskFile) written() uint64 { return d.n }

func (d *diskFile) restart(keep bool) (io.Closer, string, error) {
	var held *scratch
	if keep {
		f, err := os.CreateTemp(filepath.Dir(d.f.Name()), filepath.Base(d.f.Name())+"-*")
		if err != nil {
			return nil, "", err
		}
		held = &scratch{f: f}
		_, err = d.f.Seek(0, io.SeekStart)
		if err == nil {
			_, err = io.Copy(f, d.f)
		}
		if err != nil {
			_ = held.Close()
			return nil, "", err
		}
	}
	d.n = 0
	err := d.f.Truncate(0)
	if err == nil {
		_, err = d.f.Seek(0, io.SeekStart)
	}
	if held == nil {
		return nil, "", err
	}
	if err != nil {
		_ = held.Close()
		return nil, "", err
	}
	return held, held.f.Name(), nil
}

type scratch struct{ f *os.File }

func (s *scratch) Close() error {
	return errors.Join(s.f.Close(), os.Remove(s.f.Name()))
}

// memoryFile is a file in memory, whose Writer is given every row before the first is written: no type gives way.
type memoryFile struct{ bytes.Buffer }

func (m *memoryFile) written() uint64 { return uint64(m.Len()) }

func (*memoryFile) restart(bool) (io.Closer, string, error) {
	return nil, "", errors.New("a type gave way after every value was read")
}

// record is a schema's root, which keeps its columns in the result's order: the library's own sorts them by name.
type record []parquet.Field

var group = parquet.Group{}

func (r record) Fields() []parquet.Field { return r }

type field struct {
	parquet.Node
	name string
}

func (f field) Name() string                           { return f.name }
func (f field) Value(base reflect.Value) reflect.Value { return base.FieldByName(f.name) }

func (record) ID() int                     { return 0 }
func (record) String() string              { return "record" }
func (record) Type() parquet.Type          { return group.Type() }
func (record) Optional() bool              { return false }
func (record) Repeated() bool              { return false }
func (record) Required() bool              { return true }
func (record) Leaf() bool                  { return false }
func (record) Encoding() encoding.Encoding { return nil }
func (record) Compression() compress.Codec { return nil }
func (record) GoType() reflect.Type        { return reflect.TypeFor[struct{}]() }
