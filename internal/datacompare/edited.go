package datacompare

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strconv"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/xlsxfile"
)

// Edits is what a compare with a workbook found beside its differences.
type Edits struct {
	// ByExcel counts, for each column compared, the values that Excel changed by itself, which are no edit.
	ByExcel []uint64
	// Conflicts are the rows set aside since the database changed them after the export.
	Conflicts uint64
	// Elsewhere are the rows edited whose other values the database changed after the export: those are kept.
	Elsewhere uint64
	// Beyond are the table's rows that were not exported, and Hidden the differences in rows the sheet does not show.
	Beyond, Hidden uint64
	// Unproven are the differences of rows that may not be the ones their values are of, and Withheld the exported rows
	// that are not in the sheet as they were, and that may still be there or in another.
	Unproven, Withheld uint64
	// Moved counts, for each column compared, the unproven edits that may be another row's values, and Covered are the
	// updates of rows filled at once of which the sheet hides some.
	Moved   []uint64
	Covered uint64
	// Formulas are the values to write that a formula computes.
	Formulas uint64
	// Numbered are the new rows that had no key, and From the first number given to one.
	Numbered uint64
	From     string
}

const (
	// mostFresh and mostFreshBytes bound the new rows without a key, which wait in memory for their numbers.
	mostFresh      = 100_000
	mostFreshBytes = 64 << 20
)

// verdict is what a row of an edited file comes to.
type verdict int

const (
	alike verdict = iota
	differs
	setAside
)

// freshRow is a new row that has no key yet.
type freshRow struct {
	values   [][]byte
	number   uint64
	formulas []int
	hidden   bool
	// there is the key of a row the table was given since the export that has the same values.
	there string
}

// editedColumns has a file's columns read as the types of the table they were exported from.
func editedColumns(source *engine.DataTable, of *engine.Exported, target dbselectv1.Engine, table *engine.DataTable, pairs []ColumnPair) {
	if of.Engine != target.String() {
		return
	}
	for i := range source.Columns {
		c := &source.Columns[i]
		name := c.Name
		if at := slices.IndexFunc(pairs, func(p ColumnPair) bool { return p.Source == c.Name }); at >= 0 {
			name = pairs[at].Target
		}
		at := slices.IndexFunc(table.Columns, func(t engine.DataColumn) bool { return t.Name == name })
		if at >= 0 && table.Columns[at].Type.Kind == engine.KindOwn && slices.Contains(of.Columns, name) {
			c.Native = &engine.NativeType{Engine: target, Own: table.Columns[at].Type.Own}
		}
	}
}

func (t *Table) readEdited(ctx context.Context, from engine.WrittenReader, key func(out []byte, values [][]byte) []byte, row func(r engine.WrittenRow) error) error {
	r, ok := from.(engine.EditedReader)
	if !ok {
		return errors.New("the file cannot be read beside its export")
	}
	columns := make([]engine.EditedColumn, 0, len(t.compared)+len(t.beside))
	for i := range t.compared {
		c := t.column(i)
		columns = append(columns, engine.EditedColumn{Name: c.Source.Name, Target: c.Target.Name, Type: c.Target.Type, Key: t.isKey(i)})
	}
	for _, c := range t.beside {
		columns = append(columns, engine.EditedColumn{Target: c.Target.Name, Type: c.Target.Type})
	}
	return r.ReadEdited(ctx, t.Source.Name, columns, key, row)
}

func (r *row) edit() *engine.RowEdit {
	if r.batch == nil || r.batch.edits == nil {
		return nil
	}
	return r.batch.edits[r.at]
}

// asWritten is a value of the table's as a file writes it.
func asWritten(c *engine.DataColumn, v []byte) []byte {
	if v == nil || c.Type.Kind != engine.KindBytes {
		return v
	}
	return hex.AppendEncode([]byte(`\x`), v)
}

// alike reports two values of a file's that the target's column keeps as one. a and b are scratch.
func (p *valuePair) alike(x, y []byte, a, b *[]byte) bool {
	if none := p.nothing(x); none || p.nothing(y) {
		return none && p.nothing(y)
	}
	if bytes.Equal(x, y) {
		return true
	}
	var ok bool
	if *a, _, ok = p.source.convert((*a)[:0], x); !ok {
		return false
	}
	if *b, _, ok = p.source.convert((*b)[:0], y); !ok {
		return false
	}
	return bytes.Equal(*a, *b)
}

// exported reports a column that the file's export had.
func (t *Table) exported(i int) bool {
	return slices.Contains(t.Exported.Columns, t.column(i).Target.Name)
}

// besides finds the target's columns that a delete is to be weighed by, though the file is not compared by them.
func (t *Table) besides(target dbselectv1.Engine) {
	for i := range t.Target.Columns {
		c := &t.Target.Columns[i]
		if c.Computed != "" || slices.ContainsFunc(t.compared, func(at int) bool { return t.Columns[at].Target == c || t.Columns[at].Target.Name == c.Name }) {
			continue
		}
		source := engine.DataColumn{Name: c.Name, Type: t.Source.Columns[0].Type, Excel: true}
		own := c.Type.Kind == engine.KindOwn && t.Exported.Engine == target.String()
		if own {
			source.Type = c.Type
		}
		switch readable := unreadable(source.Type, c.Type, own) == ""; {
		case readable && slices.Contains(t.Exported.Columns, c.Name):
			t.beside = append(t.beside, &Column{Source: &source, Target: c, pair: pairOf(source.Type, c.Type)})
		case slices.Contains(t.Exported.Columns, c.Name), slices.Contains(t.Exported.Left, c.Name), c.Type.Kind == engine.KindNone:
			t.Unseen = append(t.Unseen, c.Name)
		default:
			t.later = append(t.later, c)
		}
	}
}

// still reports a value of the target's that is as it was exported, at a place in the row's Old.
func (*Table) still(c *Column, i int, e *engine.RowEdit, now []byte, a, b *[]byte) bool {
	if sum := e.Sums[i]; sum != nil {
		is := sha256.Sum256(asWritten(c.Target, now))
		return now != nil && bytes.Equal(is[:], sum)
	}
	same, _ := c.pair.same(e.Old[i], now, a, b)
	return same
}

// leaves reports a value that a new row of an edited file has none for, and the database's default fills.
func (t *Table) leaves(source [][]byte, i int) bool {
	c := t.column(i).Target
	return t.Exported != nil && source != nil && source[i] == nil && (c.Default || c.Numbered) && !t.isKey(i)
}

// emptied is the value of an empty cell: no text rather than no value, where the column takes no NULL.
func (t *Table) emptied(values [][]byte, fresh bool) {
	for i, v := range values {
		c := t.column(i).Target
		if v == nil && c.Type.Kind == engine.KindText && !c.Nullable && !c.Type.EmptyNull && !t.isKey(i) && (!fresh || !c.Default && !c.Numbered) {
			values[i] = []byte{}
		}
	}
}

// Excel reports a pair whose source is a sheet of a workbook.
func (t *Table) Excel() bool {
	return t.Source != nil && len(t.Source.Columns) > 0 && t.Source.Columns[0].Excel
}

const noNull = "the cell is empty, and the column takes no NULL"

// missing reports a value to write that is none, in a column that takes none. A trigger may fill it.
func (t *Table) missing(values [][]byte, i int, fresh bool) bool {
	c := t.column(i)
	return !c.Target.Nullable && len(t.Target.Triggers) == 0 && !t.isKey(i) && c.pair.nothing(values[i]) && (!fresh || !t.leaves(values, i))
}

func (t *Table) aside(r *row, i int, why string) Skip {
	out := Skip{Number: r.number(), Reason: why}
	if i >= 0 {
		out.Column, out.Value = t.column(i).Target.Name, t.value(t.column(i).Source, r.values[i])
	}
	return out
}

func shownAs(v Value) string {
	switch {
	case v.Null:
		return "NULL"
	case v.Text == "":
		return "empty"
	}
	return cut(v.Text, 80)
}

// weigh tells what a row of an edited file is beside the target's of its key, which is nil where the table has none. A
// value no one edited is never written: what the target has there stands.
func (t *Table) weigh(r *row, target, beside [][]byte, d *diff, m *merged, a, b *[]byte) (verdict, Skip) {
	e := r.edit()
	d.source, d.target, d.changed, d.formulas, d.number, d.fresh = nil, nil, d.changed[:0], nil, r.number(), false
	if e.Why != "" {
		return setAside, t.aside(r, e.Column, e.Why)
	}
	conflict := func(i int, why string) (verdict, Skip) {
		m.edits.Conflicts++
		return setAside, t.aside(r, i, why)
	}
	switch {
	case e.Gone && target == nil:
		return alike, Skip{}
	case e.Gone && e.Doubt:
		m.edits.Withheld++
		return alike, Skip{}
	case e.Gone:
		if why := t.moved(e, target, beside, a, b); why != "" && !t.overwrite {
			return conflict(t.keys[0], "it was deleted in the file, and "+why)
		}
		d.kind, d.target = Delete, target
		return differs, Skip{}
	case target == nil && !e.Known:
		t.emptied(r.values, true)
		if skip, ok := t.unheld(r, a); ok {
			return setAside, skip
		}
		for i := range r.values {
			if t.missing(r.values, i, true) {
				return setAside, t.aside(r, i, noNull)
			}
		}
		d.kind, d.source = Insert, r.values
		for i, v := range r.values {
			if t.column(i).pair.rounds(v, a) {
				m.rounded[i]++
			}
			if e.Formulas[i] {
				d.formulas = append(d.formulas, i)
			}
		}
		t.told(e.Hidden, d, m)
		return differs, Skip{}
	}
	t.emptied(r.values, false)
	var found, moved []int
	for i := range t.compared {
		c := t.column(i)
		if e.Known && (e.Kept[i] || e.Sums[i] == nil && c.pair.alike(r.values[i], e.Old[i], a, b)) {
			if e.ByExcel[i] {
				m.edits.ByExcel[i]++
			}
			if target != nil {
				if !t.still(c, i, e, target[i], a, b) {
					moved = append(moved, i)
				}
				r.values[i] = asWritten(c.Target, target[i])
			}
			continue
		}
		if target != nil {
			same, rounded := c.pair.same(r.values[i], target[i], a, b)
			// A new row written before leaves the same columns empty that a default has filled since.
			if same || !e.Known && t.leaves(r.values, i) {
				continue
			}
			// A rule passes over how far an edit is from what the table has, and never that the table changed.
			if e.Known && c.alike(t.rules[i], r.values[i], target[i], a, b) {
				if !t.overwrite && !t.still(c, i, e, target[i], a, b) {
					return conflict(i, t.changedSince(c, i, e, target[i]))
				}
				continue
			}
			if rounded {
				m.rounded[i]++
			}
		}
		if !c.pair.holds(r.values[i], a) {
			return setAside, t.aside(r, i, "it is not "+names[c.Target.Type.Kind])
		}
		if t.missing(r.values, i, false) {
			return setAside, t.aside(r, i, noNull)
		}
		found = append(found, i)
	}
	switch {
	case len(found) == 0:
		if target != nil {
			m.same++
		}
		return alike, Skip{}
	case target == nil:
		return conflict(found[0], "the database no longer has this row: it was deleted after the export")
	case !e.Known:
		return conflict(t.keys[0], "the table has a row of this key that was not exported, so it may be another row: give the new one a key of its own")
	}
	for _, i := range found {
		c := t.column(i)
		if t.overwrite || t.still(c, i, e, target[i], a, b) {
			continue
		}
		if !t.exported(i) {
			return conflict(i, "the column was not exported, and the table has "+shownAs(t.value(c.Target, target[i]))+" there")
		}
		return conflict(i, t.changedSince(c, i, e, target[i]))
	}
	d.kind, d.source, d.target, d.changed = Update, r.values, target, append(d.changed, found...)
	for _, i := range found {
		if e.Formulas[i] {
			d.formulas = append(d.formulas, i)
		}
	}
	if len(moved) > 0 {
		m.edits.Elsewhere++
	}
	if e.Unproven {
		m.edits.Unproven++
	}
	if e.Covered {
		m.edits.Covered++
	}
	if e.Moved != nil {
		for _, i := range found {
			if e.Moved[i] {
				m.edits.Moved[i]++
			}
		}
	}
	t.told(e.Hidden, d, m)
	return differs, Skip{}
}

func (t *Table) changedSince(c *Column, i int, e *engine.RowEdit, now []byte) string {
	was := shownAs(t.value(c.Source, e.Old[i]))
	if e.Sums[i] != nil {
		was = "another value"
	}
	return "the database changed it after the export, from " + was + " to " + shownAs(t.value(c.Target, now))
}

// moved says what the database changed of a row since it was exported; empty for nothing.
func (t *Table) moved(e *engine.RowEdit, target, beside [][]byte, a, b *[]byte) string {
	since := func(c *engine.DataColumn, v []byte) string {
		return "the table has " + shownAs(t.value(c, v)) + " in its " + c.Name + ", which was not exported"
	}
	for i := range t.compared {
		c := t.column(i)
		switch {
		case !t.exported(i) && target[i] != nil:
			return since(c.Target, target[i])
		case t.exported(i) && !t.still(c, i, e, target[i], a, b):
			return "the database changed its " + c.Target.Name + " after the export"
		}
	}
	for i, c := range t.beside {
		if !t.still(c, len(t.compared)+i, e, beside[i], a, b) {
			return "the database changed its " + c.Target.Name + " after the export"
		}
	}
	for i, c := range t.later {
		if v := beside[len(t.beside)+i]; v != nil {
			return since(c, v)
		}
	}
	return ""
}

func (*Table) told(hidden bool, d *diff, m *merged) {
	m.edits.Formulas += uint64(len(d.formulas))
	if hidden {
		m.edits.Hidden++
	}
}

// unnumbered says why a new row without a key is not given one; empty where it is: the database numbers the key.
func (t *Table) unnumbered() string {
	c := t.column(t.keys[0]).Target
	switch {
	case len(t.keys) > 1 || !c.Numbered || c.Type.Kind != engine.KindNumber || c.Type.Scale > 0:
		return "it is a new row, and the database does not number its key: enter one"
	case strings.TrimSpace(t.TargetWhere) != "":
		return "it is a new row, and with a condition on the table its next number is not known: enter one, or clear the condition"
	}
	return ""
}

// keyless takes a row of an edited file that no key names: a new one waits for its number, and any other is set aside.
func (s *side) keyless(k int) error {
	r, t := s.ahead, s.table
	e := r.edit()
	skip := t.aside(r, k, "")
	skip.Key = e.Lost
	switch {
	case e.Why != "":
		skip = t.aside(r, e.Column, e.Why)
		skip.Key = e.Lost
	case len(r.values[k]) > 0:
		skip.Reason = "it is not " + names[t.column(k).Target.Type.Kind]
	case t.unnumbered() != "":
		skip.Reason = t.unnumbered()
	case len(s.fresh) >= mostFresh || s.freshBytes >= mostFreshBytes:
		skip.Reason = "too many new rows have no key: enter their keys, or bring them back in parts"
	default:
		row := &freshRow{values: engine.CloneValues(r.values), number: r.number(), hidden: e.Hidden}
		t.emptied(row.values, true)
		for i, v := range row.values {
			s.freshBytes += len(v) + 32
			if e.Formulas[i] {
				row.formulas = append(row.formulas, i)
			}
		}
		s.fresh = append(s.fresh, row)
		return nil
	}
	if s.aside == nil {
		return nil
	}
	return s.aside(skip, r)
}

// numbers is the highest number either side has in its key.
type numbers struct{ last []byte }

func (n *numbers) see(s *side, there bool) {
	if there && len(s.key) == 1 && (n.last == nil || compareNumbers(s.key[0], n.last) > 0) {
		n.last = append(n.last[:0], s.key[0]...)
	}
}

// digestOf is a row's values but its key's as the target keeps them, and those a default fills.
func (t *Table) digestOf(values [][]byte, source bool, leave []bool) string {
	var out, scratch []byte
	for i, v := range values {
		if t.isKey(i) || leave[i] {
			continue
		}
		p := &t.column(i).pair
		conv, none := &p.target, p.null(v)
		if source {
			conv, none = &p.source, p.nothing(v)
		}
		if none {
			out = append(out, 0)
			continue
		}
		var ok bool
		if scratch, _, ok = conv.convert(scratch[:0], v); !ok {
			scratch = append(scratch[:0], v...)
		}
		out = append(binary.AppendUvarint(append(out, 1), uint64(len(scratch))), scratch...)
	}
	sum := sha256.Sum256(out)
	return string(sum[:])
}

// met looks for a row of the table's that was not exported among the new rows without a key. One of the same values was
// written by an earlier sync of the file, and must not be written twice.
func (s *side) met(r *row) error {
	if len(s.fresh) == 0 {
		return nil
	}
	t := s.table
	if s.given == nil {
		s.given, s.left = make(map[string][]*freshRow, len(s.fresh)), make([]bool, len(t.compared))
		for i := range s.left {
			s.left[i] = slices.ContainsFunc(s.fresh, func(f *freshRow) bool { return t.leaves(f.values, i) })
		}
		for _, f := range s.fresh {
			k := t.digestOf(f.values, true, s.left)
			s.given[k] = append(s.given[k], f)
		}
	}
	k := t.digestOf(r.values, false, s.left)
	if same := s.given[k]; len(same) > 0 {
		same[0].there, s.given[k] = string(r.key[0]), same[1:]
	}
	return nil
}

// counter is how the database numbers the key: last is the number it gave last, zero where it only counts on from the
// highest, and why says that a new row is not to be given one here.
type counter struct {
	last *big.Int
	why  string
}

// counter reads it. A number past the highest key alone may be one that a deleted row had.
func (t *Table) counter(ctx context.Context, p *Plan, reader engine.DataReader) (counter, error) {
	none := counter{last: new(big.Int), why: "it is a new row, and how far the database has counted its key cannot be read: enter one"}
	db, ok := p.Target.DB.(engine.KeyCounter)
	if !ok {
		return none, nil
	}
	last, step, ok, err := db.LastNumber(t.Target.Schema, t.Target.Name, t.column(t.keys[0]).Target.Name, func(st engine.DataStatement, columns int) (first [][]byte, err error) {
		err = reader.ReadData(ctx, st, make([]engine.DataColumn, columns), func(values [][]byte) error {
			if first == nil {
				first = engine.CloneValues(values)
			}
			return nil
		})
		return first, err
	})
	if err != nil {
		return none, fmt.Errorf("failed to read how far %s has numbered its rows: %w", t.Target.Name, err)
	}
	out := counter{last: new(big.Int)}
	if last != "" {
		if _, isNumber := out.last.SetString(last, 10); !isNumber {
			return none, nil
		}
	}
	switch {
	case !ok:
		return none, nil
	case step != "1":
		out.why = "it is a new row, and the database counts its key by " + step + ": enter one"
	}
	return out, nil
}

// number gives the new rows without a key the numbers past the highest and the database's last, in the file's order, and
// hands them on.
func (t *Table) number(src *side, high *numbers, counter counter, m *merged, aside *asides, on func(d *diff) error, a *[]byte) error {
	next := new(big.Int)
	if high.last != nil {
		if _, ok := next.SetString(string(high.last), 10); !ok {
			return errors.New("the highest key is no whole number, so new rows cannot be numbered")
		}
	}
	if next.Sign() < 0 {
		next.SetInt64(0)
	}
	if next.Cmp(counter.last) < 0 {
		next.Set(counter.last)
	}
	k := t.keys[0]
	for _, f := range src.fresh {
		set := Skip{Number: f.number, Reason: counter.why}
		switch {
		case set.Reason != "":
		case f.there != "":
			set.Reason = "the table was given a row of the same values after the export, " + f.there + ", so this one may be there already: enter a key to add it all the same"
		default:
			for i, v := range f.values {
				c := t.column(i)
				switch {
				case set.Reason != "":
				case !c.pair.holds(v, a):
					set.Column, set.Value, set.Reason = c.Target.Name, t.value(c.Source, v), "it is not "+names[c.Target.Type.Kind]
				case t.missing(f.values, i, true):
					set.Column, set.Value, set.Reason = c.Target.Name, t.value(c.Source, v), noNull
				}
			}
		}
		if set.Reason != "" {
			if err := aside.skip(set, &row{values: f.values}); err != nil {
				return err
			}
			continue
		}
		next.Add(next, big.NewInt(1))
		f.values[k] = []byte(next.String())
		if m.edits.Numbered++; m.edits.Numbered == 1 {
			m.edits.From = next.String()
		}
		d := &diff{kind: Insert, source: f.values, number: f.number, formulas: f.formulas, fresh: true}
		for i, v := range f.values {
			if t.column(i).pair.rounds(v, a) {
				m.rounded[i]++
			}
		}
		t.told(f.hidden, d, m)
		if err := on(d); err != nil {
			return err
		}
	}
	return nil
}

// byExcel reports a value of a workbook that is not the target's only for what Excel does by itself: it keeps 15 digits
// of a number and milliseconds of a time, and drops the zeros a code begins with.
func (t *Table) byExcel(i int, src, dst []byte) bool {
	c := t.column(i)
	if !c.Source.Excel || src == nil || dst == nil || c.pair.nothing(src) {
		return false
	}
	cell, exact := string(src), string(dst)
	switch c.Target.Type.Kind {
	case engine.KindNumber, engine.KindFloat:
		n, err := strconv.ParseFloat(cell, 64)
		return err == nil && significant(exact) > xlsxfile.ExactDigits && xlsxfile.SameNumber(n, exact)
	case engine.KindText:
		if bytes.Equal(xlsxfile.Unbroken(src), xlsxfile.Unbroken(dst)) || (cell == "true" || cell == "false") && strings.EqualFold(cell, exact) {
			return true
		}
		n, err := strconv.ParseFloat(cell, 64)
		return err == nil && strings.Trim(cell, "0123456789.-E+") == "" && (len(cell) == 1 || cell[0] != '0' || cell[1] == '.') && xlsxfile.SameNumber(n, exact)
	case engine.KindDate, engine.KindTimestamp, engine.KindTime:
		return xlsxfile.SameMoment(cell, exact)
	}
	return false
}

// significant is how many digits a number has between its first and its last that is not zero.
func significant(v string) int {
	v, _, _ = strings.Cut(strings.ToLower(v), "e")
	return len(strings.Trim(strings.NewReplacer(".", "", "-", "", "+", "").Replace(v), "0"))
}

// rounded sets aside a row of a workbook with a number to write whose last digits Excel may have lost: any of a new row's,
// or of the values at places.
func (t *Table) rounded(r *row, places []int) (Skip, bool) {
	for i, v := range r.values {
		c := t.column(i)
		if !c.Source.Excel || places != nil && !slices.Contains(places, i) || c.Target.Type.Kind != engine.KindNumber && c.Target.Type.Kind != engine.KindText {
			continue
		}
		n, err := strconv.ParseFloat(string(v), 64)
		if digits := significant(string(v)); err == nil && (xlsxfile.Rounded(n) && n < 1e21 && digits >= xlsxfile.ExactDigits-1 && digits <= xlsxfile.ExactDigits || c.Target.Type.Kind == engine.KindNumber && xlsxfile.Lost(n, c.Target.Type.Scale)) {
			out := t.aside(r, i, "Excel keeps 15 digits of a number, so its last ones may be lost: format the cell as text and enter it again")
			out.Key = t.isKey(i)
			return out, true
		}
	}
	return Skip{}, false
}
