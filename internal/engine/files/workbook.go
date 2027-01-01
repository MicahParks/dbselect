package files

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"weak"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/bookfile"
	"github.com/MicahParks/dbselect/internal/csvfile"
	"github.com/MicahParks/dbselect/internal/editbook"
	"github.com/MicahParks/dbselect/internal/engine/sqlite/filedb"
	"github.com/MicahParks/dbselect/internal/infile"
	"github.com/MicahParks/dbselect/internal/openbook"
)

// The kinds of problem a sheet's cells have.
const (
	sheetRounded = csvfile.FormatProblem + iota
	sheetDateText
	sheetEarly
	sheetUncalculated
	sheetError
	sheetOutside
)

// What a sheet's values count as.
const (
	tallyNumber csvfile.Tally = iota + 1
	tallyZeros
	tallyDate
	tallyDateText
)

var errWide = fmt.Errorf("it has more than the %d columns a table is read with: choose a range of it", csvfile.MaxColumns)

// workbook is an open workbook, each of its sheets a table.
type workbook struct {
	path   string
	file   *os.File
	book   *bookfile.Book
	sheets []*csvTable
	// recorded is the place of the hidden sheet that says what it was exported as to be edited, below zero for none, record
	// what that says, and unrecorded why it cannot be read.
	recorded   int
	record     *editbook.Record
	unrecorded error
	// was are the rows it was exported with, for as long as a compare holds them.
	reading sync.Mutex
	was     weak.Pointer[editbook.Rows]
	// count is how many tables read it at once, and room the memory they sort and compare in, all together.
	count int
	room  *csvfile.Room
}

// lockedError is a workbook that has a password, which was not given or was wrong.
type lockedError struct{ reason string }

func (e *lockedError) Error() string { return e.reason }

func openBook(path, password string) (*workbook, error) {
	file, stat, err := infile.Open(path)
	if err != nil {
		return nil, err
	}
	book, err := openbook.Open(file, stat.Size(), password)
	if err != nil {
		_ = file.Close()
		if errors.Is(err, bookfile.ErrLocked) || errors.Is(err, bookfile.ErrPassword) {
			err = &lockedError{err.Error()}
		}
		return nil, err
	}
	return &workbook{path: path, file: file, book: book, room: csvfile.NewRoom(0)}, nil
}

func openWorkbook(file *dbselectv1.DataFile, password, name string, named func(name string) string) (opened, error) {
	w, err := openBook(file.GetPath(), password)
	if err != nil {
		return nil, err
	}
	w.recorded, w.record, w.unrecorded = editbook.Find(w.book, w.file)
	if len(w.book.Sheets) == 1 {
		w.recorded, w.record, w.unrecorded = -1, nil, nil
	}
	shown := len(w.book.Sheets)
	if w.recorded >= 0 {
		shown--
	}
	several := shown > 1
	w.count = shown + len(file.GetAdded())
	for i, s := range w.book.Sheets {
		if i == w.recorded {
			continue
		}
		own := name
		if several {
			own = named(name + "_" + s.Name)
		}
		t, err := w.sheet(own, i, sheetLayout(file.GetWorkbook(), s.Name))
		if err != nil {
			w.close()
			if several {
				err = fmt.Errorf("its sheet %s: %w", s.Name, err)
			}
			return nil, err
		}
		w.sheets = append(w.sheets, t)
	}
	if err := w.addedSheets(file.GetAdded(), name, named); err != nil {
		w.close()
		return nil, err
	}
	return w, nil
}

// sheetLayout is what a layout says of a sheet, nil where nothing.
func sheetLayout(layout *dbselectv1.WorkbookLayout, name string) *dbselectv1.SheetLayout {
	for _, s := range layout.GetSheets() {
		if s.GetName() == name {
			return s
		}
	}
	return nil
}

func (w *workbook) tables() []fileTable {
	out := make([]fileTable, len(w.sheets))
	for i, s := range w.sheets {
		out[i] = s
	}
	return out
}

func (w *workbook) changed() error {
	if len(w.sheets) == 0 {
		return nil
	}
	return w.sheets[0].changed()
}

func (w *workbook) close() {
	// A sheet may wait for a text: the workbook ends that first.
	w.book.Close()
	for _, s := range w.sheets {
		s.close()
	}
	_ = w.file.Close()
}

// unread is a sheet that can't be read, whose table says why.
func (s *sheet) unread(err error) csvfile.Content {
	s.detected = dbselectv1.SheetLayout_builder{Name: &s.book.Sheets[s.at].Name, Range: new(""), HeaderRow: new(uint32), HeaderRows: proto.Uint32(1), FillMerged: new(false)}.Build()
	s.layout = proto.CloneOf(s.detected)
	return csvfile.Content{
		Bytes: bytes.NewReader(nil), Names: []string{}, Reader: func() csvfile.RowReader { return &sheetRows{sheet: s} },
		Prepare: func(context.Context, func(int64)) error { return err },
	}
}

// workers is how many goroutines read each of a workbook's sheets, which are all read at once: no more than would read
// four alone.
func workers(sheets int) int {
	return max(2, min(runtime.GOMAXPROCS(0), 4*runtime.GOMAXPROCS(0)/sheets))
}

// exporter is the name dbSelect's own .xlsx export writes as its program's. An empty row there is a result's whose
// values are all NULL. Excel puts its own name in place of it, and leaves the row out, when it saves the file.
const exporter = "dbSelect"

// headRows is how many of a sheet's first rows tell its header and its columns.
const headRows = 200

// sheet is the format of a sheet's rows.
type sheet struct {
	*workbook
	at               int
	layout, detected *dbselectv1.SheetLayout
	// cells are the ones read, the first of their rows the one after the header.
	cells bookfile.Range
	// whole says that they are all that are in use.
	whole bool
	// above are the filled rows that the header leaves out.
	above int

	merges []bookfile.Range
	// values are what the first cell of each merge holds, and reaching, for each run of mergeRun of them, the ones
	// before it that reach its first row.
	values   []*bookfile.Cell
	reaching [][]int

	once sync.Once
	last int64

	// marking finds mark, the sheet's column that numbers exported rows, whatever part of it is read: zero for none.
	marking sync.Once
	mark    int
	// joined are every merge of the sheet, once a compare has asked for them.
	joining sync.Mutex
	joined  []bookfile.Range
	asked   bool
}

func (w *workbook) sheet(name string, at int, given *dbselectv1.SheetLayout) (*csvTable, error) {
	s := &sheet{workbook: w, at: at}
	file, err := csvfile.OpenContent(w.path, func(file *os.File, _ os.FileInfo) (csvfile.Content, error) {
		out := csvfile.Content{}
		rows, err := w.book.Rows(at, file)
		if err == nil {
			out, err = s.content(rows, given)
		}
		if err != nil && given == nil && (len(w.book.Sheets) > 1 || errors.Is(err, errWide)) {
			// The other sheets are read all the same, and a range of this one may be.
			return s.unread(err), nil
		}
		return out, err
	}, csvfile.Options{Workers: workers(max(w.count, 1)), Room: w.room})
	if err != nil {
		return nil, err
	}
	return &csvTable{name: name, file: file, format: s}, nil
}

const (
	// headerRows is how many of the first rows the header is looked for in, and shownText how much of a text of theirs
	// is held.
	headerRows = 30
	shownText  = 256
)

// head are a sheet's first filled rows. Those past headerRows have no texts.
func head(rows *bookfile.Rows, cells bookfile.Range, limit int) (out []bookfile.Row, err error) {
	err = rows.Walk(context.Background(), func(row *bookfile.Row) bool {
		if row.Number > int64(cells.Bottom) {
			return false
		}
		if row.Number < int64(cells.Top) {
			return true
		}
		kept := bookfile.Row{Number: row.Number}
		for _, c := range row.Cells {
			if c.Column >= cells.Left && c.Column <= cells.Right {
				if len(out) < headerRows {
					c.Text = slices.Clone(c.Text[:min(len(c.Text), shownText)])
				} else {
					c.Text = nil
				}
				kept.Cells = append(kept.Cells, c)
			}
		}
		if len(kept.Cells) > 0 {
			out = append(out, kept)
		}
		return len(out) < limit
	})
	return out, err
}

// headerOf is the place in a sheet's first rows of the one that names the columns, below zero where none does: the
// first as wide as the rest are, whose cells are texts, or years among texts.
func headerOf(rows []bookfile.Row) int {
	widest := 0
	for _, r := range rows[:min(len(rows), headerRows)] {
		widest = max(widest, len(r.Cells))
	}
	for i, r := range rows[:min(len(rows), headerRows)] {
		if len(r.Cells)*5 < widest*4 {
			continue
		}
		texts, seen := 0, map[string]bool{}
		for _, c := range r.Cells {
			year := c.Kind == bookfile.Number && len(c.Text) == 4 && (c.Text[0] == '1' && c.Text[1] == '9' || c.Text[0] == '2' && c.Text[1] == '0')
			if c.Kind == bookfile.Text && len(bytes.TrimSpace(c.Text)) > 0 {
				texts++
			} else if !year {
				return -1
			}
			if seen[string(c.Text)] {
				return -1
			}
			seen[string(c.Text)] = true
		}
		if texts == 0 {
			return -1
		}
		return i
	}
	return -1
}

func (s *sheet) content(rows *bookfile.Rows, given *dbselectv1.SheetLayout) (csvfile.Content, error) {
	none := csvfile.Content{}
	sheet := s.book.Sheets[s.at]
	s.cells, s.whole = bookfile.Whole, given.GetRange() == ""
	if !s.whole {
		at, err := s.rangeOf(given.GetRange())
		if err != nil {
			return none, err
		}
		s.cells = at
	}
	first, err := head(rows, s.cells, headRows)
	if err != nil {
		return none, err
	}
	left, right := 0, 0
	for _, r := range first {
		for _, c := range r.Cells {
			if left == 0 || c.Column < left {
				left = c.Column
			}
			right = max(right, c.Column)
		}
	}
	if s.whole {
		s.cells.Left, s.cells.Right = max(left, 1), bookfile.MostColumns
	} else if s.cells.Right < bookfile.MostColumns {
		// A range has its columns, whether or not a cell in them is filled.
		right = s.cells.Right
	} else {
		s.cells.Left = max(left, 1)
	}
	width := max(right-s.cells.Left+1, 0)
	header, count := uint32(0), uint32(1)
	if at := headerOf(first); at >= 0 {
		header = uint32(first[at].Number)
	}
	s.detected = dbselectv1.SheetLayout_builder{Name: &sheet.Name, Range: new(""), HeaderRow: &header, HeaderRows: &count, FillMerged: new(false)}.Build()
	s.layout = proto.CloneOf(s.detected)
	s.layout.SetRange(given.GetRange())
	if given.HasHeaderRow() {
		header = given.GetHeaderRow()
	}
	if given.HasHeaderRows() {
		count = min(max(given.GetHeaderRows(), 1), 20)
	}
	s.layout.SetHeaderRow(header)
	s.layout.SetHeaderRows(count)
	s.layout.SetFillMerged(given.GetFillMerged())
	s.layout.SetShown(given.GetShown())
	if header > 0 && (int(header) < s.cells.Top || int(header) > s.cells.Bottom) {
		return none, fmt.Errorf("the header row %d is not in the range %s", header, given.GetRange())
	}
	out := csvfile.Content{Bytes: rows.Bytes, Start: rows.Start, End: rows.Size, Unended: errors.New("it ends before its rows do")}
	if rows.Empty() {
		out.Unended = nil
	}
	prepared := false
	if given.GetFillMerged() || header > 0 && count > 1 {
		if err := rows.Prepare(context.Background(), func(int64) {}); err != nil {
			return none, err
		}
		prepared = true
		if err := s.merged(rows, given.GetFillMerged(), int(header+count)-1); err != nil {
			return none, err
		}
	}
	if header > 0 {
		names, err := s.names(rows, int(header), int(count), width)
		if err != nil {
			return none, err
		}
		width = len(names)
		out.Names = names
		for _, r := range first {
			s.above += btoi(r.Number < int64(header))
		}
		s.cells.Top = int(header + count)
	} else {
		for i := range width {
			out.Names = append(out.Names, fmt.Sprintf("column_%d", i+1))
		}
	}
	if width > csvfile.MaxColumns {
		return none, fmt.Errorf("%w. It has %d", errWide, width)
	}
	if out.Names == nil {
		out.Names = []string{}
	}
	if !prepared {
		out.Prepare = rows.Prepare
	}
	out.Begin, out.Number = rows.Begin, rows.Number
	out.Reader = func() csvfile.RowReader { return &sheetRows{sheet: s, r: rows.Reader()} }
	return out, nil
}

// rangeOf reads a range, or the name of one on the sheet.
func (s *sheet) rangeOf(text string) (bookfile.Range, error) {
	for _, n := range s.book.Sheets[s.at].Names {
		if strings.EqualFold(n.Name, text) {
			return n.Range, nil
		}
	}
	return bookfile.ParseRange(text)
}

// merged finds the merged cells, and the value of each where the rows are to repeat it or it is in the header.
func (s *sheet) merged(rows *bookfile.Rows, all bool, header int) error {
	found, err := rows.Merges()
	if err != nil {
		return err
	}
	for _, m := range found {
		if (all || m.Top <= header) && m.Bottom >= s.cells.Top && m.Top <= s.cells.Bottom {
			s.merges = append(s.merges, m)
		}
	}
	var reach []int
	held := 0
	for i, m := range s.merges {
		if i%mergeRun == 0 {
			reach = slices.DeleteFunc(reach, func(j int) bool { return s.merges[j].Bottom < m.Top })
			s.reaching = append(s.reaching, slices.Clone(reach))
			held += len(reach)
		}
		if reach = append(reach, i); len(reach) > 2*bookfile.MostColumns || held > mostReaching {
			return errors.New("its merged cells lie over one another")
		}
	}
	s.values = make([]*bookfile.Cell, len(s.merges))
	next, bytes := 0, 0
	err = rows.Walk(context.Background(), func(row *bookfile.Row) bool {
		for next < len(s.merges) && int64(s.merges[next].Top) < row.Number {
			next++
		}
		for ; next < len(s.merges) && int64(s.merges[next].Top) == row.Number; next++ {
			for _, c := range row.Cells {
				if c.Column == s.merges[next].Left {
					c.Text = slices.Clone(c.Text)
					s.values[next] = &c
					bytes += len(c.Text)
				}
			}
		}
		return next < len(s.merges) && bytes <= mostRow
	})
	if err == nil && bytes > mostRow {
		err = fmt.Errorf("its merged cells hold more than %d MB", mostRow>>20)
	}
	return err
}

const (
	mergeRun = 256
	// longestName is how much of a header's cell names its column.
	longestName = 1000
	// mostReaching bounds the places held in reaching.
	mostReaching = 1 << 23
)

// covering hands fn each merged cell with a value that covers a row.
func (s *sheet) covering(row int, fn func(m bookfile.Range, value *bookfile.Cell)) {
	n := sort.Search(len(s.merges), func(i int) bool { return s.merges[i].Top > row })
	if n == 0 {
		return
	}
	run := (n - 1) / mergeRun
	cover := func(i int) {
		if s.merges[i].Bottom >= row && s.values[i] != nil {
			fn(s.merges[i], s.values[i])
		}
	}
	for _, i := range s.reaching[run] {
		cover(i)
	}
	for i := run * mergeRun; i < n; i++ {
		cover(i)
	}
}

// names are the columns' by the header's rows, the texts of several joined.
func (s *sheet) names(rows *bookfile.Rows, header, count, width int) ([]string, error) {
	texts := make([][]string, count)
	err := rows.Walk(context.Background(), func(row *bookfile.Row) bool {
		if row.Number >= int64(header+count) {
			return false
		}
		if row.Number < int64(header) {
			return true
		}
		line := make([]string, width)
		put := func(column int, text string) {
			at := column - s.cells.Left
			if at < 0 || column > s.cells.Right {
				return
			}
			for len(line) <= at {
				line = append(line, "")
			}
			line[at] = strings.Join(strings.Fields(strings.ToValidUTF8(text[:min(len(text), longestName)], "")), " ")
		}
		for _, c := range row.Cells {
			put(c.Column, string(c.Text))
		}
		s.covering(int(row.Number), func(m bookfile.Range, value *bookfile.Cell) {
			for column := m.Left; column <= min(m.Right, s.cells.Left+csvfile.MaxColumns); column++ {
				put(column, string(value.Text))
			}
		})
		texts[row.Number-int64(header)] = line
		return true
	})
	out := make([]string, width)
	for _, line := range texts {
		for i, text := range line {
			for len(out) <= i {
				out = append(out, "")
			}
			if text != "" && text != out[i] {
				out[i] = strings.TrimSpace(out[i] + " " + text)
			}
		}
	}
	return out, err
}

// mostRow is what the values of one row may take, which may share a text that is in the file once.
const mostRow = 64 << 20

var errMostRow = fmt.Errorf("a row holds more than %d MB", mostRow>>20)

// sheetRows reads a sheet's rows as a table's.
type sheetRows struct {
	*sheet
	r   bookfile.Reader
	row bookfile.Row
}

func (s *sheetRows) Read(raw []byte, at int, last bool, out *csvfile.Cells) (int, bool, error) {
	s.row.Buf = out.Buf
	next, ok, err := s.r.Read(raw, at, last, &s.row)
	out.Buf = s.row.Buf
	if err != nil || !ok {
		return at, ok, err
	}
	if out.None, out.End = s.row.None, s.row.End; out.None || out.End {
		return next, true, nil
	}
	if s.row.Number > 0 {
		out.Label, out.Named = s.row.Number, true
	} else if !out.Counted {
		return at, false, csvfile.ErrUncounted
	} else {
		out.Label += s.row.After
	}
	number := int(out.Label)
	if number > bookfile.MostRows {
		return at, false, errors.New("it has too many rows")
	}
	if number < s.cells.Top || number > s.cells.Bottom {
		// The label counts on, so this is no None.
		out.None, out.Named = true, true
		return next, true, nil
	}
	filled, held := false, 0
	for _, c := range s.row.Cells {
		if held += len(c.Text); held > mostRow {
			return at, false, errMostRow
		}
		if c.Column < s.cells.Left || c.Column > s.cells.Right {
			if s.whole {
				out.Problems = append(out.Problems, csvfile.CellProblem{Kind: sheetOutside, Column: -1})
			}
			continue
		}
		filled = true
		s.set(out, c)
	}
	if s.layout.GetFillMerged() {
		s.covering(number, func(m bookfile.Range, value *bookfile.Cell) {
			for column := max(m.Left, s.cells.Left); column <= min(m.Right, s.cells.Right, s.cells.Left+csvfile.MaxColumns-1) && held <= mostRow; column++ {
				held += len(value.Text)
				if number != m.Top || column != m.Left {
					filled = true
					c := *value
					c.Column = column
					s.set(out, c)
				}
			}
		})
	}
	if held > mostRow {
		return at, false, errMostRow
	}
	out.LeftOut = !filled && s.book.App != exporter
	return next, true, nil
}

func (s *sheetRows) set(out *csvfile.Cells, c bookfile.Cell) {
	column := c.Column - s.cells.Left
	cell := csvfile.Cell{Text: text(c.Text), Style: c.Style, Number: c.Value, Shown: c.Shown}
	problem := func(kind csvfile.ProblemKind) {
		out.Problems = append(out.Problems, csvfile.CellProblem{Kind: kind, Column: column})
	}
	switch c.Kind {
	case bookfile.Text:
		cell.May = csvfile.MomentKinds(c.Text)
		switch {
		case zeroLed(c.Text):
			cell.Tally = tallyZeros
		case cell.May == 0 && dateLike(c.Text):
			cell.Tally = tallyDateText
			problem(sheetDateText)
		}
	case bookfile.Number:
		if cell.May = csvfile.NumberKinds(c.Text); cell.May == 0 {
			// Excel holds no more of it than a 64-bit float does.
			cell.May = csvfile.OfKinds(csvfile.Number)
		}
		cell.Tally = tallyNumber
		if maybeRounded(c.Text) {
			problem(sheetRounded)
		}
	case bookfile.Bool:
		cell.May = csvfile.OfKinds(csvfile.Boolean)
	case bookfile.Date:
		cell.May, cell.Tally = csvfile.MomentKinds(c.Text), tallyDate
	case bookfile.Moment:
		cell.May, cell.Tally = csvfile.MomentKinds(c.Text), tallyDate
	case bookfile.Error:
		cell.Text, cell.Note = nil, string(c.Text)
		problem(sheetError)
	case bookfile.Uncalculated:
		cell.Text, cell.Note = nil, "not calculated"
		problem(sheetUncalculated)
	}
	if c.Early {
		problem(sheetEarly)
	}
	out.Set(column, cell)
}

// shown is a cell as its program showed it, empty where that is not known or is the value itself.
func (s *sheet) shown(c csvfile.Cell) string {
	if len(c.Shown) > 0 {
		return string(c.Shown)
	}
	text, _ := s.book.Shown(c.Style, c.Number)
	return text
}

// zeroLed is a code of digits that begins with a zero.
func zeroLed(v []byte) bool {
	if len(v) < 2 || v[0] != '0' || len(v) > 32 {
		return false
	}
	for _, c := range v {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// dateLike is a text such as 3/13/2024, which Excel would not take for a date.
func dateLike(v []byte) bool {
	if len(v) < 6 || len(v) > 24 {
		return false
	}
	if i := bytes.IndexAny(v, " T"); i > 0 {
		v = v[:i]
	}
	separator := bytes.IndexAny(v, "/.-")
	if separator < 1 {
		return false
	}
	parts := bytes.Split(v, v[separator:separator+1])
	if len(parts) != 3 {
		return false
	}
	long := 0
	for _, p := range parts {
		if n, err := strconv.Atoi(string(p)); err != nil || n < 0 || len(p) > 4 || p[0] == '+' || len(p) == 3 {
			return false
		}
		long += btoi(len(p) == 4)
	}
	return long == 1 && len(parts[1]) < 4 || long == 0 && v[separator] == '/'
}

// maybeRounded is a whole number of 16 digits or more, of which Excel kept the first 15.
func maybeRounded(v []byte) bool {
	if len(v) < 16 && !bytes.ContainsAny(v, "eE") {
		return false
	}
	f, err := strconv.ParseFloat(string(v), 64)
	if err != nil || f < 0 && f > -1e15 || f < 1e15 && f > -1e15 || f >= 1e21 || f <= -1e21 {
		return false
	}
	digits := strings.TrimPrefix(strconv.FormatFloat(f, 'f', -1, 64), "-")
	rest := strings.TrimRight(digits, "0")
	return len(rest) >= 14 && len(rest) <= 15
}

// bookWords are what is said of a workbook by its program.
type bookWords struct{ program, keeps, rounded, dropped, dates, errors string }

func wordsOf(b *bookfile.Book) bookWords {
	if b.OpenDocument {
		return bookWords{
			program: "LibreOffice", keeps: "A spreadsheet", rounded: "Numbers that may be rounded", dropped: "were dropped", dates: "Dates kept as text", errors: "Errors in cells",
		}
	}
	return bookWords{
		program: "Excel", keeps: "Excel", rounded: "Numbers Excel may have rounded", dropped: "Excel dropped", dates: "Dates Excel did not read", errors: "Excel errors",
	}
}

func (s *sheet) describe(t *csvTable, out *dbselectv1.OpenFile_builder) {
	own := s.book.Sheets[s.at]
	out.File = dbselectv1.DataFile_builder{Path: &s.path, Workbook: dbselectv1.WorkbookLayout_builder{Sheets: []*dbselectv1.SheetLayout{s.layout}}.Build()}.Build()
	out.Sheet, out.DetectedSheet = s.layout, s.detected
	if other := namedOtherwise(s.path, kindWorkbook); other != "" {
		out.NamedOtherwise = &other
	}
	stats, columns, tallies := t.file.Stats(), t.file.Columns(), t.file.Tallies()
	facts := dbselectv1.SheetFacts_builder{
		Workbook: new(filepath.Base(s.path)), Position: proto.Uint32(uint32(slices.Index(s.sheets, t) + 1)), Sheets: proto.Uint32(uint32(len(s.sheets))),
		Hidden: &own.Hidden, Dates1904: &s.book.Dates1904, Macros: &s.book.Macros, LeftOut: proto.Uint32(uint32(s.above)),
		Active: proto.Bool(s.book.Active == s.at), Others: proto.Uint32(uint32(s.book.Others)), Exported: proto.Bool(t.added == "" && t.edited() != nil),
	}
	for _, n := range own.Names {
		facts.Names = append(facts.Names, dbselectv1.NamedRange_builder{Name: &n.Name, Range: new(n.Range.String())}.Build())
	}
	cells := s.cells
	if header := int(s.layout.GetHeaderRow()); header > 0 {
		cells.Top = header
	}
	if stats.Done && stats.Rows > 0 {
		s.once.Do(func() { s.last, _ = t.file.Label(context.Background(), stats.Rows-1) })
		first := int64(s.cells.Top)
		if s.whole || s.cells.Bottom == bookfile.MostRows {
			cells.Bottom = int(s.last)
			if s.layout.GetHeaderRow() == 0 {
				first, _ = t.file.Label(context.Background(), 0)
				cells.Top = int(first)
			}
		}
		if s.last > 0 {
			facts.EmptyRows = proto.Uint64(uint64(max(s.last-first+1-stats.Rows, 0)))
		}
	}
	if cells.Right == bookfile.MostColumns {
		cells.Right = max(cells.Left+len(columns)-1, cells.Left)
	}
	if stats.Done {
		facts.Range = new(cells.String())
	}
	out.SheetFacts = facts.Build()
	add := func(id, title, detail string, count int64) {
		if count > 0 {
			out.Issues = append(out.Issues, dbselectv1.FileIssue_builder{Id: &id, Title: &title, Detail: &detail, Count: proto.Uint64(uint64(count))}.Build())
		}
	}
	of := wordsOf(s.book)
	add(s.issue(sheetRounded), of.rounded, of.keeps+" keeps 15 digits. These have more and end in zeros, so their last digits may be lost in the file.", stats.Found[sheetRounded])
	for i, n := range tallies {
		if n[tallyZeros] > 0 && n[tallyNumber] > 0 && i < len(columns) {
			add("zeros "+columns[i].Name, "Leading zeros that may be lost", fmt.Sprintf("%s holds %s that start with 0 and %s. The numbers may have had zeros that %s: the file does not hold them.",
				columns[i].Name, countOf(n[tallyZeros], "text"), countOf(n[tallyNumber], "number"), of.dropped), n[tallyNumber])
		}
	}
	mixed := int64(0)
	var where []string
	for i, n := range tallies {
		if n[tallyDate] > 0 && n[tallyDateText] > 0 && i < len(columns) {
			mixed += n[tallyDateText]
			look := "look like dates"
			if n[tallyDateText] == 1 {
				look = "looks like a date"
			}
			where = append(where, fmt.Sprintf("%s holds %s and %s that %s.", columns[i].Name, countOf(n[tallyDate], "date"), countOf(n[tallyDateText], "text"), look))
		}
	}
	add(s.issue(sheetDateText), of.dates, strings.Join(append(where, "They are kept as text."), " "), mixed)
	add(s.issue(sheetEarly), "Dates before 1 March 1900", "Excel counts a 29 February 1900 that never was, so these are shown as Excel shows them.", stats.Found[sheetEarly])
	add(s.issue(sheetUncalculated), "Formulas with no stored result", "The program that wrote this file did not calculate them. Open and save it in "+of.program+" to store them.", stats.Found[sheetUncalculated])
	add(s.issue(sheetError), of.errors, "These cells hold #N/A, #DIV/0!, or another error. They are NULL to SQL.", stats.Found[sheetError])
	add(s.issue(sheetOutside), "Cells left of the columns", "These rows have a cell to the left of the first column read, which is not shown. Choose a range that takes it in.", stats.Found[sheetOutside])
}

func (*sheet) issue(kind csvfile.ProblemKind) string {
	return map[csvfile.ProblemKind]string{
		sheetRounded: "rounded", sheetDateText: "date-text", sheetEarly: "early", sheetUncalculated: "not-calculated", sheetError: "error", sheetOutside: "outside",
	}[kind]
}

func (*sheet) malformed(*csvfile.Row) string { return "" }

func (s *sheet) failure(t *csvTable, err error) string {
	row, ok := errors.AsType[*csvfile.RowError](err)
	if !ok {
		return err.Error()
	}
	past := ""
	switch row.Row {
	case 1:
	case 2:
		past = " past its first row"
	default:
		past = " past its first " + countOf(row.Row-1, "row")
	}
	return fmt.Sprintf("The sheet can't be read%s: %v.", past, row.Err)
}

// previewRows is how many of a sheet's rows a preview shows.
const previewRows = headerRows

// previewSheet is the first rows of the first sheet a layout names, as the sheet has them: a column a letter, and every
// row by its number, the ones with no cell filled among them.
func previewSheet(ctx context.Context, path, password string, layout *dbselectv1.WorkbookLayout) (*dbselectv1.FilePreview, error) {
	w, err := openBook(path, password)
	if err != nil {
		return nil, err
	}
	defer w.close()
	name := w.book.Sheets[0].Name
	var given *dbselectv1.SheetLayout
	if len(layout.GetSheets()) > 0 {
		given = layout.GetSheets()[0]
		name = given.GetName()
	}
	at := slices.IndexFunc(w.book.Sheets, func(s bookfile.Sheet) bool { return s.Name == name })
	if at < 0 {
		return nil, fmt.Errorf("it has no sheet %s", name)
	}
	s := &sheet{workbook: w, at: at, layout: &dbselectv1.SheetLayout{}, cells: bookfile.Whole}
	if given.GetRange() != "" {
		if s.cells, err = s.rangeOf(given.GetRange()); err != nil {
			return nil, err
		}
	}
	rows, err := w.book.Rows(at, w.file)
	if err != nil {
		return nil, err
	}
	first, err := head(rows, s.cells, previewRows)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	right := 0
	for _, r := range first {
		for _, c := range r.Cells {
			right = max(right, c.Column)
		}
	}
	right = min(right, s.cells.Left+csvfile.MaxColumns)
	var columns []filedb.Column
	for c := s.cells.Left; c <= right; c++ {
		columns = append(columns, filedb.Column{Name: bookfile.Letters(c)})
	}
	result := dbselectv1.ResultSet_builder{Columns: filedb.ResultColumns(columns)}
	next := s.cells.Top
	for _, r := range first {
		if r.Number > int64(next)+previewRows {
			next = int(r.Number)
		}
		for ; int64(next) <= r.Number && len(result.Rows) < previewRows; next++ {
			cells := make([]*dbselectv1.Cell, len(columns))
			for i := range cells {
				cells[i] = dbselectv1.Cell_builder{IsNull: proto.Bool(true)}.Build()
			}
			if int64(next) == r.Number {
				for _, c := range r.Cells {
					if i := c.Column - s.cells.Left; i >= 0 && i < len(cells) {
						switch c.Kind {
						case bookfile.Error:
							cells[i].SetNote(string(c.Text))
						case bookfile.Uncalculated:
							cells[i].SetNote("not calculated")
						default:
							cells[i] = dbselectv1.Cell_builder{Text: new(strings.ToValidUTF8(string(c.Text), ""))}.Build()
						}
					}
				}
			}
			result.Rows = append(result.Rows, dbselectv1.Row_builder{Cells: cells, Number: proto.Uint64(uint64(next))}.Build())
		}
	}
	return dbselectv1.FilePreview_builder{Result: result.Build()}.Build(), nil
}
