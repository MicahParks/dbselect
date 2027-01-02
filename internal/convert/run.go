package convert

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/crash"
	"github.com/MicahParks/dbselect/internal/engine"
)

const (
	// batchRows and batchBytes bound the rows read ahead in one batch, and ahead how many batches are.
	batchRows  = 1000
	batchBytes = 1 << 20
	ahead      = 3
	// settling is how long a change to the target's tables may take once the run was cancelled: it is waited for, so
	// what was made is known.
	settling = time.Minute
)

// Stage is what a run does with a table.
type Stage int

const (
	StageCreate Stage = iota
	StageRows
	// StageKeys makes the unique keys, the indexes, and the checks, and moves the identity past its highest number.
	StageKeys
	// StageReferences makes the foreign keys, once every table has its rows.
	StageReferences
)

// Progress is told as a run goes: the table at a place, what is done with it, and how many of its rows are written.
type Progress func(table int, stage Stage, rows uint64)

// Made is what a run made of one table.
type Made struct {
	Table *Table
	// Created is a table of the run's that is in the target.
	Created bool
	// Rows is how many were written. The proof counts them again.
	Rows uint64
	// Skipped is how many rows were left out as was chosen, and Changed how many values were changed so, by column
	// and issue.
	Skipped uint64
	Changed []Changed
	// Objects are the keys, the indexes, and the checks made.
	Objects []Object
	// Left are those the target refused, and why.
	Left []Left
	// Next is the next number the identity gives, where it was moved.
	Next string
	// Err says why the table is not there, or why it could not be dropped.
	Err  error
	Took time.Duration
}

type Changed struct {
	Column string
	Issue  Issue
	Choice Choice
	Values uint64
}

// Outcome is what a run made.
type Outcome struct {
	Plan *Plan
	// Tables are a Made for each table of the plan, nil for one the run did not come to.
	Tables []*Made
	// Moves says why the source's rows may not all be of one moment; empty where they are.
	Moves string
	// Err is what ended the run before its end, a cancel among them.
	Err   error
	Began time.Time
	Took  time.Duration
}

// Ready says why the plan cannot be run yet; empty where it can.
func (p *Plan) Ready() string {
	bad := 0
	for _, t := range p.Tables {
		if len(t.Problems) > 0 {
			bad++
		}
	}
	switch {
	case len(p.Tables) == 0:
		return "there is no table to convert"
	case bad == 1:
		return "1 table cannot be made as it is planned"
	case bad > 1:
		return fmt.Sprintf("%d tables cannot be made as they are planned", bad)
	}
	return ""
}

// Run makes the plan's tables and copies their rows, a table after those it references. A table that fails is
// dropped again, and the next is tried; a cancel drops the one it finds unfinished. No table the run did not make is
// touched.
func (p *Plan) Run(ctx context.Context, progress Progress, done func(table int, m *Made) error) (*Outcome, error) {
	if why := p.Ready(); why != "" {
		return nil, planError("%s", why)
	}
	out := &Outcome{Plan: p, Tables: make([]*Made, len(p.Tables)), Began: time.Now()}
	defer func() { out.Took = time.Since(out.Began) }()
	defer func() { out.linked(ctx) }()
	reader, err := p.Source.DB.DataReader(ctx, false)
	if err != nil {
		return nil, fmt.Errorf("failed to read the source: %w", err)
	}
	defer func() { reader.Close() }()
	out.Moves = reader.Moves()

	for _, place := range p.order() {
		t := p.Tables[place]
		began := time.Now()
		m := &Made{Table: t}
		out.Tables[place] = m
		made, err := out.without(t, m)
		if m.Err = err; err == nil {
			m.Err = p.make(ctx, reader, made, m, func(stage Stage, rows uint64) { progress(place, stage, rows) })
		}
		if m.Err != nil && m.Created {
			if err := p.drop(context.WithoutCancel(ctx), t.Target); err != nil {
				m.Err = errors.Join(m.Err, fmt.Errorf("%s was made and could not be dropped again: %w", t.Target, err))
			} else {
				m.Created = false
			}
		}
		if m.Err != nil && ctx.Err() == nil {
			// A read refused may end the transaction it ran in, and so may the moment it held.
			again, err := p.Source.DB.DataReader(ctx, false)
			if err != nil {
				out.Err = fmt.Errorf("failed to read the source: %w", err)
				return out, nil
			}
			reader.Close()
			if reader = again; out.Moves == "" {
				out.Moves = "A table failed, and those after it were read at a later moment."
			}
		}
		m.Took = time.Since(began)
		if ctx.Err() != nil {
			out.Err = context.Cause(ctx)
			return out, nil
		}
		if done != nil {
			if err := done(place, m); err != nil {
				out.Err = err
				return out, nil
			}
		}
	}
	for place, m := range out.Tables {
		if err := p.references(ctx, out, place, m, progress); err != nil {
			out.Err = err
			return out, nil
		}
	}
	return out, nil
}

// order is the places of the tables, each after those it references.
func (p *Plan) order() []int {
	tables := make([]*engine.DataTable, len(p.Tables))
	for i, t := range p.Tables {
		tables[i] = &t.data
	}
	return engine.KeyOrder(tables)
}

// make makes a table with its rows and all that is its own.
func (p *Plan) make(ctx context.Context, reader engine.DataReader, t *Table, m *Made, progress func(stage Stage, rows uint64)) (err error) {
	// A table half made is dropped, whatever ended it.
	defer crash.Reported(&err)
	progress(StageCreate, 0)
	if err := ctx.Err(); err != nil {
		return context.Cause(ctx)
	}
	// Waited for whatever becomes of the run, so a table is known to be there or not.
	sctx, stop := context.WithTimeout(context.WithoutCancel(ctx), settling)
	defer stop()
	_, err = p.Target.DB.ApplyDDL(sctx, t.Create[:1])
	if err != nil && t.bare.SQL != "" && !errors.Is(err, engine.ErrCommitUnheard) {
		if _, again := p.Target.DB.ApplyDDL(sctx, []engine.Statement{t.bare}); again == nil {
			for _, c := range t.copied() {
				if c.unread {
					m.Left = append(m.Left, Left{Kind: "default", Name: c.Source, Table: t.Source, Why: title(p.Target.DB) + " refused it", Err: err, Source: c.Default})
				}
			}
			err = nil
		}
	}
	if err != nil {
		return fmt.Errorf("failed to make %s: %w", t.Target, err)
	}
	m.Created = true
	for _, st := range t.Create[1:] {
		if _, err := p.Target.DB.ApplyDDL(sctx, []engine.Statement{st}); err != nil {
			m.Left = append(m.Left, Left{Kind: "comment", Name: t.Source, Table: t.Source, Why: p.why(err), Err: err, Source: st.SQL})
		}
	}
	if err := p.fill(ctx, reader, t, m, func(rows uint64) { progress(StageRows, rows) }); err != nil {
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		return err
	}
	progress(StageKeys, m.Rows)
	for _, o := range t.Objects {
		if o.references != "" {
			continue
		}
		if err := p.object(ctx, t, m, o); err != nil {
			return err
		}
	}
	return p.number(ctx, t, m)
}

// why is what became of a statement that the target failed.
func (p *Plan) why(err error) string {
	if errors.Is(err, engine.ErrCommitUnheard) {
		return title(p.Target.DB) + " did not answer, so it may be there"
	}
	return title(p.Target.DB) + " refused it"
}

// object makes a key, an index, or a check. One the target refuses is left behind.
func (p *Plan) object(ctx context.Context, t *Table, m *Made, o Object) error {
	if _, err := p.Target.DB.ApplyDDL(ctx, []engine.Statement{o.SQL}); err != nil {
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		m.Left = append(m.Left, Left{Kind: o.Kind, Name: o.Name, Table: t.Source, Why: p.why(err), Err: err, Source: o.SQL.SQL})
		return nil
	}
	m.Objects = append(m.Objects, o)
	return nil
}

// references makes a table's foreign keys to the tables that are there.
func (p *Plan) references(ctx context.Context, out *Outcome, place int, m *Made, progress Progress) error {
	if m == nil || !m.Created {
		return nil
	}
	told := false
	for _, o := range m.Table.Objects {
		if o.references == "" {
			continue
		}
		if !told {
			progress(place, StageReferences, m.Rows)
			told = true
		}
		if to := slices.IndexFunc(p.Tables, func(t *Table) bool { return t.Target == o.references }); out.Tables[to] == nil || !out.Tables[to].Created {
			m.Left = append(m.Left, Left{Kind: o.Kind, Name: o.Name, Table: m.Table.Source, Why: "the table it references, " + o.references + ", was not made", Source: o.SQL.SQL})
			continue
		}
		if err := p.object(ctx, m.Table, m, o); err != nil {
			// The target may have made it all the same.
			made, rerr := p.has(context.WithoutCancel(ctx), m.Table, o.Name)
			if rerr == nil && made {
				m.Objects = append(m.Objects, o)
			}
			return err
		}
	}
	return nil
}

func (p *Plan) has(ctx context.Context, t *Table, constraint string) (bool, error) {
	ctx, stop := context.WithTimeout(ctx, settling)
	defer stop()
	r, err := p.Target.DB.Relation(ctx, p.Target.Schema, t.Target)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(r.GetConstraints(), func(c *dbselectv1.Constraint) bool { return c.GetName() == constraint }), nil
}

// number moves the identity past the highest number copied, and holds it to the SQLite keys that were declared with
// the table.
func (p *Plan) number(ctx context.Context, t *Table, m *Made) error {
	var names []string
	for _, c := range t.copied() {
		if c.Identity {
			names = append(names, c.Target)
		}
	}
	mover, ok := p.Target.DB.(engine.SequenceMover)
	if len(names) == 0 || !ok {
		return nil
	}
	w, err := p.Target.DB.DataWriter(ctx)
	if err != nil {
		return fmt.Errorf("failed to number %s on from its highest: %w", t.Target, err)
	}
	defer w.Rollback()
	moved, err := mover.MoveSequences(ctx, w, p.Target.Schema, t.Target, names)
	if err == nil {
		if err = w.Commit(ctx); err == nil && len(moved) == 0 {
			moved, err = mover.MoveSequences(ctx, nil, p.Target.Schema, t.Target, names)
		}
	}
	if err != nil {
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		return fmt.Errorf("failed to number %s on from its highest: %w", t.Target, err)
	}
	if len(moved) > 0 {
		m.Next = moved[0].Next
	}
	return nil
}

// rows is a batch read ahead, its values in one run of bytes.
type rows struct {
	values [][][]byte
	buf    []byte
	bytes  int
}

func (r *rows) reset() {
	r.values, r.buf, r.bytes = r.values[:0], r.buf[:0], 0
}

func (r *rows) add(values [][]byte) {
	n := len(r.values)
	if n < cap(r.values) {
		r.values = r.values[:n+1]
	} else {
		r.values = append(r.values, nil)
	}
	row := r.values[n]
	if cap(row) < len(values) {
		row = make([][]byte, len(values))
	}
	row = row[:len(values)]
	for i, v := range values {
		if v == nil {
			row[i] = nil
			continue
		}
		r.bytes += len(v)
		// A slice of no buffer is nil, which an empty value is not.
		if r.buf == nil || len(r.buf)+len(v) > cap(r.buf) {
			if len(v) > batchBytes/4 {
				row[i] = append(make([]byte, 0, len(v)), v...)
				continue
			}
			r.buf = make([]byte, 0, batchBytes)
		}
		start := len(r.buf)
		r.buf = append(r.buf, v...)
		row[i] = r.buf[start:len(r.buf):len(r.buf)]
	}
	r.values[n] = row
}

// fill copies the table's rows. One batch is read as another is written, and a few wait between.
func (p *Plan) fill(ctx context.Context, reader engine.DataReader, t *Table, m *Made, progress func(rows uint64)) error {
	columns := t.copied()
	to := make([]engine.DataColumn, len(columns))
	for i, c := range columns {
		to[i] = c.to
		to[i].Name, to[i].Identity = c.Target, c.Identity
	}
	load, err := p.Target.DB.BulkLoad(ctx, p.Target.Schema, t.Target, to)
	if err != nil {
		return fmt.Errorf("failed to write %s: %w", t.Target, err)
	}
	defer load.Rollback()

	rctx, stop := context.WithCancel(ctx)
	defer stop()
	batches, free := make(chan *rows, ahead), make(chan *rows, ahead+2)
	ended := make(chan error, 1)
	changed := make([][issues]uint64, len(columns))
	skipped := uint64(0)
	st, read := p.selects(t, columns)
	crash.Go(func() {
		defer close(batches)
		var err error
		defer func() { ended <- err }()
		defer crash.Reported(&err)
		b := &rows{}
		send := func() error {
			select {
			case batches <- b:
				return nil
			case <-rctx.Done():
				return rctx.Err()
			}
		}
		out, found := make([][]byte, len(columns)), make([]Issue, len(columns))
		err = reader.ReadData(rctx, st, read, func(values [][]byte) error {
			for i, c := range columns {
				var keep bool
				var err error
				if out[i], found[i], keep, err = c.give(p, values[i]); err != nil {
					return err
				}
				if !keep {
					skipped++
					return nil
				}
			}
			for i, issue := range found {
				if issue != IssueNone {
					changed[i][issue]++
				}
			}
			b.add(out)
			if len(b.values) < batchRows && b.bytes < batchBytes {
				return nil
			}
			if err := send(); err != nil {
				return err
			}
			select {
			case b = <-free:
				b.reset()
			default:
				b = &rows{}
			}
			return nil
		})
		if err == nil && len(b.values) > 0 {
			err = send()
		}
	})
	var failed error
	for b := range batches {
		if failed != nil {
			continue
		}
		if err := load.Load(ctx, b.values); err != nil {
			failed = fmt.Errorf("failed to write %s: %w", t.Target, err)
			stop()
			continue
		}
		m.Rows += uint64(len(b.values))
		progress(m.Rows)
		select {
		case free <- b:
		default:
		}
	}
	if err := <-ended; failed == nil && err != nil {
		failed = fmt.Errorf("failed to read %s: %w", t.Source, err)
	}
	if failed != nil {
		return failed
	}
	if err := load.Commit(ctx); err != nil {
		return fmt.Errorf("failed to write %s: %w", t.Target, err)
	}
	m.Skipped = skipped
	for i, c := range columns {
		for issue, n := range changed[i] {
			if n > 0 {
				m.Changed = append(m.Changed, Changed{Column: c.Source, Issue: Issue(issue), Choice: c.Choices[Issue(issue)], Values: n})
			}
		}
	}
	return nil
}

func (p *Plan) drop(ctx context.Context, name string) error {
	ctx, stop := context.WithTimeout(ctx, settling)
	defer stop()
	stmts, err := p.Target.DB.PlanDrop(p.Target.Schema, name)
	if err != nil {
		return err
	}
	_, err = p.Target.DB.ApplyDDL(ctx, stmts)
	return err
}

// Drop drops tables the run made, by their places, and no other: a table that is no longer as the run made it is
// refused.
func (o *Outcome) Drop(ctx context.Context, places []int) error {
	p := o.Plan
	var chosen []*Made
	for _, place := range p.order() {
		if !slices.Contains(places, place) {
			continue
		}
		m := o.Tables[place]
		if m == nil || !m.Created {
			return planError("the run made no table %s", p.Tables[place].Target)
		}
		chosen = append(chosen, m)
	}
	for _, m := range chosen {
		r, err := p.Target.DB.Relation(ctx, p.Target.Schema, m.Table.Target)
		if err != nil {
			return fmt.Errorf("failed to look at %s: %w", m.Table.Target, err)
		}
		var made, there []string
		for _, c := range m.Table.copied() {
			made = append(made, c.Target)
		}
		for _, c := range r.GetColumns() {
			there = append(there, c.GetName())
		}
		if !slices.Equal(made, there) {
			return planError("%s has other columns than the run made it with: drop it by hand", m.Table.Target)
		}
	}
	// The keys between them go first, since two tables may reference each other.
	for _, m := range chosen {
		if p.made.Inline {
			break
		}
		kept := m.Objects[:0:0]
		for _, object := range m.Objects {
			if object.references == "" {
				kept = append(kept, object)
				continue
			}
			stmts, err := p.Target.DB.PlanAlter(ctx, p.Target.Schema, m.Table.Target,
				[]*dbselectv1.TableChange{dbselectv1.TableChange_builder{DropConstraint: dbselectv1.DropConstraint_builder{Name: new(object.Name)}.Build()}.Build()})
			if err == nil {
				_, err = p.Target.DB.ApplyDDL(ctx, stmts)
			}
			if err != nil {
				return fmt.Errorf("failed to drop %s of %s: %w", object.Name, m.Table.Target, err)
			}
		}
		m.Objects = kept
	}
	for _, m := range slices.Backward(chosen) {
		if err := p.drop(ctx, m.Table.Target); err != nil {
			return fmt.Errorf("failed to drop %s: %w", m.Table.Target, err)
		}
		m.Created = false
	}
	return nil
}

// DropScript is the statements Drop runs, but for the foreign keys between the tables.
func (o *Outcome) DropScript(places []int) string {
	var out []string
	for _, place := range places {
		if stmts, err := o.Plan.Target.DB.PlanDrop(o.Plan.Target.Schema, o.Plan.Tables[place].Target); err == nil {
			for _, st := range stmts {
				out = append(out, st.SQL)
			}
		}
	}
	return strings.Join(out, ";\n")
}

// Script is the statements the run would make, in their order, with its rows as a comment.
func (p *Plan) Script() string {
	var b strings.Builder
	write := func(st engine.Statement) {
		sql := strings.TrimSpace(st.SQL)
		if b.WriteString(sql); !strings.HasSuffix(sql, ";") {
			b.WriteString(";")
		}
		b.WriteString("\n")
	}
	order := p.order()
	for _, place := range order {
		t := p.Tables[place]
		for _, why := range t.Problems {
			b.WriteString("-- " + strings.ReplaceAll(why, "\n", " ") + "\n")
		}
		if len(t.Create) == 0 {
			continue
		}
		for _, st := range t.Create {
			write(st)
		}
		b.WriteString("\n-- The rows of " + strings.ReplaceAll(t.Source, "\n", " ") + "\n\n")
		for _, o := range t.Objects {
			if o.references == "" {
				write(o.SQL)
			}
		}
		b.WriteString("\n")
	}
	for _, place := range order {
		for _, o := range p.Tables[place].Objects {
			if o.references != "" {
				write(o.SQL)
			}
		}
	}
	return strings.TrimSpace(b.String()) + "\n"
}
