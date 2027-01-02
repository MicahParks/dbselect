package datacompare

import (
	"context"
	"errors"
	"math"
	"slices"
	"strconv"

	"github.com/MicahParks/dbselect/internal/engine"
)

// ErrReopened is a report of files that were opened again since they were compared.
var ErrReopened = errors.New("a file of this compare was opened again since, so its rows may be others: compare again")

// Report compares a pair again as it was compared, one of them a file, and hands on every difference as lines: columns
// is given their names first, and line a value for each. A row that differs is a line for each value that does, and a
// repeated key one for each of its rows. It is how many differences there are now, a repeated key being one.
func (r *Result) Report(ctx context.Context, table int, columns func(names []string) error, line func(values []Value) error) (uint64, error) {
	if table < 0 || table >= len(r.Tables) {
		return 0, selectionError("the compare has no table %d", table)
	}
	of, p := r.Tables[table], r.Plan
	t := of.Table
	switch {
	case p.Source.written() == nil:
		return 0, selectionError("a report is written of a compare with a file")
	case t.Why != "" || of.Err != nil:
		return 0, selectionError("a table that was not compared has no report")
	case p.openings(t) != of.openings:
		return 0, ErrReopened
	}
	out := &reporter{t: t, rekeyed: of.rekeyed, line: line}
	if err := columns(out.columns()); err != nil {
		return 0, err
	}
	read := out.merge
	if p.Target.written() != nil {
		read = out.match
	}
	found, err := read(ctx, p)
	switch {
	case ctx.Err() != nil:
		return 0, ctx.Err()
	case err != nil:
		return 0, err
	case p.openings(t) != of.openings:
		return 0, ErrReopened
	}
	return found, nil
}

type reporter struct {
	t       *Table
	rekeyed *rekeyed
	line    func(values []Value) error
	values  []Value
}

// named are the places of the columns that name a row: every one where whole rows are compared.
func (o *reporter) named() []int {
	if !o.t.whole {
		return o.t.keys
	}
	all := make([]int, len(o.t.compared))
	for i := range all {
		all[i] = i
	}
	return all
}

func (o *reporter) columns() []string {
	out := []string{"difference", "source row", "target row"}
	if o.t.whole {
		out = append(out, "times")
	}
	for _, i := range o.named() {
		out = append(out, o.t.column(i).Target.Name)
	}
	return append(out, "column", "source value", "target value", "reason")
}

// reported is one line: a row by its places in the files, zero where it has none, and by the values of one side.
type reported struct {
	what                  string
	number, target, times uint64
	source                bool
	row                   [][]byte
	column                string
	from, to              Value
	reason                string
}

var nothing = Value{Null: true}

func words(s string) Value { return Value{Null: s == "", Text: s} }

func place(n uint64) Value {
	if n == 0 {
		return nothing
	}
	return Value{Text: strconv.FormatUint(n, 10)}
}

// text is a value of the column at a place as the app shows one, all of it.
func (o *reporter) text(source bool, i int, v []byte) Value {
	if v == nil {
		return nothing
	}
	c := o.t.column(i).Target
	if source {
		c = o.t.column(i).Source
	}
	return Value{Text: showText(c, v, math.MaxInt-1)}
}

func (o *reporter) write(r reported) error {
	o.values = append(o.values[:0], words(r.what), place(r.number), place(r.target))
	if o.t.whole {
		o.values = append(o.values, place(r.times))
	}
	for _, i := range o.named() {
		o.values = append(o.values, o.text(r.source, i, r.row[i]))
	}
	return o.line(append(o.values, words(r.column), r.from, r.to, words(r.reason)))
}

const (
	onlySource = "only in source"
	onlyTarget = "only in target"
	different  = "different"
	repeated   = "repeated key"
	skipped    = "not compared"
)

func (o *reporter) merge(ctx context.Context, p *Plan) (found uint64, err error) {
	source, target, err := p.readers(ctx, false)
	if err != nil {
		return 0, err
	}
	defer source.Close()
	defer target.Close()
	aside := &asides{
		skip: func(s Skip, r *row) error {
			found++
			l := reported{what: skipped, number: s.Number, source: true, row: r.values, column: s.Column, from: nothing, to: nothing, reason: s.Reason}
			for i, v := range r.values {
				if s.Column != "" && o.t.column(i).Target.Name == s.Column {
					l.from = o.text(true, i, v)
				}
			}
			return o.write(l)
		},
		repeat: func(Repeat) error {
			found++
			return nil
		},
		again: func(source bool, r *row) error {
			return o.write(reported{what: repeated, number: r.number(), source: source, row: r.values, from: nothing, to: nothing})
		},
	}
	if o.t.whole {
		_, err = o.t.wholeRows(ctx, p, source, target, nil, aside, func(d *diff, times uint64) error {
			found += times
			if d.kind == Insert {
				return o.write(reported{what: onlySource, number: d.number, times: times, source: true, row: d.source, from: nothing, to: nothing})
			}
			return o.write(reported{what: onlyTarget, times: times, row: d.target, from: nothing, to: nothing})
		})
		return found, err
	}
	_, err = o.t.mergeKeys(ctx, p, o.rekeyed, source, target, nil, aside, func(d *diff) error {
		found++
		l := reported{number: d.number, source: true, row: d.source, from: nothing, to: nothing}
		switch d.kind {
		case Insert:
			l.what = onlySource
		case Delete:
			l.what, l.source, l.row = onlyTarget, false, d.target
		case Update:
			l.what = different
			for _, i := range d.changed {
				l.column, l.from, l.to = o.t.column(i).Target.Name, o.text(true, i, d.source[i]), o.text(false, i, d.target[i])
				if err := o.write(l); err != nil {
					return err
				}
			}
			return nil
		}
		return o.write(l)
	})
	return found, err
}

func (o *reporter) match(ctx context.Context, p *Plan) (uint64, error) {
	how := o.t.how()
	how.Each = func(d engine.WrittenDifference) error {
		l := reported{times: d.Times, from: nothing, to: nothing}
		if d.Other != nil {
			l.target, l.row = d.Other.Number, d.Other.Values
		}
		if d.Own != nil {
			l.number, l.source, l.row = d.Own.Number, true, d.Own.Values
		}
		switch {
		case d.Repeated:
			l.what = repeated
		case d.Other == nil:
			l.what = onlySource
		case d.Own == nil:
			l.what = onlyTarget
		default:
			l.what = different
			for _, i := range d.Changed {
				l.column, l.from, l.to, l.reason = o.t.column(i).Target.Name, o.text(true, i, d.Own.Values[i]), o.text(false, i, d.Other.Values[i]), ""
				if slices.Contains(d.Own.Missing, i) {
					l.reason = "the source's row has no such field"
				} else if slices.Contains(d.Other.Missing, i) {
					l.reason = "the target's row has no such field"
				}
				if err := o.write(l); err != nil {
					return err
				}
			}
			return nil
		}
		return o.write(l)
	}
	found, err := p.Source.written().MatchWritten(ctx, o.t.Source.Name, p.Target.written(), o.t.Target.Name, how, func(float64) {})
	if err != nil {
		return 0, err
	}
	return found.Different + found.OnlyOwn + found.OnlyOther + found.Repeated, nil
}
