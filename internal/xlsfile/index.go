package xlsfile

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"slices"
	"sort"
	"sync"

	"github.com/MicahParks/dbselect/internal/bookfile"
)

// room is what finding rows may take of a workbook, all its sheets together.
type room struct {
	sync.Mutex
	// left is how many bytes may still be read, and places how many pieces are held.
	left   int64
	places int
}

const (
	// mostPlaces is a sheet's every cell by itself, of one whose cells are written column by column.
	mostPlaces = 1 << 24
	// pieceSize is how long a piece of an encrypted sheet grows, which is decrypted from its beginning on.
	pieceSize = 32 << 10
)

var (
	errScattered = errors.New("its cells lie in no order that a program writes")
	errTwice     = errors.New("its sheets lie over one another")
	errEndless   = errors.New("it is cut short: the end of its rows is missing")
)

// piece is a run of a sheet's records that are its cells: where it is in the stream, and where it ends among the
// pieces put one after another.
type piece struct{ at, end int64 }

// index is where a sheet's rows are in the workbook. Put one after another, its pieces are the sheet's rows in their
// order, with nothing between them.
type index struct {
	pieces []piece
	bookfile.Starts
	// hidden has a bit for each row, and merges are as the sheet has them.
	hidden [1 << 16 / 64]uint64
	merges []bookfile.Range
	// ended says that the sheet's end was found, and err is why not.
	ended bool
	err   error
}

// isCell says whether a record holds cells, and follows whether it goes with the one before it.
func isCell(kind int) bool {
	switch kind {
	case formulaCell, formulaCell3, formulaCell4, multipleRK, multipleVoid, richCell, sharedCell, voidCell, numberCell, textCell, boolCell, rkCell:
		return true
	}
	return false
}

func follows(kind int) bool {
	switch kind {
	case continued, formulaText, arrayFormula, tableFormula, sameFormula:
		return true
	}
	return false
}

// find reads a sheet through, from its first record on.
func (b *book) find(src io.ReaderAt, at int64) *index {
	b.indexing.Lock()
	defer b.indexing.Unlock()
	x, sorted := b.through(src, at, false)
	if !sorted {
		x, _ = b.through(src, at, true)
	}
	if b.indexing.places += len(x.pieces); b.indexing.places > mostPlaces {
		return &index{err: errScattered}
	}
	return x
}

// through is the sheet's index. It is not ok where the sheet's rows are in no order, and each has no pieces of its own.
func (b *book) through(src io.ReaderAt, at int64, scattered bool) (x *index, ok bool) {
	x = &index{}
	s := &scan{src: src, size: b.size, at: at, key: b.opened()}
	if x.err = s.next(); x.err == io.EOF || x.err == nil && s.kind != beginning {
		x.err = bookfile.ErrCorrupt
	}
	from := s.at
	// end is where the piece being made ends in the stream, zero where none is, and row its last.
	end, row := int64(0), -1
	total, depth := int64(0), 0
	for x.err == nil && !x.ended {
		if x.err = s.next(); x.err == io.EOF {
			x.err = errEndless
		}
		if x.err != nil {
			break
		}
		switch {
		case s.kind == beginning:
			depth++
			continue
		case s.kind == endOf:
			depth--
			x.ended = depth < 0
			continue
		case depth > 0:
			// It is a chart's, whose own numbers look like cells.
			continue
		case follows(s.kind):
			if end == s.off-headSize {
				end = s.at
				x.pieces[len(x.pieces)-1].end = end
			}
			continue
		case isCell(s.kind):
		case s.kind == rowFacts || s.kind == mergedCells:
			if x.err = x.facts(s); x.err != nil {
				return x, true
			}
			continue
		default:
			continue
		}
		body, err := s.body(4)
		if err != nil || len(body) < 4 {
			if x.err = err; err == nil {
				x.err = bookfile.ErrCorrupt
			}
			break
		}
		of := int(binary.LittleEndian.Uint16(body))
		begins := s.off - headSize
		last := len(x.pieces) - 1
		switch {
		case of < row && !scattered:
			return x, false
		case end != begins, scattered && of != row, b.key != nil && begins-pieceAt(x.pieces[last].at) >= pieceSize:
			if last >= 0 {
				total += x.pieces[last].end - pieceAt(x.pieces[last].at)
			}
			if len(x.pieces) == mostPlaces {
				x.err = errScattered
				return x, true
			}
			x.pieces = append(x.pieces, piece{at: begins | int64(of)<<rowAt})
			last++
		}
		if of != row && !scattered {
			x.Add(total+begins-pieceAt(x.pieces[last].at), 0)
		}
		end, row = s.at, of
		x.pieces[last].end = end
	}
	if b.indexing.left -= s.at - from; b.indexing.left < 0 && x.err == nil {
		x.err = errTwice
	}
	x.join(scattered)
	return x, true
}

// rowAt is where a piece's first row is in its place, until the pieces are joined.
const rowAt = 40

func pieceAt(at int64) int64 { return at & (1<<rowAt - 1) }

// join puts the pieces one after another, by their rows.
func (x *index) join(scattered bool) {
	if scattered {
		slices.SortFunc(x.pieces, func(a, b piece) int { return int(min(max(a.at-b.at, -1), 1)) })
		x.Starts = bookfile.Starts{}
	}
	total, row := int64(0), int64(-1)
	for i := range x.pieces {
		p := &x.pieces[i]
		of, at := p.at>>rowAt, pieceAt(p.at)
		if scattered && of != row {
			x.Add(total, 0)
		}
		row = of
		total += p.end - at
		*p = piece{at: at, end: total}
	}
	if x.ended && total > 0 {
		x.Add(total, 0)
	}
}

// facts reads a record that says something of the rows.
func (x *index) facts(s *scan) error {
	body, err := s.body(whole)
	if err != nil {
		return err
	}
	f := &fields{b: body}
	if s.kind == rowFacts {
		const hidden = 0x20
		row := f.u16()
		if f.skip(10); f.u16()&hidden != 0 {
			x.hidden[row/64] |= 1 << (row % 64)
		}
		return nil
	}
	for range f.u16() {
		at := bookfile.Range{Top: f.u16() + 1, Bottom: f.u16() + 1, Left: f.u16() + 1, Right: f.u16() + 1}
		if f.short {
			break
		}
		if at.Top <= at.Bottom && at.Left <= at.Right && at.Right <= bookfile.MostColumns {
			x.merges = append(x.merges, at)
		}
		if len(x.merges) > bookfile.MostMerges {
			return bookfile.ErrMerges
		}
	}
	return nil
}

// endRecord is what the joined pieces end with.
var endRecord = []byte{endOf, 0, 0, 0}

// joined reads a sheet's pieces one after another, decrypted.
type joined struct {
	*index
	src  io.ReaderAt
	key  key
	size int64
}

func (j *joined) ReadAt(p []byte, off int64) (n int, err error) {
	if off < 0 {
		return 0, errors.New("a place below zero")
	}
	rows := int64(0)
	if len(j.pieces) > 0 {
		rows = j.pieces[len(j.pieces)-1].end
	}
	i := sort.Search(len(j.pieces), func(i int) bool { return j.pieces[i].end > off })
	for ; n < len(p) && i < len(j.pieces); i++ {
		start := int64(0)
		if i > 0 {
			start = j.pieces[i-1].end
		}
		in := off + int64(n) - start
		part := p[n:min(int64(len(p)), int64(n)+j.pieces[i].end-start-in)]
		if err := j.read(part, j.pieces[i].at, in); err != nil {
			return n, err
		}
		n += len(part)
	}
	if at := off + int64(n) - rows; n < len(p) && at < j.size-rows {
		n += copy(p[n:], endRecord[at:])
	}
	if n < len(p) {
		err = io.EOF
	}
	return n, err
}

// read fills part with a piece's bytes from a place in it on.
func (j *joined) read(part []byte, at, in int64) error {
	full := func(b []byte, at int64) error {
		if n, err := j.src.ReadAt(b, at); n < len(b) {
			if err == nil || err == io.EOF {
				err = bookfile.ErrCut
			}
			return err
		}
		return nil
	}
	if j.key == nil {
		return full(part, at+in)
	}
	// What is encrypted of it is told by its records, from the first on.
	b := make([]byte, in+int64(len(part)))
	if err := full(b, at); err != nil {
		return err
	}
	key := j.key.fresh()
	for p := 0; p+headSize <= len(b); {
		size := int(binary.LittleEndian.Uint16(b[p+2:]))
		body := p + headSize
		p = body + size
		key.over(b[body:min(p, len(b))], at+int64(body), at+int64(body), size)
	}
	copy(part, b[in:])
	return nil
}

// opens opens a sheet's rows, which are found once.
func (b *book) opens(name string, at int64) func(stream io.ReaderAt) (*bookfile.Rows, error) {
	var once sync.Once
	var x *index
	return func(stream io.ReaderAt) (*bookfile.Rows, error) {
		once.Do(func() { x = b.find(stream, at) })
		if len(x.pieces) == 0 && x.err != nil {
			return nil, fmt.Errorf("its sheet %s can't be read: %w", name, x.err)
		}
		s := &sheet{joined: joined{index: x, src: stream, key: b.key}, book: b}
		if len(x.pieces) > 0 {
			s.size = x.pieces[len(x.pieces)-1].end
			if x.ended {
				s.size += int64(len(endRecord))
			}
		}
		return &bookfile.Rows{Bytes: &s.joined, Size: s.size, Source: s}, nil
	}
}
