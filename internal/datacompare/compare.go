package datacompare

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/MicahParks/dbselect/internal/crash"
	"github.com/MicahParks/dbselect/internal/engine"
)

const (
	// ShownRows is how many rows of a kind a table keeps to show, and shownValue how much of a value.
	ShownRows  = 500
	shownValue = 4 << 10
	// shownBytes bounds what a compare's tables keep to show between them.
	shownBytes = 32 << 20
	// heldIDs is how many differences a compare tells apart: past it, a sync refuses a table that has changed at all.
	heldIDs = 1 << 20
)

// ID is a difference: its kind, and every value of its row on each side. A row changed since is another.
type ID [16]byte

func idOf(d *diff) ID {
	h := sha256.New()
	var length [9]byte
	h.Write([]byte{byte(d.kind)})
	if d.fresh {
		binary.LittleEndian.PutUint64(length[1:], d.number)
		h.Write(length[:])
	}
	for _, row := range [][][]byte{d.source, d.target} {
		for _, v := range row {
			length[0] = 0
			if v != nil {
				length[0] = 1
			}
			binary.LittleEndian.PutUint64(length[1:], uint64(len(v)))
			h.Write(length[:])
			h.Write(v)
		}
	}
	var id ID
	copy(id[:], h.Sum(nil))
	return id
}

// ids are the differences of one kind in a table.
type ids struct {
	count uint64
	// held are they, sorted once the table is compared, unless there were too many: digest is then all that is kept.
	held   []ID
	over   bool
	digest hash.Hash
}

func (s *ids) has(id ID) bool {
	_, ok := slices.BinarySearchFunc(s.held, id, func(a, b ID) int { return bytes.Compare(a[:], b[:]) })
	return ok
}

// Row is a difference as it is shown.
type Row struct {
	ID ID
	// Source and Target hold a value for each column compared, and neither on the side that lacks the row.
	Source, Target []Value
	// Changed are the places of the columns that differ, in an Update.
	Changed []int
	// Number and TargetNumber are the row's places in the files, zero in a database, and Times how many such rows there
	// are, above one where whole rows are compared.
	Number, TargetNumber, Times uint64
	// Formulas are the places of the values that differ which a formula of the file's computes.
	Formulas []int
}

// repeatedRows is how many rows of a repeated key are listed for each side.
const repeatedRows = 20

// Repeat is a key that more than one row of a side has: the first of its rows, and how many there are.
type Repeat struct {
	Source, Target         []RepeatedRow
	SourceRows, TargetRows uint64
}

type RepeatedRow struct {
	Number uint64
	Values []Value
}

// Skip is a file's row that is not compared.
type Skip struct {
	Number uint64
	// Column is the target's column that has no form for the Value; empty where the whole row is at fault.
	Column string
	Value  Value
	Reason string
	// Key is a row no key names: one of the target's may be the same.
	Key bool
}

type Value struct {
	Null bool
	// Absent is a field a file's row does not have, which is no empty one.
	Absent bool
	Text   string
	// Cut is a value longer than what is shown of it.
	Cut bool
	// Default is a value the file leaves out of a new row, which the database's own default fills.
	Default bool
}

// TableResult is one pair compared.
type TableResult struct {
	Table *Table
	// Same is how many rows both sides have alike.
	Same uint64
	// Err says why the pair was not compared to its end: none of its counts is then a table's.
	Err error
	// Rounded counts, for each column compared, the source's values the target's column keeps less of.
	Rounded []uint64
	// Repeated and Skipped count the keys more than one row has and the rows not compared, of which Repeats and Skips
	// are the first, and Unnamed those of them no key names. Only a compare with a file has any.
	Repeated, Skipped, Unnamed uint64
	Repeats                    []Repeat
	Skips                      []Skip
	// Edits is what a workbook's rows are beside what Excel, and the database since the export, did to them.
	Edits Edits

	// unnamed is a compare of whole rows with a database's table.
	unnamed bool

	rekeyed *rekeyed

	found [kinds]ids
	shown [kinds][]Row
	// openings are the files compared as they were open then, nil for a database's table.
	openings [2]any
}

// NoSync says why what was found cannot be written; empty where it can.
func (r *TableResult) NoSync() string {
	switch {
	case r.unnamed:
		return "whole rows were compared, and a sync needs a key that names the row to write"
	case r.Table.Exported != nil && r.Unnamed == 0:
		// The exported rows tell which of the table's each key means, so what is set aside is left alone.
		return ""
	case r.Repeated == 1:
		return "a key repeats, so a sync could write the wrong row: pick a key that is unique"
	case r.Repeated > 0:
		return fmt.Sprintf("%d keys repeat, so a sync could write the wrong row: pick a key that is unique", r.Repeated)
	case r.Unnamed == 1:
		return "a row of the file has no key the table could hold, so a sync could delete the row it means"
	case r.Unnamed > 0:
		return fmt.Sprintf("%d rows of the file have no key the table could hold, so a sync could delete the rows they mean", r.Unnamed)
	}
	return ""
}

// Unproven reports a workbook that does not prove which of the table's rows each of its own is: nothing of it is to be
// written that was not looked at. Its hidden sheet or the column that numbers its rows is gone, or some rows lost their
// numbers, or more than one sheet has the rows.
func (r *TableResult) Unproven() bool {
	of := r.Table.Exported
	return r.Table.Excel() && (of == nil || !of.Marked || len(of.Others) > 0 || r.Edits.Unproven > 0)
}

// Count is how many differences of a kind the table has.
func (r *TableResult) Count(k Kind) uint64 { return r.found[k].count }

// Shown are the first differences of a kind, in the key's order.
func (r *TableResult) Shown(k Kind) []Row { return r.shown[k] }

// Compared are the pairs of columns a Row's values stand for, in their order.
func (t *Table) Compared() []*Column {
	out := make([]*Column, len(t.compared))
	for i := range t.compared {
		out[i] = t.column(i)
	}
	return out
}

// Result is a compare, which a sync takes its rows from.
type Result struct {
	Plan   *Plan
	Tables []*TableResult
	// Moves say why a side's rows may not all be of one moment, or not be every row, a sentence each.
	Moves  []string
	ReadAt time.Time

	held  int
	bytes int
}

// Progress is the rows read of each side, or, of two files, the share of the work that is done.
type Progress struct {
	Source, Target uint64
	Done           float64
}

// hidden says which tables a login may be shown less of than they hold. A row it is not shown is compared as one that is
// not there.
func (p *Plan) hidden() []string {
	var out []string
	for i, side := range []string{"source", "target"} {
		names := map[string][]string{}
		unsure := ""
		var whys []string
		for _, t := range p.Tables {
			of := [2]*engine.DataTable{t.Source, t.Target}[i]
			if of == nil || t.Why != "" {
				continue
			}
			unsure = cmp.Or(unsure, of.Unsure)
			if of.Hidden == "" {
				continue
			}
			if names[of.Hidden] == nil {
				whys = append(whys, of.Hidden)
			}
			names[of.Hidden] = append(names[of.Hidden], of.Name)
		}
		for _, why := range whys {
			out = append(out, fmt.Sprintf("The %s's %s: %s, and a row hidden is compared as one that is not there.", side, strings.Join(names[why], ", "), why))
		}
		if unsure != "" {
			out = append(out, "The "+side+": "+unsure+".")
		}
	}
	return out
}

// Compare compares the plan's tables one after another, each side in one snapshot where its database holds one.
// progress is told how far the table at a place is. A table that cannot be compared says so in
// its result; an error is the whole compare's.
func (p *Plan) Compare(ctx context.Context, progress func(table int, p Progress), done func(table int, r *TableResult) error) (*Result, error) {
	source, target, err := p.readers(ctx, false)
	if err != nil {
		return nil, err
	}
	defer source.Close()
	defer target.Close()
	out := &Result{Plan: p, ReadAt: time.Now(), Tables: make([]*TableResult, len(p.Tables))}
	for _, side := range []struct {
		name   string
		reader engine.DataReader
	}{{"source", source}, {"target", target}} {
		if why := side.reader.Moves(); why != "" {
			out.Moves = append(out.Moves, "The "+side.name+": "+why)
		}
	}
	out.Moves = append(out.Moves, p.hidden()...)
	for i, t := range p.Tables {
		r := &TableResult{Table: t, openings: p.openings(t)}
		out.Tables[i] = r
		if t.Why == "" {
			if p.Target.written() != nil {
				r.Err = out.match(ctx, r, func(done float64) {
					if progress != nil {
						progress(i, Progress{Done: done})
					}
				})
			} else {
				r.Err = out.compare(ctx, r, source, target, func(s, d uint64) {
					if progress != nil {
						progress(i, Progress{Source: s, Target: d})
					}
				})
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
		}
		if done != nil {
			if err := done(i, r); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

// readers opens both sides at once, so their moments are close.
func (p *Plan) readers(ctx context.Context, beside bool) (source, target engine.DataReader, err error) {
	type opened struct {
		reader engine.DataReader
		err    error
	}
	other := make(chan opened, 1)
	crash.Go(func() {
		var o opened
		defer func() { other <- o }()
		defer crash.Caught(&o.err)
		o.reader, o.err = p.Target.DB.DataReader(ctx, beside)
	})
	source, err = p.Source.DB.DataReader(ctx, beside)
	o := <-other
	if err != nil || o.err != nil {
		if err == nil {
			source.Close()
		}
		if o.err == nil {
			o.reader.Close()
		}
		return nil, nil, crash.Rethrown(errors.Join(err, o.err))
	}
	return source, o.reader, nil
}

func (out *Result) compare(ctx context.Context, r *TableResult, source, target engine.DataReader, progress func(source, target uint64)) error {
	for k := range r.found {
		r.found[k].digest = sha256.New()
	}
	aside := &asides{skip: func(s Skip, _ *row) error {
		if r.Skipped++; s.Key {
			r.Unnamed++
		}
		if len(r.Skips) < ShownRows && out.keep(s.Value) {
			r.Skips = append(r.Skips, s)
		}
		return nil
	}, repeat: func(repeat Repeat) error {
		if r.Repeated++; len(r.Repeats) < ShownRows && out.bytes < shownBytes {
			for _, row := range slices.Concat(repeat.Source, repeat.Target) {
				out.keep(row.Values...)
			}
			r.Repeats = append(r.Repeats, repeat)
		}
		return nil
	}}
	on := func(d *diff, times uint64) error {
		id := idOf(d)
		found := &r.found[d.kind]
		found.count += times
		found.digest.Write(id[:])
		switch {
		case found.over:
		case out.held >= heldIDs:
			out.held -= len(found.held)
			found.over, found.held = true, nil
		default:
			found.held = append(found.held, id)
			out.held++
		}
		if len(r.shown[d.kind]) < ShownRows && out.bytes < shownBytes {
			row := r.Table.show(id, d)
			row.Times = times
			out.keep(slices.Concat(row.Source, row.Target)...)
			r.shown[d.kind] = append(r.shown[d.kind], row)
		}
		return nil
	}
	var m merged
	var err error
	shownBefore := out.bytes
	// forget lets go of what was found before the table stopped, which is no part of an answer.
	forget := func() {
		for k := range r.found {
			out.held -= len(r.found[k].held)
			r.found[k], r.shown[k] = ids{digest: sha256.New()}, nil
		}
		out.bytes = shownBefore
		r.Repeated, r.Skipped, r.Unnamed, r.Repeats, r.Skips = 0, 0, 0, nil, nil
	}
	if r.Table.whole {
		r.unnamed = true
		m, err = r.Table.wholeRows(ctx, out.Plan, source, target, progress, aside, on)
	} else {
		keys := r.Table.looseKeys()
		m, err = r.Table.merge(ctx, out.Plan, source, target, progress, aside, func(d *diff) error {
			keys.see(d)
			return on(d, 1)
		})
		if err == nil {
			if r.rekeyed = r.Table.rekeyed(ctx, out.Plan, keys); r.rekeyed != nil {
				forget()
				m, err = r.Table.mergeKeys(ctx, out.Plan, r.rekeyed, source, target, nil, aside, func(d *diff) error { return on(d, 1) })
			}
		}
	}
	if err != nil {
		forget()
		return err
	}
	for k := range r.found {
		slices.SortFunc(r.found[k].held, func(a, b ID) int { return bytes.Compare(a[:], b[:]) })
	}
	r.Same, r.Rounded, r.Edits = m.same, m.rounded, m.edits
	return nil
}

// keep counts the values a compare keeps to show, and is false once it keeps too much.
func (out *Result) keep(values ...Value) bool {
	for _, v := range values {
		out.bytes += len(v.Text) + 32
	}
	return out.bytes < shownBytes
}

func (t *Table) show(id ID, d *diff) Row {
	out := Row{ID: id, Changed: slices.Clone(d.changed), Source: t.values(true, d.source), Target: t.values(false, d.target), Number: d.number, Times: 1, Formulas: slices.Clone(d.formulas)}
	for i := range out.Source {
		out.Source[i].Default = d.kind == Insert && t.leaves(d.source, i)
	}
	return out
}

// values are a row of a side's as they are shown.
func (t *Table) values(source bool, from [][]byte) []Value {
	if from == nil {
		return nil
	}
	out := make([]Value, len(from))
	for i, v := range from {
		c := t.column(i).Target
		if source {
			c = t.column(i).Source
		}
		out[i] = t.value(c, v)
	}
	return out
}

func (*Table) value(c *engine.DataColumn, v []byte) Value {
	if v == nil {
		return Value{Null: true}
	}
	text := showText(c, v, shownValue+1)
	return Value{Text: cut(text, shownValue), Cut: len(text) > shownValue}
}

// showText is a value as the app shows one, bytes as \x and their hex, no longer than it needs to be cut at limit.
func showText(c *engine.DataColumn, v []byte, limit int) string {
	if v == nil {
		return "NULL"
	}
	if c.Type.Kind == engine.KindBytes {
		return `\x` + hex.EncodeToString(v[:min(len(v), limit)])
	}
	if c.Show != nil {
		v = []byte(c.Show(v[:min(len(v), limit+1)]))
	}
	if !utf8.Valid(v) {
		v = []byte(strings.ToValidUTF8(string(v), "\uFFFD"))
	}
	return string(v)
}

// cut is text's first limit bytes, or fewer to end at a whole character.
func cut(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	for limit > 0 && !utf8.RuneStart(text[limit]) {
		limit--
	}
	return text[:limit]
}
