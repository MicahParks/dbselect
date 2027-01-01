package files

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
	"weak"

	"github.com/MicahParks/dbselect/internal/csvfile"
	"github.com/MicahParks/dbselect/internal/editbook"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/xlsxfile"
)

var (
	_ engine.EditedSource = (*DB)(nil)
	_ engine.EditedReader = (*writtenReader)(nil)
)

// mostEdited is what the values of an edited sheet may take, which are held as it is compared.
const mostEdited = 512 << 20

// edited is the sheet of a table that was exported to be edited, or of a part of it, nil where it is no such one: a sheet
// that still has the rows' numbers, else the one of the exported sheet's name.
func (t *csvTable) edited() *sheet {
	s, ok := t.format.(*sheet)
	if !ok || s.record == nil {
		return nil
	}
	if s.numbered() > 0 {
		return s
	}
	only := true
	for _, other := range s.sheets {
		if o := other.format.(*sheet); o.at != s.at {
			if only = false; o.numbered() > 0 {
				return nil
			}
		}
	}
	if only || s.book.Sheets[s.at].Name == editbook.SheetName(s.record.Name) {
		return s
	}
	return nil
}

// rowsAt reads the sheet whole, through its password where it has one.
func (s *sheet) rowsAt() (*xlsxfile.Rows, error) { return s.book.Rows(s.at, s.over(s.file)) }

// numbered is the sheet's column that numbers exported rows, from 1, zero where it has none.
func (s *sheet) numbered() int {
	s.marking.Do(func() {
		rows, err := s.rowsAt()
		if err != nil {
			return
		}
		seen := 0
		// A sheet whose rows cannot be read says so where it is compared.
		_ = rows.Walk(context.Background(), func(row *xlsxfile.Row) bool {
			for _, c := range row.Cells {
				if c.Kind == xlsxfile.Text && string(c.Text) == editbook.MarkColumn {
					s.mark = c.Column
				}
			}
			seen++
			return s.mark == 0 && seen < headRows
		})
	})
	return s.mark
}

// exported are the rows the workbook was exported with.
func (w *workbook) exported(ctx context.Context) (*editbook.Rows, error) {
	w.reading.Lock()
	defer w.reading.Unlock()
	if rows := w.was.Value(); rows != nil {
		return rows, nil
	}
	rows, err := w.record.Load(ctx, w.over(w.file))
	if err != nil {
		return nil, err
	}
	w.was = weak.Make(rows)
	return rows, nil
}

// marks is the place of the column that numbers the exported rows, below zero where the sheet has none.
func (s *sheet) marks(t *csvTable) int {
	return slices.IndexFunc(t.file.Columns(), func(c csvfile.Column) bool { return c.Name == editbook.MarkColumn })
}

func (d *DB) Exported(ctx context.Context, table string) (*engine.Exported, error) {
	h, release := d.hold()
	defer release()
	f, err := h.written(table)
	if err != nil {
		return nil, err
	}
	t, ok := f.(*csvTable)
	if !ok {
		return nil, nil
	}
	s := t.edited()
	if s == nil {
		if s, ok := t.format.(*sheet); ok {
			switch {
			case s.unrecorded != nil:
				return nil, s.unrecorded
			case s.record == nil && s.marks(t) >= 0:
				return nil, errors.New("its hidden sheet " + editbook.RecordSheet + " is gone")
			case s.record != nil:
				return nil, errors.New("this sheet does not number the rows that were exported, so it is not known to have them")
			}
		}
		return nil, ctx.Err()
	}
	if !s.whole {
		return &engine.Exported{Refused: "the file was exported to be edited, and " + s.part(t)}, nil
	}
	if _, err := s.exported(ctx); err != nil {
		return nil, err
	}
	of := &s.record.Table
	out := &engine.Exported{Engine: of.Engine, Database: of.Database, Salt: of.Salt, Schema: of.Schema, Table: of.Name, Part: of.Part, At: of.At, Left: of.Left, Marked: s.marks(t) >= 0}
	for _, c := range of.Columns {
		out.Columns = append(out.Columns, c.Name)
	}
	for _, o := range s.others() {
		out.Others = append(out.Others, o.name)
	}
	return out, nil
}

// part says why a table that is a range of an exported sheet is not compared.
func (s *sheet) part(t *csvTable) string {
	if t.added != "" {
		for _, other := range s.sheets {
			if o := other.format.(*sheet); o.at == s.at && other.added == "" {
				return "this is only the range " + s.layout.GetRange() + " of its sheet: compare " + other.name + " instead"
			}
		}
	}
	return "only the range " + s.layout.GetRange() + " of it is read: clear the range under Read as, and compare again"
}

// others are the workbook's other sheets that number exported rows, a table of each.
func (s *sheet) others() (out []*csvTable) {
	seen := map[int]bool{s.at: true}
	for _, other := range s.sheets {
		if o := other.format.(*sheet); !seen[o.at] && o.numbered() > 0 {
			seen[o.at] = true
			out = append(out, other)
		}
	}
	return out
}

func (r *writtenReader) ReadEdited(ctx context.Context, table string, columns []engine.EditedColumn, key func(out []byte, values [][]byte) []byte, row func(r engine.WrittenRow) error) error {
	f, err := r.written(table)
	if err != nil {
		return err
	}
	t, ok := f.(*csvTable)
	if !ok {
		return errors.New("the file was not exported to be edited")
	}
	if err := t.file.Wait(ctx); err != nil {
		return err
	}
	s := t.edited()
	if s == nil || !s.whole {
		return errors.New("the file was not exported to be edited")
	}
	rows, err := s.readEdited(ctx, t, columns, key)
	if err != nil {
		return err
	}
	if err := t.changed(); err != nil {
		return err
	}
	for i := range rows {
		if err := row(rows[i].WrittenRow); err != nil {
			return err
		}
	}
	return nil
}

// editedRow is a row of the sheet, or an exported one it no longer has.
type editedRow struct {
	key  []byte
	mark int
	// known is the exported row it is, zero for none, and print its other values where only they can tell another's.
	known int
	print string
	empty bool
	// apart is a row that has the key of another exported one, and the values of its own.
	apart bool
	engine.WrittenRow
}

// edits reads a sheet beside its export.
type edits struct {
	*sheet
	was *editbook.Rows
	// columns begin with the compared ones, which the sheet has. at is each one's place in the export, below zero for
	// none, and holds what it keeps.
	columns  []engine.EditedColumn
	compared int
	at       []int
	holds    []editbook.Holds
	marked   bool
	key      func(out []byte, values [][]byte) []byte
	// named are the exported rows by their keys, and loose by what Excel may make of them.
	named map[string]int
	loose map[string][]int
	// told reports a column beside the key's whose values tell one row from another.
	told bool

	rows []editedRow
	// typed are the edited cells of the rows that are known, by column, in the sheet's order.
	typed [][]typedCell
	// claimed are the loose keys of the rows whose number does not say which they are: an exported row of one may be there.
	claimed map[string]bool
	// placed are the exported rows that are where they were, and present those that are in the sheet some other way.
	placed, present map[int]bool
	doubted         map[int]bool
}

func (s *sheet) readEdited(ctx context.Context, t *csvTable, columns []engine.EditedColumn, key func(out []byte, values [][]byte) []byte) ([]editedRow, error) {
	was, err := s.exported(ctx)
	if err != nil {
		return nil, err
	}
	e := &edits{
		sheet: s, was: was, columns: columns, compared: len(columns), marked: s.marks(t) >= 0, key: key,
		at: make([]int, len(columns)), holds: make([]editbook.Holds, len(columns)),
		named: make(map[string]int, was.Len()), loose: make(map[string][]int, was.Len()),
		typed: make([][]typedCell, len(columns)), claimed: map[string]bool{}, placed: map[int]bool{}, present: map[int]bool{}, doubted: map[int]bool{},
	}
	if at := slices.IndexFunc(columns, func(c engine.EditedColumn) bool { return c.Name == "" }); at >= 0 {
		e.compared = at
	}
	for i, c := range columns {
		e.at[i] = slices.IndexFunc(s.record.Columns, func(r editbook.Column) bool { return r.Name == c.Target })
		e.holds[i] = editbook.Holds{Kind: c.Type.Kind, Scale: c.Type.Scale}
		if at := e.at[i]; at >= 0 {
			e.holds[i].Kind, e.holds[i].Zeros = s.record.Columns[at].Kind, was.Zeros[at]
			e.told = e.told || i < e.compared && !c.Key
		}
	}
	for mark := 1; mark <= was.Len(); mark++ {
		if mark%4096 == 0 && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		values, _ := e.old(mark)
		k := key(nil, values[:e.compared])
		if !hasKey(k) {
			return nil, errors.New("a row was exported without a value in the key: pick the key the table has")
		}
		if e.named[string(k)] != 0 {
			return nil, errors.New("more than one row was exported with the same key: pick a key that is unique")
		}
		e.named[string(k)] = mark
		loose := e.looseKey(mark)
		e.loose[loose] = append(e.loose[loose], mark)
	}
	if err := e.walk(ctx, t); err != nil {
		return nil, err
	}
	for _, other := range s.others() {
		if err := e.elsewhere(ctx, other); err != nil {
			return nil, err
		}
	}
	return e.settle(ctx)
}

// old are an exported row's values, and the digests of those too long to be kept.
func (e *edits) old(mark int) (values [][]byte, sums map[int][]byte) {
	values = make([][]byte, len(e.columns))
	row := e.was.Row(mark)
	for i, at := range e.at {
		if at < 0 {
			continue
		}
		if values[i] = row[at].Text; row[at].Long != nil {
			if sums == nil {
				sums = map[int][]byte{}
			}
			sums[i] = row[at].Long.Sum
		}
	}
	return values, sums
}

func (e *edits) keyOf(mark int) []byte {
	values, _ := e.old(mark)
	return e.key(nil, values[:e.compared])
}

// says is an exported row's key in words.
func (e *edits) says(mark int) string {
	var says []string
	for i, c := range e.record.Columns {
		if c.Key {
			says = append(says, string(e.was.Row(mark)[i].Text))
		}
	}
	return strings.Join(says, ", ")
}

func joined(b *strings.Builder, text string) {
	b.WriteString(strconv.Itoa(len(text)))
	b.WriteByte(':')
	b.WriteString(text)
}

// looseKey is an exported row's key so that a cell Excel has changed has the same.
func (e *edits) looseKey(mark int) string {
	var b strings.Builder
	row := e.was.Row(mark)
	for i, c := range e.columns[:e.compared] {
		if c.Key && e.at[i] >= 0 {
			joined(&b, editbook.Loose(e.holds[i].Kind, &row[e.at[i]]))
		}
	}
	return b.String()
}

func (e *edits) looseCells(cells []*xlsxfile.Cell) string {
	var b strings.Builder
	for i, c := range e.columns[:e.compared] {
		if c.Key && e.at[i] >= 0 {
			joined(&b, editbook.LooseCell(e.holds[i].Kind, cells[i]))
		}
	}
	return b.String()
}

// printOf is what a row's values beside its key are, loosely: value is one's.
func (e *edits) printOf(value func(i int) string) string {
	h := sha256.New()
	for i, c := range e.columns[:e.compared] {
		if !c.Key && e.at[i] >= 0 {
			text := value(i)
			_, _ = io.WriteString(h, strconv.Itoa(len(text))+":"+text)
		}
	}
	return string(h.Sum(nil))
}

// fits reports cells whose key is an exported row's, as Excel may have changed it.
func (e *edits) fits(mark int, cells []*xlsxfile.Cell) bool {
	row := e.was.Row(mark)
	for i, c := range e.columns[:e.compared] {
		if c.Key && (e.at[i] < 0 || !editbook.Judge(e.book, editbook.Holds{Kind: e.holds[i].Kind}, &row[e.at[i]], cells[i]).Kept) {
			return false
		}
	}
	return true
}

// mostAlike is how many exported rows are looked through for the one a cell's key is.
const mostAlike = 64

// rowOf is the exported row that cells are, zero for none: the one their number says, if its key is still there, else
// the one of their key. several is a key that Excel changed, and that more than one may have had.
func (e *edits) rowOf(mark int, own []byte, cells []*xlsxfile.Cell) (known int, several bool) {
	if mark != 0 && e.fits(mark, cells) {
		return mark, false
	}
	if known = e.named[string(own)]; known != 0 || !hasKey(own) {
		return known, false
	}
	for i, of := range e.loose[e.looseCells(cells)] {
		if i >= mostAlike {
			return 0, true
		}
		if e.fits(of, cells) {
			if known != 0 {
				return 0, true
			}
			known = of
		}
	}
	return known, false
}

// whose tells of cells that have the key of one exported row and the number of another whose values the rest are. apart
// is a key that was moved without the row, or one where nothing tells, and mixed cells with values of both.
func (e *edits) whose(mark, known int, cells []*xlsxfile.Cell) (apart, mixed bool) {
	own, others, tell := 0, 0, false
	for i, at := range e.at[:e.compared] {
		if at < 0 || e.columns[i].Key {
			continue
		}
		marked, named := e.was.Row(mark)[at], e.was.Row(known)[at]
		holds := editbook.Holds{Kind: e.holds[i].Kind}
		of := editbook.Judge(e.book, holds, &marked, cells[i]).Kept
		as := editbook.Judge(e.book, holds, &named, cells[i]).Kept
		switch {
		case of && as:
			continue
		case of:
			own++
		case as:
			others++
		}
		tell = true
	}
	return tell && own >= others, own > 0
}

func (e *edits) walk(ctx context.Context, t *csvTable) error {
	names := make([]string, e.compared)
	for i := range names {
		names[i] = e.columns[i].Name
	}
	places, err := t.places(names)
	if err != nil {
		return err
	}
	// in is the place of each column of the sheet among the ones compared.
	in := make(map[int]int, e.compared)
	for i, at := range places {
		in[at+e.cells.Left] = i
	}
	numbers := 0
	if e.marked {
		numbers = e.cells.Left + e.marks(t)
	}
	reader, err := e.rowsAt()
	if err != nil {
		return err
	}
	if err := reader.Prepare(ctx, func(int64) {}); err != nil {
		return err
	}
	merges, err := e.joinedCells(reader)
	if err != nil {
		return err
	}
	over := newCover(merges, in)
	held := 0
	cells := make([]*xlsxfile.Cell, e.compared)
	values, kept, byExcel, formulas := make([][]byte, e.compared), make([]bool, e.compared), make([]bool, e.compared), make([]bool, e.compared)
	all, none := slices.Repeat([]bool{true}, e.compared), make([]bool, e.compared)
	var wrong error
	err = reader.Walk(ctx, func(row *xlsxfile.Row) bool {
		if ctx.Err() != nil {
			wrong = ctx.Err()
			return false
		}
		header := int64(e.layout.GetHeaderRow())
		if row.Number >= header && row.Number < int64(e.cells.Top) {
			return true
		}
		clear(cells)
		filled, mark := false, 0
		for i := range row.Cells {
			c := &row.Cells[i]
			if numbers != 0 && c.Column == numbers {
				mark = e.was.Mark(c)
				continue
			}
			if at, ok := in[c.Column]; ok {
				cells[at], filled = c, true
			}
		}
		if !filled && mark == 0 {
			return true
		}
		clear(values)
		for i, c := range cells {
			// The key a cell shows names the row, before any judgment of an edit.
			if c != nil && e.columns[i].Key {
				values[i] = editbook.Judge(e.book, editbook.Holds{Kind: e.holds[i].Kind, Scale: engine.AnyScale}, nil, c).Text
			}
		}
		k := e.key(nil, values)
		r := editedRow{key: k, mark: mark, empty: !filled}
		several := false
		if filled {
			r.known, several = e.rowOf(mark, k, cells)
		}
		if row.Number < header {
			if mark == 0 && r.known == 0 {
				return true
			}
			wrong = fmt.Errorf("row %d of the sheet was exported, and is above the header, in row %d: move the header back to the top", row.Number, header)
			return false
		}
		r.Number = uint64(row.Number)
		r.Edit = &engine.RowEdit{Column: -1, Hidden: row.Hidden}
		var old []editbook.Value
		if r.known != 0 {
			r.Edit.Known, old = true, e.was.Row(r.known)
			r.Edit.Old, r.Edit.Sums = e.old(r.known)
			r.key = e.key(nil, r.Edit.Old[:e.compared])
			switch {
			case mark == 0:
				r.Edit.Unproven = true
			case mark != r.known:
				r.apart, r.Edit.Unproven = e.whose(mark, r.known, cells)
			}
		}
		if filled && (mark == 0 || mark != r.known) {
			e.claimed[e.looseCells(cells)] = true
		}
		clear(values)
		clear(kept)
		clear(byExcel)
		clear(formulas)
		switch {
		case !filled:
			r.Edit.Why = "every cell of it is empty: delete the row in Excel if it is to be deleted"
		case several:
			r.Edit.Why = "its key may be that of more than one row that was exported, since Excel changed it: format the cell as text and enter it again"
		}
		for i, c := range cells {
			var before *editbook.Value
			if old != nil && e.at[i] >= 0 {
				before = &old[e.at[i]]
			}
			j := editbook.Judge(e.book, e.holds[i], before, c)
			values[i], kept[i], byExcel[i], formulas[i] = j.Text, j.Kept, j.ByExcel, c != nil && c.Formula
			if j.Why != "" && r.Edit.Why == "" {
				if r.Edit.Why, r.Edit.Column = j.Why, i; c != nil {
					values[i] = c.Text
				}
			}
		}
		// Most rows are as they were, and share what says so.
		r.Edit.Kept, r.Edit.ByExcel, r.Edit.Formulas, r.Values = all, none, none, r.Edit.Old
		if r.known != 0 {
			r.Values = r.Edit.Old[:e.compared:e.compared]
		}
		if slices.Contains(byExcel, true) {
			r.Edit.ByExcel = slices.Clone(byExcel)
		}
		if slices.Contains(formulas, true) {
			r.Edit.Formulas = slices.Clone(formulas)
		}
		as := !slices.Contains(kept, false)
		if !as {
			r.Edit.Kept, r.Values = slices.Clone(kept), engine.CloneValues(values)
			for _, v := range r.Values {
				held += len(v) + 24
			}
		}
		switch {
		case r.known != 0 && (as || mark == r.known):
			e.placed[r.known] = true
		case e.told && filled && mark == 0:
			r.print = e.printOf(func(i int) string { return editbook.LooseCell(e.holds[i].Kind, cells[i]) })
		}
		at, ok := over.at(row.Number)
		if !ok {
			wrong = errors.New("its merged cells lie over one another")
			return false
		}
		if at >= 0 && r.Edit.Why == "" {
			r.Edit.Why, r.Edit.Column = "the cell is merged with others, which leaves it no value of its own: unmerge it", at
		}
		if r.known != 0 && !r.apart && !as {
			for i, c := range cells {
				if !kept[i] && !e.columns[i].Key && e.at[i] >= 0 {
					by, ok := editbook.Step(e.holds[i].Kind, &old[e.at[i]], c)
					if !ok {
						by = math.NaN()
					}
					e.typed[i] = append(e.typed[i], typedCell{row: int32(len(e.rows)), now: looseSum(editbook.LooseCell(e.holds[i].Kind, c)), by: by})
					held += 32
				}
			}
		}
		if held > mostEdited {
			wrong = fmt.Errorf("the sheet holds more than %d MB", mostEdited>>20)
			return false
		}
		e.rows = append(e.rows, r)
		return true
	})
	return errors.Join(err, wrong)
}

// joinedCells are the sheet's merges, which its workbook counts each time they are read.
func (s *sheet) joinedCells(rows *xlsxfile.Rows) ([]xlsxfile.Range, error) {
	s.joining.Lock()
	defer s.joining.Unlock()
	if s.asked {
		return s.joined, nil
	}
	merges, err := rows.Merges()
	if err != nil {
		return nil, err
	}
	s.joined, s.asked = merges, true
	return merges, nil
}

// cover finds the compared cells that a merge leaves without a value, row by row.
type cover struct {
	merges, over []xlsxfile.Range
	columns      []int
	in           map[int]int
}

func newCover(merges []xlsxfile.Range, in map[int]int) *cover {
	return &cover{merges: merges, columns: slices.Sorted(maps.Keys(in)), in: in}
}

// at is the place of the row's first such column, below zero for none. It is not ok where two merges have one cell,
// which Excel never writes and which would take their number of times as long.
func (c *cover) at(row int64) (int, bool) {
	reaches := func(m xlsxfile.Range) int {
		from, _ := slices.BinarySearch(c.columns, m.Left)
		if from < len(c.columns) && c.columns[from] <= m.Right {
			return from
		}
		return -1
	}
	for ; len(c.merges) > 0 && int64(c.merges[0].Top) <= row; c.merges = c.merges[1:] {
		if m := c.merges[0]; int64(m.Bottom) >= row && reaches(m) >= 0 {
			if c.over = append(c.over, m); len(c.over) > 2*len(c.columns) {
				return -1, false
			}
		}
	}
	c.over = slices.DeleteFunc(c.over, func(m xlsxfile.Range) bool { return int64(m.Bottom) < row })
	found, covered := -1, 0
	for _, m := range c.over {
		for i := reaches(m); i < len(c.columns) && c.columns[i] <= m.Right; i++ {
			if covered++; covered > len(c.columns) {
				return -1, false
			}
			if at := c.in[c.columns[i]]; (c.columns[i] != m.Left || row != int64(m.Top)) && (found < 0 || at < found) {
				found = at
			}
		}
	}
	return found, true
}

// elsewhere finds the exported rows that another sheet numbers.
func (e *edits) elsewhere(ctx context.Context, t *csvTable) error {
	s := t.format.(*sheet)
	numbers := s.numbered()
	reader, err := s.rowsAt()
	if err != nil {
		return err
	}
	if err := reader.Prepare(ctx, func(int64) {}); err != nil {
		return err
	}
	return reader.Walk(ctx, func(row *xlsxfile.Row) bool {
		for i := range row.Cells {
			if row.Cells[i].Column == numbers {
				if mark := e.was.Mark(&row.Cells[i]); mark != 0 {
					e.doubted[mark] = true
				}
			}
		}
		return ctx.Err() == nil
	})
}

// moved sets aside the rows without a number whose values are those of another exported row that is not in its place:
// their keys were moved without them. A new row of a sheet that numbers its rows is taken for one.
func (e *edits) moved() {
	if !slices.ContainsFunc(e.rows, func(r editedRow) bool { return r.print != "" }) {
		return
	}
	free := map[string]int{}
	for mark := 1; mark <= e.was.Len(); mark++ {
		if e.placed[mark] {
			continue
		}
		row := e.was.Row(mark)
		free[e.printOf(func(i int) string { return editbook.Loose(e.holds[i].Kind, &row[e.at[i]]) })] = mark
	}
	for i := range e.rows {
		r := &e.rows[i]
		of := free[r.print]
		if r.print == "" || of == 0 || of == r.known || r.known == 0 && (e.marked || !hasKey(r.key)) {
			continue
		}
		e.doubted[of] = true
		r.Edit.Column = -1
		r.Edit.Why = "it has the values that were exported with the key " + e.says(of) + ", and another key: keys may have been changed, sorted, or moved without the rest of their rows"
	}
}

// hasKey reports a row that its key names, by the bytes a compare gives one.
func hasKey(k []byte) bool { return len(k) > 0 && k[0] != 0 }

// settle tells the rows whose keys were not exported apart, new ones from those whose key was changed or lost, adds the
// exported rows the sheet no longer has, and sorts them all by their keys.
func (e *edits) settle(ctx context.Context) ([]editedRow, error) {
	if err := e.rearranged(ctx); err != nil {
		return nil, err
	}
	e.moved()
	// there counts the rows of each key, and held those that have it with the values it was exported with.
	there, held := make(map[string]int, len(e.rows)), make(map[string]int, len(e.rows))
	for _, r := range e.rows {
		if there[string(r.key)]++; !r.apart {
			held[string(r.key)]++
		}
	}
	for i := range e.rows {
		r := &e.rows[i]
		if r.apart {
			e.present[r.mark] = true
			r.Edit.Column = -1
			r.Edit.Why = "its key was " + e.says(r.mark) + " when it was exported, and is another row's now: keys may have been sorted or moved without the rest of their rows"
			continue
		}
		if r.Edit.Known {
			if r.mark != 0 && there[string(r.key)] > 1 && there[string(e.keyOf(r.mark))] == 0 {
				// Its key was changed to one that another row has.
				e.present[r.mark] = true
			}
			continue
		}
		if r.mark != 0 {
			// A copy of a row that is still there is a new one.
			if held[string(e.keyOf(r.mark))] == 0 {
				e.present[r.mark] = true
				switch {
				case hasKey(r.key):
					r.Edit.Why = "its key was " + e.says(r.mark) + " when it was exported. Change a key in the table itself, or delete the row and add a new one"
				case r.Edit.Column >= 0 || r.Edit.Why == "":
					r.Edit.Why = "its key is empty: it was " + e.says(r.mark)
				}
				r.Edit.Column = -1
				continue
			}
		}
		if hasKey(r.key) || r.empty {
			continue
		}
		if r.Edit.Lost = !e.marked; r.Edit.Why == "" {
			if r.Edit.Fresh = e.marked; !e.marked {
				r.Edit.Why = "it has no key, and the sheet no longer numbers its rows, so it may be new or any that was exported"
			}
		}
	}
	// What a row left behind that was cut and pasted elsewhere is no row.
	rows := slices.DeleteFunc(e.rows, func(r editedRow) bool { return r.empty && !e.present[r.mark] })
	for mark := 1; mark <= e.was.Len(); mark++ {
		if mark%4096 == 0 && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if e.present[mark] || e.placed[mark] {
			continue
		}
		values, sums := e.old(mark)
		k := e.key(nil, values[:e.compared])
		if there[string(k)] != 0 {
			continue
		}
		rows = append(rows, editedRow{key: k, WrittenRow: engine.WrittenRow{
			Values: values[:e.compared:e.compared],
			Edit:   &engine.RowEdit{Known: true, Gone: true, Doubt: e.doubted[mark] || e.claimed[e.looseKey(mark)], Old: values, Sums: sums, Column: -1},
		}})
	}
	slices.SortStableFunc(rows, func(a, b editedRow) int { return bytes.Compare(a.key, b.key) })
	return rows, nil
}
