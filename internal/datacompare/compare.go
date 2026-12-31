package datacompare

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"hash"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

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
}

type Value struct {
	Null bool
	Text string
	// Cut is a value longer than what is shown of it.
	Cut bool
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

	found [kinds]ids
	shown [kinds][]Row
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
	// Moves say why a side's rows may not all be of one moment, a sentence each.
	Moves  []string
	ReadAt time.Time

	held  int
	bytes int
}

// Compare compares the plan's tables one after another, each side in one snapshot where its database holds one.
// progress is told how many rows of the table at a place have been read. A table that cannot be compared says so in
// its result; an error is the whole compare's.
func (p *Plan) Compare(ctx context.Context, progress func(table int, source, target uint64), done func(table int, r *TableResult) error) (*Result, error) {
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
	for i, t := range p.Tables {
		r := &TableResult{Table: t}
		out.Tables[i] = r
		if t.Why == "" {
			r.Err = out.compare(ctx, r, source, target, func(s, d uint64) {
				if progress != nil {
					progress(i, s, d)
				}
			})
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
	go func() {
		r, err := p.Target.DB.DataReader(ctx, beside)
		other <- opened{r, err}
	}()
	source, err = p.Source.DB.DataReader(ctx, beside)
	o := <-other
	if err != nil || o.err != nil {
		if err == nil {
			source.Close()
		}
		if o.err == nil {
			o.reader.Close()
		}
		return nil, nil, errors.Join(err, o.err)
	}
	return source, o.reader, nil
}

func (out *Result) compare(ctx context.Context, r *TableResult, source, target engine.DataReader, progress func(source, target uint64)) error {
	for k := range r.found {
		r.found[k].digest = sha256.New()
	}
	m, err := r.Table.merge(ctx, out.Plan, source, target, progress, func(d *diff) error {
		id := idOf(d)
		found := &r.found[d.kind]
		found.count++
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
			for _, values := range [][]Value{row.Source, row.Target} {
				for _, v := range values {
					out.bytes += len(v.Text) + 32
				}
			}
			r.shown[d.kind] = append(r.shown[d.kind], row)
		}
		return nil
	})
	if err != nil {
		// What was found before the table stopped is no part of an answer.
		for k := range r.found {
			out.held -= len(r.found[k].held)
			r.found[k], r.shown[k] = ids{}, nil
		}
		return err
	}
	for k := range r.found {
		slices.SortFunc(r.found[k].held, func(a, b ID) int { return bytes.Compare(a[:], b[:]) })
	}
	r.Same, r.Rounded = m.same, m.rounded
	return nil
}

func (t *Table) show(id ID, d *diff) Row {
	row := Row{ID: id, Changed: slices.Clone(d.changed)}
	values := func(from [][]byte, column func(*Column) *engine.DataColumn) []Value {
		if from == nil {
			return nil
		}
		out := make([]Value, len(from))
		for i, v := range from {
			if v == nil {
				out[i].Null = true
				continue
			}
			text := showText(column(t.column(i)), v, shownValue+1)
			out[i] = Value{Text: cut(text, shownValue), Cut: len(text) > shownValue}
		}
		return out
	}
	row.Source = values(d.source, func(c *Column) *engine.DataColumn { return c.Source })
	row.Target = values(d.target, func(c *Column) *engine.DataColumn { return c.Target })
	return row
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
