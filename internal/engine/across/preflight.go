package across

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"

	zombiezen "zombiezen.com/go/sqlite"
)

// Read is what one scan of a statement asks of a source, and how far it has come.
type Read struct {
	// Source and Table are the connection's name and the table's, and SQL the statement the server is sent, a
	// lookup's keys left out. It is empty for a file's table.
	Source, SourceID string
	Schema, Table    string
	SQL              string
	relation         *relation
	// way is the plan's, whether its rows are fetched by keys or not.
	way string
	// Rows is how many rows come about, all told, and of a table read by keys how many it has. It is negative where no
	// one knows.
	Rows float64
	// ByKeys reads the rows of the values that the tables before it have, a few hundred at a time.
	ByKeys bool
	// Whole reads every row before the statement has its first.
	Whole bool
	// Kept says why the server is not asked for less: a sentence for each condition it is not sent, and for a table that
	// is kept in memory.
	Kept []string

	*counts
}

// counts are how far a read has come.
type counts struct {
	rows, bytes, times atomic.Int64
	ended              atomic.Bool
}

// Progress is how many rows and bytes came, how many times the source was asked, and whether the read has ended.
func (r *Read) Progress() (rows, bytes, times int64, ended bool) {
	return r.rows.Load(), r.bytes.Load(), r.times.Load(), r.ended.Load()
}

// read is a plan's, as it is expected to go.
func (d *reading) read(p *plan) *Read { return d.readBy(p, d.byKeys(p)) }

// readBy is a plan's read by keys, or of every row. Two plans that ask the same of a table have one.
func (d *reading) readBy(p *plan, keys bool) *Read {
	r := d.describe(p, keys)
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, o := range d.reads {
		if o.relation == r.relation && o.SQL == r.SQL && o.ByKeys == r.ByKeys {
			o.Whole = o.Whole || r.Whole
			for _, why := range r.Kept {
				if !slices.Contains(o.Kept, why) {
					o.Kept = append(slices.Clone(o.Kept), why)
				}
			}
			return o
		}
	}
	for i, o := range d.reads {
		if o.way == r.way && o.relation == r.relation && o.times.Load() == 0 {
			// It was expected to go the other way.
			d.reads[i] = r
			return r
		}
	}
	d.reads = append(d.reads, r)
	return r
}

// byKeys reports a plan whose rows its server is first asked for by keys.
func (d *reading) byKeys(p *plan) bool {
	r := p.relation
	if r.file != nil || len(p.on) == 0 || d.byPlace(r) || r.rows >= 0 && r.rows <= d.small || slices.ContainsFunc(p.on, func(c int) bool { return !r.askable(c) }) {
		return false
	}
	return p.served || r.rows < 0 || r.rows > someRows
}

// progress are the reads seen so far, and what the statement's comparisons deserve saying.
func (d *reading) progress() ([]*Read, []string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	reads := make([]*Read, len(d.reads))
	for i, r := range d.reads {
		now := *r
		reads[i] = &now
	}
	return reads, slices.Clone(d.notices)
}

func (d *reading) describe(p *plan, keys bool) *Read {
	r := p.relation
	out := &Read{Source: r.source.Name, SourceID: r.source.ID, Schema: r.schema, Table: r.name, Rows: r.rows, relation: r, ByKeys: keys, counts: &counts{}}
	if r.file == nil {
		q := d.query(p, nil)
		for _, f := range p.later {
			if sign := signs[f.op]; sign != "" && !d.byPlace(r) && r.ranged(f.column) {
				name := r.dialect.Quote(r.columns[f.column].name)
				q.where = append(q.where, func(func(any) string) string { return name + " " + sign + " …" })
			}
		}
		st, _, _ := r.statement(q, true)
		out.SQL, out.way = st.SQL, fmt.Sprint(p.on, st.SQL)
		if keys {
			q.on = p.on
			st, _, _ = r.statement(q, true)
			out.SQL = st.SQL
		}
	}
	out.Whole = (len(p.on) > 0 || p.looped) && !out.ByKeys || d.byPlace(r)
	out.Kept = slices.Clone(p.kept)
	if r.file == nil && !d.byPlace(r) {
		out.Kept = append(out.Kept, p.wider...)
	}
	if out.Whole || keys && !p.served {
		if why := d.whyWhole(p, keys); why != "" {
			out.Kept = append(out.Kept, why)
		}
	}
	if r.rows >= 0 && !out.ByKeys && !d.byPlace(r) {
		out.Rows = p.expected()
	}
	return out
}

// expected is about how many rows one scan reads.
func (p *plan) expected() float64 {
	if len(p.on) > 0 && len(p.where) == 0 {
		return p.relation.rows
	}
	return p.scanned
}

// instruction is one of the program SQLite makes of a statement.
type instruction struct {
	op         string
	p1, p2, p3 int64
	p4         string
}

func program(conn *zombiezen.Conn, sql string) ([]instruction, error) {
	stmt, _, err := conn.PrepareTransient("EXPLAIN " + sql)
	if err != nil {
		return nil, err
	}
	var out []instruction
	for {
		more, err := stmt.Step()
		if err != nil || !more {
			if err2 := stmt.Finalize(); err == nil {
				err = err2
			}
			return out, err
		}
		out = append(out, instruction{op: stmt.ColumnText(1), p1: stmt.ColumnInt64(2), p2: stmt.ColumnInt64(3), p3: stmt.ColumnInt64(4), p4: stmt.ColumnText(5)})
	}
}

// gathering are the instructions of a program that answers only once it has gone through rows: a sort, a group, a
// count.
var gathering = []string{"SorterOpen", "AggStep", "AggStep1", "OpenEphemeral", "OpenAutoindex"}

// looped reports an instruction that a program comes back to for each row of a loop around it.
func looped(code []instruction, at int) bool {
	for end := at + 1; end < len(code); end++ {
		i := code[end]
		if !strings.HasSuffix(i.op, "Next") && i.op != "Prev" || i.p2 < 1 || i.p2 > int64(at) {
			continue
		}
		once := false
		for o := i.p2; o < int64(at); o++ {
			// A subquery that is the same for every row is run for the first alone.
			once = once || code[o].op == "Once" && code[o].p2 > int64(at)
		}
		if !once {
			return true
		}
	}
	return false
}

// preflight reads in a statement's program what it will ask of each source, in the order it asks. everything is a
// statement whose every row is wanted, which one with a LIMIT of its own may have without reading them all.
func (d *reading) preflight(ctx context.Context, conn *zombiezen.Conn, sql string, everything bool) error {
	d.Begin(ctx)
	code, err := program(conn, sql)
	if err != nil {
		return err
	}
	everything = everything && !slices.ContainsFunc(code, func(i instruction) bool { return i.op == "DecrJumpZero" })
	var plans []*plan
	of := map[int64][]*plan{}
	for _, i := range code {
		if slices.Contains(gathering, i.op) {
			everything = true
		}
		number, ok := strings.CutPrefix(i.p4, planPrefix)
		if i.op != "VFilter" || !ok {
			continue
		}
		id, err := strconv.Atoi(number)
		if err != nil || id >= len(d.plans) {
			continue
		}
		p := d.plans[id]
		if of[i.p1] = append(of[i.p1], p); !slices.Contains(plans, p) {
			plans = append(plans, p)
		}
	}
	numbered := map[*relation][]int{}
	for _, i := range code {
		if i.op == "Rowid" || i.op == "IdxRowid" || i.op == "DeferredSeek" || i.op == "VColumn" && i.p2 < 0 {
			for _, p := range of[i.p1] {
				numbered[p.relation] = nil
			}
		}
	}
	for r := range numbered {
		var used []int
		for _, p := range plans {
			if p.relation == r {
				used = append(append(used, p.used...), p.on...)
			}
		}
		slices.Sort(used)
		d.number(r, slices.Compact(used))
	}
	for at, i := range code {
		if id, err := strconv.Atoi(strings.TrimPrefix(i.p4, planPrefix)); i.op == "VFilter" && err == nil && id < len(d.plans) && looped(code, at) {
			d.plans[id].looped = true
		}
	}
	var large *LargeRead
	for _, p := range plans {
		read := d.read(p)
		if r := p.relation; large == nil && !r.local() && !d.confirmed && (everything || read.Whole || read.ByKeys) && (!read.ByKeys || !p.served) && read.Rows > float64(d.unasked) {
			large = &LargeRead{Label: r.label, Rows: math.Round(read.Rows), FilterBy: r.filterBy()}
		}
	}
	if large != nil {
		large.Reads, _ = d.progress()
		return large
	}
	return nil
}
