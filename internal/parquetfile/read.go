package parquetfile

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"unicode/utf8"

	"github.com/parquet-go/parquet-go"
	"github.com/parquet-go/parquet-go/format"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/infile"
)

const (
	// batchRows and batchBytes end a batch of rows given to a reader's caller.
	batchRows  = 500
	batchBytes = 1 << 20
	// valueBytes is what one value of a list takes in memory beside its bytes: a row's lists are held whole.
	valueBytes = 32
	// readBuffer is what each column reads ahead of the disk.
	readBuffer = 64 << 10
	// valueBuffer is how many values of a column are taken from a page at a time.
	valueBuffer = 128
)

// File is a Parquet file open to be read.
type File struct {
	Columns []Column
	// Rows is how many the file holds, Size its bytes.
	Rows uint64
	Size int64
	// Version names the file as it is: it changes when the file is written again.
	Version string

	r     io.ReaderAt
	close func() error
	meta  *format.FileMetaData
	file  *parquet.File
	nodes []*node
	// limit is the most text its rows may come to; 0 is none, for a file this package wrote itself.
	limit int64
}

// Open reads a file's columns. The caller closes it.
func Open(path string) (*File, error) {
	return open(path, false)
}

func open(path string, own bool) (*File, error) {
	f, info, err := infile.Open(path)
	if errors.Is(err, infile.ErrNotFile) {
		return nil, ErrNotParquet
	}
	if err != nil {
		return nil, err
	}
	out, err := read(f, info.Size(), own)
	if err != nil {
		return nil, errors.Join(err, f.Close())
	}
	out.close = f.Close
	out.Version = fmt.Sprintf("%d-%d", info.Size(), info.ModTime().UnixNano())
	return out, nil
}

func read(r io.ReaderAt, size int64, own bool) (out *File, err error) {
	defer func() { err = recovered(err, recover()) }()
	out = &File{r: r, Size: size}
	if out.meta, err = readFooter(r, size); err != nil {
		return nil, err
	}
	if !own {
		out.limit = max(minUnpacked, unpackedRatio*size)
	}
	var claimed int64
	for _, g := range out.meta.RowGroups {
		out.Rows += uint64(g.NumRows)
		for i := range g.Columns {
			if n := g.Columns[i].MetaData.TotalUncompressedSize; n > 0 {
				claimed += min(n, 1<<50)
			}
		}
	}
	if out.limit > 0 && claimed > out.limit {
		return nil, &TooLargeError{Limit: out.limit, What: "all of it"}
	}
	if out.file, err = parquet.OpenFile(r, size, parquet.SkipPageIndex(true), parquet.SkipBloomFilters(true), parquet.ReadBufferSize(readBuffer)); err != nil {
		return nil, damaged(err.Error())
	}
	names := map[string]int{}
	for _, c := range out.file.Root().Columns() {
		n, err := nodeOf(c)
		if err != nil {
			return nil, err
		}
		// A group that holds no column has no value to give.
		if len(n.leaves) == 0 {
			continue
		}
		column := n.column(c)
		if !utf8.ValidString(column.Name) {
			return nil, damaged("a column's name is not UTF-8")
		}
		if names[column.Name]++; names[column.Name] > 1 {
			column.Name = fmt.Sprintf("%s (%d)", column.Name, names[column.Name])
		}
		out.nodes, out.Columns = append(out.nodes, n), append(out.Columns, column)
	}
	if len(out.Columns) == 0 {
		return nil, damaged("it holds no columns")
	}
	return out, nil
}

func (f *File) Close() error { return f.close() }

// recovered is a panic of the library as an error of the file's.
func recovered(err error, panicked any) error {
	if panicked == nil {
		return err
	}
	return damaged(fmt.Sprintf("its data cannot be read: %v", panicked))
}

// Read gives fn the file's rows after the first skip, a batch at a time: a cell for each of columns, which are
// places in f.Columns. fit, where it is not nil, holds what makes of a column's text what a cell holds. An error of
// fn's ends the read and is returned as it is.
func (f *File) Read(ctx context.Context, columns []int, skip uint64, fit []func(string) string, fn func(rows []*dbselectv1.Row) error) error {
	r := &reading{f: f, columns: columns, fit: fit}
	for i := range f.meta.RowGroups {
		rows := uint64(f.meta.RowGroups[i].NumRows)
		if skip >= rows {
			skip -= rows
			r.read += rows
			continue
		}
		if err := r.group(ctx, i, rows, skip, fn); err != nil {
			return r.placed(err)
		}
		skip = 0
	}
	return nil
}

type reading struct {
	f        *File
	columns  []int
	fit      []func(string) string
	read     uint64
	unpacked int64
	// row is what the row being read holds so far.
	row int64
}

// placed says after which row a file's own error came.
func (r *reading) placed(err error) error {
	var broken *DamagedError
	var large *TooLargeError
	switch {
	case errors.As(err, &broken):
		broken.Rows = r.read
	case errors.As(err, &large):
		large.Rows = r.read
	}
	return err
}

func (r *reading) group(ctx context.Context, i int, rows, skip uint64, fn func(rows []*dbselectv1.Row) error) error {
	leaves := make([][]*leafReader, len(r.columns))
	defer func() {
		for _, column := range leaves {
			for _, l := range column {
				l.close()
			}
		}
	}()
	chunks := r.f.file.RowGroups()[i].ColumnChunks()
	meta := r.f.meta.RowGroups[i].Columns
	var held int64
	for c, column := range r.columns {
		for _, leaf := range r.f.nodes[column].leaves {
			at := leaf.index
			if at < 0 || at >= len(chunks) || at >= len(meta) {
				return damaged("a row group lacks a column")
			}
			if meta[at].MetaData.NumValues < 0 || uint64(meta[at].MetaData.NumValues) < rows {
				return damaged(fmt.Sprintf("column %q holds fewer values than its rows", r.f.nodes[column].name))
			}
			n, pages, err := checkPages(r.f.r, r.f.Size, &meta[at].MetaData, leaf.repeated, leaf.optional)
			if err != nil {
				return err
			}
			if held += n + readBuffer + valueBuffer*valueBytes; held > maxOpen && r.f.limit > 0 {
				return &TooLargeError{Limit: maxOpen, What: "reading its columns side by side"}
			}
			leaves[c] = append(leaves[c], &leafReader{chunk: chunks[at], left: pages, row: &r.row})
		}
	}
	for done := uint64(0); done < rows; {
		if err := ctx.Err(); err != nil {
			return err
		}
		batch, passed, err := r.batch(leaves, rows-done, skip)
		if err != nil {
			return err
		}
		done += passed + uint64(len(batch))
		skip -= passed
		if len(batch) > 0 {
			if err := fn(batch); err != nil {
				return err
			}
		}
	}
	return nil
}

// batch reads up to left rows, passing over the first of them that skip says.
func (r *reading) batch(leaves [][]*leafReader, left, skip uint64) (rows []*dbselectv1.Row, passed uint64, err error) {
	defer func() { err = recovered(err, recover()) }()
	size := 0
	for ; left > 0 && len(rows) < batchRows && size < batchBytes && passed < 10*batchRows; left-- {
		cells := make([]*dbselectv1.Cell, len(leaves))
		r.row = 0
		for i, column := range leaves {
			text, null, err := r.f.nodes[r.columns[i]].read(column, skip > 0)
			if err != nil {
				return nil, 0, err
			}
			if r.unpacked += int64(len(text)) + 1; r.f.limit > 0 && r.unpacked > r.f.limit {
				return nil, 0, &TooLargeError{Limit: r.f.limit, What: "all of it"}
			}
			if r.row += int64(len(text)); r.row > maxRow && r.f.limit > 0 {
				return nil, 0, &TooLargeError{Limit: maxRow, What: "one row of it"}
			}
			if null {
				cells[i] = dbselectv1.Cell_builder{IsNull: proto.Bool(true)}.Build()
				continue
			}
			if r.fit != nil && r.fit[i] != nil {
				text = r.fit[i](text)
			}
			cells[i] = dbselectv1.Cell_builder{Text: &text}.Build()
			size += len(text)
		}
		r.read++
		if skip > 0 {
			skip--
			passed++
			continue
		}
		rows = append(rows, dbselectv1.Row_builder{Cells: cells}.Build())
	}
	return rows, passed, nil
}

// read is a top-level column's next value as a cell's text.
func (n *node) read(leaves []*leafReader, skip bool) (text string, null bool, err error) {
	if n.shape == shapeLeaf && !n.repeated {
		v, err := leaves[0].next()
		if err != nil {
			return "", false, fmt.Errorf("column %q: %w", n.name, err)
		}
		if v.IsNull() || skip {
			return "", true, nil
		}
		text, err := n.leaf.text(v)
		if err != nil {
			return "", false, named(n.name, err)
		}
		return text, false, nil
	}
	values := make([][]parquet.Value, len(leaves))
	for i, l := range leaves {
		if values[i], err = l.record(); err != nil {
			return "", false, named(n.name, err)
		}
	}
	if skip || n.optional && values[0][0].DefinitionLevel() < n.def {
		return "", true, nil
	}
	var b bytes.Buffer
	if err := n.json(&b, values); err != nil {
		return "", false, named(n.name, err)
	}
	return b.String(), false, nil
}

func named(column string, err error) error {
	var broken *DamagedError
	if errors.As(err, &broken) {
		return damaged(fmt.Sprintf("column %q: %s", column, broken.Why))
	}
	return err
}

// leafReader reads one leaf of a row group value by value, a page of it in memory at a time.
type leafReader struct {
	chunk  parquet.ColumnChunk
	pages  parquet.Pages
	page   parquet.Page
	values parquet.ValueReader
	buf    [valueBuffer]parquet.Value
	at, n  int
	// left is how many of the pages that were checked are yet to be read: the library is asked for no more.
	left int
	// row counts what the row's lists hold, over every column.
	row *int64
}

// fill makes sure that a value is waiting, false at the column's end.
func (l *leafReader) fill() (bool, error) {
	for l.at >= l.n {
		if l.values != nil {
			n, err := l.values.ReadValues(l.buf[:])
			l.at, l.n = 0, n
			if err != nil && !errors.Is(err, io.EOF) {
				return false, damaged(err.Error())
			}
			if n > 0 {
				break
			}
			if err == nil {
				return false, damaged("a page gives no values")
			}
			l.release()
		}
		if l.left == 0 {
			return false, nil
		}
		l.left--
		if l.pages == nil {
			l.pages = l.chunk.Pages()
		}
		page, err := l.pages.ReadPage()
		if errors.Is(err, io.EOF) {
			return false, nil
		}
		if err != nil {
			return false, damaged(err.Error())
		}
		l.page, l.values = page, page.Values()
	}
	return true, nil
}

// next is the leaf's next value, whose bytes are good until the one after it is asked for.
func (l *leafReader) next() (parquet.Value, error) {
	more, err := l.fill()
	if err != nil {
		return parquet.Value{}, err
	}
	if !more {
		return parquet.Value{}, damaged("it ends before its last row")
	}
	l.at++
	return l.buf[l.at-1], nil
}

// record is every value the leaf has of the next row.
func (l *leafReader) record() ([]parquet.Value, error) {
	v, err := l.next()
	if err != nil {
		return nil, err
	}
	var out []parquet.Value
	for {
		*l.row += valueBytes
		if v.Kind() == parquet.ByteArray || v.Kind() == parquet.FixedLenByteArray {
			*l.row += int64(len(v.ByteArray()))
		}
		if *l.row > maxRow {
			return nil, &TooLargeError{Limit: maxRow, What: "one row of it"}
		}
		out = append(out, v.Clone())
		more, err := l.fill()
		if err != nil {
			return nil, err
		}
		if !more || l.buf[l.at].RepetitionLevel() == 0 {
			return out, nil
		}
		v = l.buf[l.at]
		l.at++
	}
}

func (l *leafReader) release() {
	if l.page != nil {
		parquet.Release(l.page)
	}
	l.page, l.values = nil, nil
}

func (l *leafReader) close() {
	defer func() { _ = recover() }()
	l.release()
	if l.pages != nil {
		_ = l.pages.Close()
	}
}
