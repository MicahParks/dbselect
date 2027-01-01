package bookfile

import (
	"context"
	"errors"
	"io"
	"sort"
)

// Reader reads rows one at a time, for one goroutine.
type Reader interface {
	// Read reads the row at a place in raw. It is not ok where raw ends before the row does; last says raw is all there
	// is. The row's Buf is appended to.
	Read(raw []byte, at int, last bool, row *Row) (next int, ok bool, err error)
}

// Source is a sheet's rows as a format has them.
type Source interface {
	Reader() Reader
	// Begin is where the first row at or after a place in raw is, below zero where none is. raw holds a byte ahead of
	// the place, which is off in the sheet's Bytes.
	Begin(raw []byte, from int, off int64) int
	// Number is the number of the row before the one that begins at a place Begin gave, where the rows have none of
	// their own.
	Number(off int64) (number int64, ok bool)
	// Prepare reads the sheet once, so that it is read from any place after. A damaged one is an error.
	Prepare(ctx context.Context, ready func(n int64)) error
	// Merges are the sheet's merged cells. The sheet has been prepared.
	Merges() ([]Range, error)
}

// Rows are a sheet's cells.
type Rows struct {
	// Bytes is what the rows are read from, which begin at Start and end before Size.
	Bytes       io.ReaderAt
	Start, Size int64
	Source
}

// Empty is a sheet without a row.
func (r *Rows) Empty() bool { return r.Start >= r.Size }

// Longest is how far a row may reach, and how far into a sheet its rows begin at most.
const Longest = 64 << 20

// ErrCut is a sheet that ends inside a row.
var ErrCut = errors.New("it ends inside a row")

// Walk reads the rows in their order, from the first, until fn is false. A row it hands over has its number, whether
// or not the file writes it, and holds until the next.
func (r *Rows) Walk(ctx context.Context, fn func(row *Row) bool) error {
	const step = 256 << 10
	reader, number := r.Reader(), int64(0)
	var row Row
	for off, length := r.Start, int64(step); off < r.Size; {
		if err := ctx.Err(); err != nil {
			return err
		}
		raw := make([]byte, min(length, r.Size-off))
		if n, err := r.Bytes.ReadAt(raw, off); n < len(raw) {
			if err == io.EOF {
				err = ErrCorrupt
			}
			return err
		}
		last, at := off+int64(len(raw)) == r.Size, 0
		for at < len(raw) {
			row.Buf = row.Buf[:0]
			next, ok, err := reader.Read(raw, at, last, &row)
			if err != nil {
				return err
			}
			if !ok {
				break
			}
			if row.End {
				return nil
			}
			at = next
			if row.None {
				continue
			}
			if row.Number == 0 {
				row.Number = number + 1 + row.After
			}
			number = row.Number
			if !fn(&row) {
				return nil
			}
		}
		if at == 0 {
			if length *= 4; length > Longest {
				return ErrCorrupt
			}
			continue
		}
		off, length = off+int64(at), step
	}
	return nil
}

// Block is what a table is read by at a time, and how far apart the rows are that Starts knows. Only tests change it.
var Block int64 = 1 << 20

// Starts are where the first row at or after each so many bytes of a sheet begins, and how many rows are before it,
// for a format in which a row's beginning can't be told from its bytes alone.
type Starts struct{ at []start }

type start struct{ off, number int64 }

// Add notes where a row begins, in the sheet's order, and the number of the row before it.
func (s *Starts) Add(off, number int64) {
	for int64(len(s.at))*Block <= off {
		s.at = append(s.at, start{off, number})
	}
}

// AddEach notes as many rows as count, each so long and the first at a place.
func (s *Starts) AddEach(off, number, length, count int64) {
	for i := int64(0); i < count; {
		s.Add(off+i*length, number+i)
		// The next to note is the first past the next mark.
		i = max(i+1, (int64(len(s.at))*Block-off+length-1)/length)
	}
}

// Begin is Source's, by the places noted.
func (s *Starts) Begin(raw []byte, from int, off int64) int {
	i := sort.Search(len(s.at), func(i int) bool { return s.at[i].off >= off })
	if i == len(s.at) || s.at[i].off-off >= int64(len(raw)-from) {
		return -1
	}
	return from + int(s.at[i].off-off)
}

// Number is Source's, by the places noted.
func (s *Starts) Number(off int64) (int64, bool) {
	i := sort.Search(len(s.at), func(i int) bool { return s.at[i].off >= off })
	if i == len(s.at) || s.at[i].off != off {
		return 0, false
	}
	return s.at[i].number, true
}
