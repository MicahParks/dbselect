package testdata

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/MicahParks/dbselect/internal/crash"
	"github.com/MicahParks/dbselect/internal/engine"
)

type Stage int

const (
	// StageTrying writes the first rows of every table, and keeps none.
	StageTrying Stage = iota
	StageRows
	// StageKeys sets the keys that go round, once every table has its rows.
	StageKeys
	// StageCommitting can no longer be stopped.
	StageCommitting
)

const (
	triedRows = 100
	batchRows = 1000
	keysBatch = 200
	mostMade  = 8
	stopTime  = 30 * time.Second
)

// Count is one table of a fill.
type Count struct {
	Table         string
	Held, Rows    uint64
	HeldEstimated bool
	Took          time.Duration
}

// NotReady is a plan with a problem.
type NotReady struct{ Problems []string }

func (e *NotReady) Error() string { return strings.Join(e.Problems, "\n") }

// Refused is a fill the database refused, which kept nothing.
type Refused struct {
	Table  string
	Trying bool
	// Row counts the refused row from 1, zero where it is not known, and Values are its own.
	Row    uint64
	Values []Value
	// Unknown is a commit no answer came to.
	Unknown bool
	Err     error
}

type Value struct {
	Column string
	// Text is nil for NULL.
	Text []byte
}

func (e *Refused) Error() string {
	if e.Table == "" {
		return e.Err.Error()
	}
	return e.Table + ": " + e.Err.Error()
}

func (e *Refused) Unwrap() error { return e.Err }

// Watch is told of a fill as it goes. A nil one is told nothing.
type Watch struct {
	// Started gives the tables in the order they are filled.
	Started  func(tables []Count) error
	Progress func(stage Stage, table int, rows uint64)
	// Makers is how many batches are made at once, 0 for as many as the machine does.
	Makers int
}

func (w *Watch) progress(stage Stage, table int, rows uint64) {
	if w.Progress != nil {
		w.Progress(stage, table, rows)
	}
}

// Fill adds a recipe's rows in one transaction, after the first of them were tried in one that is rolled back.
func Fill(ctx context.Context, facts *Facts, recipe Recipe, watch Watch) ([]Count, error) {
	known := &seen{}
	r := &run{facts: facts, recipe: recipe, watch: watch, known: known}
	whole, err := r.plan(ctx)
	if err != nil {
		return nil, err
	}
	counts := make([]Count, len(whole.Order))
	small := true
	for i, t := range whole.Order {
		counts[i] = Count{Table: t.Name, Held: t.Held, HeldEstimated: t.HeldEstimated, Rows: t.Rows}
		small = small && t.Rows <= triedRows
	}
	if watch.Started != nil {
		if err := watch.Started(counts); err != nil {
			return nil, err
		}
	}
	if !small {
		if err := r.try(ctx); err != nil {
			return nil, err
		}
	}
	counts, err = r.fill(ctx)
	var refused *Refused
	if small && ctx.Err() == nil && errors.As(err, &refused) && !refused.Unknown {
		// Its rows are few enough to look for the one refused, as a trial's are: in a transaction that is rolled back.
		r.find(ctx, refused)
	}
	return counts, err
}

type run struct {
	facts  *Facts
	recipe Recipe
	watch  Watch
	known  *seen
}

// begin opens the transaction and plans the rows in it.
func (r *run) begin(ctx context.Context, most uint64) (engine.FillWriter, *Plan, error) {
	w, err := r.facts.DB.FillWriter(ctx)
	if err != nil {
		return nil, nil, err
	}
	l := &look{d: r.facts.DB.DataDialect(), e: r.facts.DB.Info().Engine, seen: r.known, kept: mostKept}
	l.open = func(context.Context) (reader, error) { return w, nil }
	p, err := compile(ctx, r.facts, l, r.recipe, most)
	if err == nil {
		err = p.ready(r.recipe)
	}
	if err == nil && p.deferred {
		_, err = w.ExecData(ctx, []engine.DataStatement{{SQL: r.facts.rules.Defer}})
	}
	if err != nil {
		w.Rollback()
		return nil, nil, err
	}
	return w, p, nil
}

func (r *run) plan(ctx context.Context) (*Plan, error) {
	w, p, err := r.begin(ctx, 0)
	if err != nil {
		return nil, err
	}
	w.Rollback()
	return p, nil
}

// ready reports why a plan cannot be filled.
func (p *Plan) ready(recipe Recipe) error {
	for _, s := range recipe.Tables {
		t := p.table("", s.Table)
		switch {
		case s.LeftOut:
			continue
		case t == nil:
			return planError("%s has no table %q", p.facts.Schema, s.Table)
		case t.Refusal != "":
			return &NotReady{Problems: []string{t.Refusal}}
		}
		for _, c := range s.Columns {
			if t.column(c.Column) == nil {
				return planError("%s has no column %q", s.Table, c.Column)
			}
		}
	}
	if len(p.Order) == 0 {
		return planError("the recipe fills no table")
	}
	if problems := p.Problems(); len(problems) > 0 {
		return &NotReady{Problems: problems}
	}
	return nil
}

// try writes the first rows of every table and rolls them back. A refusal is looked for a row at a time.
func (r *run) try(ctx context.Context) error {
	w, p, err := r.begin(ctx, triedRows)
	if err != nil {
		return err
	}
	err = r.load(ctx, w, p, StageTrying, nil)
	if err == nil && p.deferred && strings.HasPrefix(r.facts.rules.Defer, "SET CONSTRAINTS") {
		if _, bad := w.ExecData(ctx, []engine.DataStatement{{SQL: "SET CONSTRAINTS ALL IMMEDIATE"}}); bad != nil {
			err = &Refused{Err: bad}
		}
	}
	w.Rollback()
	var refused *Refused
	if ctx.Err() != nil || !errors.As(err, &refused) {
		return errors.Join(ctx.Err(), err)
	}
	refused.Trying = true
	r.find(ctx, refused)
	return refused
}

// find says which row the database refused, of a fill of no more than a trial's. It keeps nothing: its transaction is
// rolled back whatever it finds.
func (r *run) find(ctx context.Context, refused *Refused) {
	w, p, err := r.begin(ctx, triedRows)
	if err != nil {
		return
	}
	defer w.Rollback()
	at := slices.IndexFunc(p.Order, func(t *Table) bool { return t.Name == refused.Table })
	if at < 0 {
		return
	}
	before := *p
	before.Order, before.late = p.Order[:at], nil
	if r.load(ctx, w, &before, StageTrying, nil) != nil {
		return
	}
	t := p.Order[at]
	columns := t.written()
	b := &batch{}
	for i := range t.Rows {
		b.make(t, columns, t.base+i, 1)
		err := one(ctx, w, t, columns, b.rows)
		if err == nil {
			continue
		}
		refused.Err, refused.Row = err, i+1
		for k, c := range columns {
			v := Value{Column: c.Name}
			if b.rows[0][k] != nil {
				v.Text = c.shown(b.rows[0][k])
			}
			refused.Values = append(refused.Values, v)
		}
		return
	}
}

func one(ctx context.Context, w engine.FillWriter, t *Table, columns []*Column, rows [][][]byte) error {
	load, err := w.FillTable(ctx, t.facts.schema, t.Name, dataColumns(columns))
	if err != nil {
		return err
	}
	defer load.Stop()
	if err := load.Load(ctx, rows); err != nil {
		return err
	}
	return load.End(ctx)
}

func dataColumns(columns []*Column) []engine.DataColumn {
	out := make([]engine.DataColumn, len(columns))
	for i, c := range columns {
		out[i] = c.data
	}
	return out
}

func (r *run) fill(ctx context.Context) ([]Count, error) {
	w, p, err := r.begin(ctx, 0)
	if err != nil {
		return nil, err
	}
	defer w.Rollback()
	counts := make([]Count, len(p.Order))
	if err := r.load(ctx, w, p, StageRows, counts); err != nil {
		return nil, errors.Join(ctx.Err(), err)
	}
	mover, moves := r.facts.DB.(engine.SequenceMover)
	move := func(ctx context.Context, w engine.DataWriter) error {
		if !moves {
			return nil
		}
		for _, t := range p.Order {
			if columns := t.moved(); len(columns) > 0 {
				if _, err := mover.MoveSequences(ctx, w, t.facts.schema, t.Name, columns); err != nil {
					return fmt.Errorf("failed to move the sequences of %s past its new rows: %w", t.Name, err)
				}
			}
		}
		return nil
	}
	if err := move(ctx, w); err != nil {
		return nil, errors.Join(ctx.Err(), &Refused{Err: err})
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r.watch.progress(StageCommitting, len(p.Order)-1, 0)
	done := context.WithoutCancel(ctx)
	if err := w.Commit(done); err != nil {
		return nil, &Refused{Err: err, Unknown: !refusal(r.facts.DB, err)}
	}
	if err := move(done, nil); err != nil {
		return counts, err
	}
	return counts, nil
}

// refusal reports an answer of the database's, and not a connection that broke.
func refusal(db engine.DB, err error) bool {
	return db.Describe(err) != nil
}

// moved are the columns whose sequences are behind what was written.
func (t *Table) moved() []string {
	var out []string
	for _, c := range t.written() {
		if c.owned {
			out = append(out, c.Name)
		}
	}
	return out
}

// load writes every table of a plan. counts are filled in where they are given.
func (r *run) load(ctx context.Context, w engine.FillWriter, p *Plan, stage Stage, counts []Count) error {
	for i, t := range p.Order {
		began := time.Now()
		r.watch.progress(stage, i, 0)
		if err := t.load(ctx, w, max(r.watch.Makers, 0), func(rows uint64) { r.watch.progress(stage, i, rows) }); err != nil {
			return &Refused{Table: t.Name, Err: err}
		}
		if err := t.readBack(ctx, w); err != nil {
			return &Refused{Table: t.Name, Err: err}
		}
		if counts != nil {
			counts[i] = Count{Table: t.Name, Held: t.Held, HeldEstimated: t.HeldEstimated, Rows: t.Rows, Took: time.Since(began)}
		}
	}
	for _, l := range p.late {
		i := slices.Index(p.Order, l.from)
		if i < 0 {
			continue
		}
		if err := l.set(ctx, w, func(rows uint64) {
			if stage == StageRows {
				r.watch.progress(StageKeys, i, rows)
			}
		}); err != nil {
			return &Refused{Table: l.from.Name, Err: err}
		}
	}
	return nil
}

// batch is some of a table's rows, in memory it keeps for the next.
type batch struct {
	text  []byte
	ends  []int
	cells [][]byte
	rows  [][][]byte
}

func (b *batch) make(t *Table, columns []*Column, from uint64, count int) {
	b.text, b.ends = b.text[:0], b.ends[:0]
	for i := range count {
		for _, c := range columns {
			var ok bool
			start := len(b.text)
			if b.text, ok = c.value(b.text, from+uint64(i)); !ok || c.link != nil && c.link.late {
				b.text = b.text[:start]
				b.ends = append(b.ends, -1)
				continue
			}
			b.ends = append(b.ends, len(b.text))
		}
	}
	if cap(b.cells) < len(b.ends) {
		b.cells = make([][]byte, len(b.ends))
	}
	if cap(b.rows) < count {
		b.rows = make([][][]byte, count)
	}
	b.cells, b.rows = b.cells[:len(b.ends)], b.rows[:count]
	start := 0
	for i, end := range b.ends {
		if b.cells[i] = nil; end < 0 {
			continue
		}
		b.cells[i] = b.text[start:end:end]
		start = end
	}
	for i := range b.rows {
		b.rows[i] = b.cells[i*len(columns) : (i+1)*len(columns)]
	}
}

// load makes a table's rows on several threads, and writes them in their order on this one.
func (t *Table) load(ctx context.Context, w engine.FillWriter, makers int, progress func(rows uint64)) error {
	columns := t.written()
	if len(columns) == 0 {
		return errors.New("it has no column but those the database fills")
	}
	if makers == 0 {
		makers = min(max(runtime.GOMAXPROCS(0)/2, 1), mostMade)
	}
	load, err := w.FillTable(ctx, t.facts.schema, t.Name, dataColumns(columns))
	if err != nil {
		return err
	}
	defer load.Stop()
	g, gctx := crash.WithContext(ctx)
	type job struct {
		from  uint64
		count int
		made  chan *batch
	}
	jobs, queue := make(chan job), make(chan chan *batch, makers)
	spare := make(chan *batch, 2*makers+2)
	g.Go(func() error {
		defer close(jobs)
		defer close(queue)
		for i := uint64(0); i < t.Rows; i += batchRows {
			j := job{from: t.base + i, count: int(min(batchRows, t.Rows-i)), made: make(chan *batch, 1)}
			select {
			case queue <- j.made:
			case <-gctx.Done():
				return gctx.Err()
			}
			select {
			case jobs <- j:
			case <-gctx.Done():
				return gctx.Err()
			}
		}
		return nil
	})
	for range makers {
		g.Go(func() error {
			for j := range jobs {
				var b *batch
				select {
				case b = <-spare:
				default:
					b = &batch{}
				}
				b.make(t, columns, j.from, j.count)
				j.made <- b
			}
			return nil
		})
	}
	var rows uint64
	g.Go(func() error {
		for made := range queue {
			var b *batch
			select {
			case b = <-made:
			case <-gctx.Done():
				return gctx.Err()
			}
			if err := load.Load(ctx, b.rows); err != nil {
				return err
			}
			rows += uint64(len(b.rows))
			progress(rows)
			select {
			case spare <- b:
			default:
			}
		}
		return nil
	})
	if err := g.Wait(); err != nil {
		return err
	}
	return load.End(ctx)
}

// readBack reads the numbers the database gave a table's rows, where a key points at them.
func (t *Table) readBack(ctx context.Context, w engine.FillWriter) error {
	for _, c := range t.Columns {
		if !c.numbered || !t.referenced(c) && !slices.ContainsFunc(t.plan.late, func(l *link) bool { return l.from == t }) {
			continue
		}
		name := t.plan.look.d.Quote(c.Name)
		sql := "SELECT " + render(c.data.Read, name) + " FROM " + t.plan.look.from(t.facts)
		if t.Held > 0 {
			sql += " WHERE " + name + " " + t.plan.look.d.Op(c.data.By.Schema, ">") + " " + string(c.number(nil, c.top))
		}
		sql += " ORDER BY " + name
		if t.Rows > mostKept {
			return fmt.Errorf("the database alone numbers %s, and dbSelect reads back at most %s of its numbers", c.Name, grouped(mostKept))
		}
		numbers := &given{base: t.base, show: c.number}
		err := w.ReadData(ctx, engine.DataStatement{SQL: sql}, []engine.DataColumn{c.data}, func(values [][]byte) error {
			if uint64(len(numbers.values)) >= t.Rows {
				return nil
			}
			n, err := scaled(string(values[0]), c.places)
			numbers.values = append(numbers.values, n)
			return err
		})
		if err != nil {
			return fmt.Errorf("failed to read the numbers of its new rows: %w", err)
		}
		if uint64(len(numbers.values)) < t.Rows {
			return fmt.Errorf("the database gave its new rows a %s no higher than those there, so dbSelect can't tell them apart", c.Name)
		}
		c.source = numbers
	}
	return nil
}

// given are the numbers the database gave a table's rows.
type given struct {
	base   uint64
	values []int64
	show   func(buf []byte, n int64) []byte
}

func (g *given) write(buf []byte, row uint64) ([]byte, bool) {
	return g.show(buf, g.values[row-g.base]), true
}

// each gives every row whose key waited what the key and the row's own are.
func (l *link) each(row func(set, key []*Column, values, where [][]byte) error) error {
	t := l.from
	key := make([]*Column, len(t.facts.data.Key))
	for i, name := range t.facts.data.Key {
		key[i] = t.column(name)
	}
	for i := range t.Rows {
		values, where := make([][]byte, len(l.columns)), make([][]byte, len(key))
		whole := true
		for k, c := range l.columns {
			v, ok := c.value(nil, t.base+i)
			values[k], whole = v, whole && ok
		}
		if !whole {
			continue
		}
		for k, c := range key {
			v, ok := c.value(nil, t.base+i)
			if !ok {
				return fmt.Errorf("%s of a new row is not known", c.Name)
			}
			where[k] = v
		}
		if err := row(l.columns, key, values, where); err != nil {
			return err
		}
	}
	return nil
}

// set writes a key that waited, now that every table has its rows.
func (l *link) set(ctx context.Context, w engine.FillWriter, progress func(rows uint64)) error {
	d := l.from.plan.look.d
	rel := l.from.plan.look.from(l.from.facts)
	var stmts []engine.DataStatement
	var rows uint64
	send := func() error {
		if len(stmts) == 0 {
			return nil
		}
		_, err := w.ExecData(ctx, stmts)
		rows += uint64(len(stmts))
		stmts = stmts[:0]
		progress(rows)
		return err
	}
	err := l.each(func(set, key []*Column, values, where [][]byte) error {
		var args []any
		equals := func(c *Column, sign string, v []byte, with func(string) string) (string, error) {
			var arg any = string(v)
			switch {
			case c.data.Arg != nil:
				var err error
				if arg, err = c.data.Arg(v); err != nil {
					return "", err
				}
			case c.data.Type.Kind == engine.KindBytes:
				arg = v
			}
			args = append(args, arg)
			return d.Quote(c.Name) + " " + sign + " " + render(with, d.Param(len(args))), nil
		}
		sets, wheres := make([]string, len(set)), make([]string, len(key))
		for i, c := range set {
			var err error
			if sets[i], err = equals(c, "=", values[i], c.data.Write); err != nil {
				return err
			}
		}
		for i, c := range key {
			with := c.data.Match
			if with == nil {
				with = c.data.Write
			}
			var err error
			if wheres[i], err = equals(c, d.Op(c.data.By.Schema, "="), where[i], with); err != nil {
				return err
			}
		}
		stmts = append(stmts, engine.DataStatement{SQL: "UPDATE " + rel + " SET " + strings.Join(sets, ", ") + " WHERE " + strings.Join(wheres, " AND "), Args: args})
		if len(stmts) == keysBatch {
			return send()
		}
		return nil
	})
	if err != nil {
		return err
	}
	return send()
}
