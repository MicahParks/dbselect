package editbook

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/MicahParks/dbselect/internal/xlsxfile"
)

// Record is a workbook's hidden sheet: the table it was exported from, and its rows as they were.
type Record struct {
	Table
	book  *xlsxfile.Book
	sheet int
}

// Find is the workbook's hidden sheet, by its place, and what it says of the table; below zero where it has none. An
// error is of one that is not as it was written.
func Find(book *xlsxfile.Book, file io.ReaderAt) (sheet int, _ *Record, _ error) {
	sheet = slices.IndexFunc(book.Sheets, func(s xlsxfile.Sheet) bool { return strings.EqualFold(s.Name, RecordSheet) })
	if sheet < 0 {
		return sheet, nil, nil
	}
	r := &Record{book: book, sheet: sheet}
	head, err := r.head(file)
	if err != nil {
		return sheet, nil, err
	}
	if err := json.Unmarshal(head, &r.Table); err != nil || len(r.Columns) == 0 {
		return sheet, nil, errRecord
	}
	return sheet, r, nil
}

func (r *Record) head(file io.ReaderAt) ([]byte, error) {
	rows, err := r.book.Rows(r.sheet, file)
	if err != nil {
		return nil, err
	}
	var head []byte
	of := 0.0
	err = rows.Walk(context.Background(), func(row *xlsxfile.Row) bool {
		if row.Number == 2 {
			for _, c := range row.Cells {
				if c.Column == 1 {
					of = c.Value
				} else {
					head = append(head, c.Text...)
				}
			}
		}
		return row.Number < 2
	})
	switch {
	case err != nil:
		return nil, err
	case of > version:
		return nil, errors.New("it was exported by a newer dbSelect: update dbSelect to compare it")
	case of != version:
		return nil, errRecord
	}
	return head, nil
}

// Rows are the exported rows, in their order.
type Rows struct {
	of *Record
	// values are each row's, a value a column, and zeros the columns of codes that begin with a zero.
	values []Value
	Zeros  []bool
}

func (r *Rows) Len() int { return len(r.values) / len(r.of.Columns) }

// Row is the exported row of a mark, from 1.
func (r *Rows) Row(mark int) []Value {
	n := len(r.of.Columns)
	return r.values[(mark-1)*n : mark*n]
}

// Load reads the exported rows, and refuses them unless each is as it was written.
func (r *Record) Load(ctx context.Context, file io.ReaderAt) (*Rows, error) {
	head, err := r.head(file)
	if err != nil {
		return nil, err
	}
	rows, err := r.book.Rows(r.sheet, file)
	if err != nil {
		return nil, err
	}
	sum := sha256.New()
	sum.Write(head)
	n := len(r.Columns)
	out := &Rows{of: r, Zeros: make([]bool, n)}
	var buf []byte
	var held int64
	count, ended := 0, false
	line := make([]string, n)
	var wrong error
	err = rows.Walk(ctx, func(row *xlsxfile.Row) bool {
		if row.Number <= recordHead {
			return true
		}
		if len(row.Cells) == 0 {
			return true
		}
		if first := row.Cells[0]; first.Column == 1 && first.Kind == xlsxfile.Text && string(first.Text) == "end" {
			ended = len(row.Cells) == 3 && row.Cells[1].Value == float64(count) && string(row.Cells[2].Text) == hex.EncodeToString(sum.Sum(nil))
			return false
		}
		if count++; row.Cells[0].Column != 1 || row.Cells[0].Value != float64(count) || count > MostRows || count*n > mostCells {
			wrong = errRecord
			return false
		}
		clear(line)
		at := len(out.values)
		for range n {
			out.values = append(out.values, Value{})
		}
		for _, c := range row.Cells[1:] {
			if c.Column < 2 || c.Column > n+1 || c.Kind != xlsxfile.Text {
				wrong = errRecord
				return false
			}
			if held += int64(len(c.Text)) + 32; held > 2*mostBytes {
				wrong = fmt.Errorf("its exported rows take more than %d MB", 2*mostBytes>>20)
				return false
			}
			line[c.Column-2] = string(c.Text)
			start := len(buf)
			if start+len(c.Text) > cap(buf) {
				buf, start = make([]byte, 0, max(1<<20, len(c.Text))), 0
			}
			buf = append(buf, c.Text...)
			v, err := decode(buf[start:len(buf):len(buf)])
			if err != nil {
				wrong = err
				return false
			}
			out.values[at+c.Column-2] = v
			out.Zeros[c.Column-2] = out.Zeros[c.Column-2] || zeroLed(v.Text)
		}
		for _, text := range line {
			hashed(sum, text)
		}
		return true
	})
	switch {
	case err != nil:
		return nil, err
	case wrong != nil:
		return nil, wrong
	case !ended:
		return nil, errRecord
	}
	return out, nil
}

// Mark is the number in a row's hidden cell, zero where it holds none of the export's.
func (r *Rows) Mark(c *xlsxfile.Cell) int {
	if c == nil {
		return 0
	}
	n := int(c.Value)
	if c.Kind == xlsxfile.Text {
		n, _ = strconv.Atoi(string(c.Text))
	} else if float64(n) != c.Value {
		return 0
	}
	if n < 1 || n > r.Len() {
		return 0
	}
	return n
}
