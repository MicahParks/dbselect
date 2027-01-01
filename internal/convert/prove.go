package convert

import (
	"context"
	"errors"
	"slices"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/datacompare"
	"github.com/MicahParks/dbselect/internal/engine"
)

// Proof is the copy compared with its source, both read again.
type Proof struct {
	// Compare is the compare of the tables with a key, nil where there are none.
	Compare *datacompare.Result
	Tables  []*Proven
}

// Proven is one table of a proof.
type Proven struct {
	Table *Table
	// Result is the compare's, and Whole the table's where no key names its rows.
	Result *datacompare.TableResult
	Whole  *datacompare.Whole
	Err    error
}

// Same reports a table whose every row is there, as the plan has it.
func (p *Proven) Same() bool {
	switch {
	case p.Err != nil:
		return false
	case p.Whole != nil:
		return p.Whole.Same
	}
	return p.Result != nil && p.Result.Count(datacompare.Insert)+p.Result.Count(datacompare.Update)+p.Result.Count(datacompare.Delete) == 0
}

// asCopied is the source as the copy read it, for a compare: the columns converted, each value as its column was given
// it, and no row that was left out.
type asCopied struct {
	engine.DataComparer
	plan *Plan
}

func (s asCopied) DataTable(ctx context.Context, schema, name string) (engine.DataTable, error) {
	t := s.plan.table(schema, name)
	if t == nil {
		return s.DataComparer.DataTable(ctx, schema, name)
	}
	out := t.data
	out.Columns = nil
	for _, c := range t.copied() {
		column := c.from.column
		if !c.to.Tagged {
			column.Exact = nil
			column.As = func(v []byte) ([]byte, bool) {
				given, issue := c.judge(s.plan, v)
				if issue == IssueNone {
					if c.from.text != nil {
						return given, true
					}
					return v, true
				}
				if given, _, keep, err := c.give(s.plan, v); err == nil {
					return given, keep
				}
				// A value that came after the copy: the compare shows it as it is.
				return v, true
			}
			if c.to.Type.Region || typed(c.to.Type) {
				exact := column
				column.Exact = &exact
			}
		} else {
			column.Exact = &c.from.column
		}
		out.Columns = append(out.Columns, column)
	}
	return out, nil
}

// typed is JSON of an engine that keeps types in it which its text does not say.
func typed(t engine.DataType) bool { return t.Kind == engine.KindJSON && t.Own != "" }

// asMade is the target whose every column made is compared, one that no update could set among them.
type asMade struct {
	engine.DataComparer
	plan *Plan
}

func (s asMade) DataTable(ctx context.Context, schema, name string) (engine.DataTable, error) {
	out, err := s.DataComparer.DataTable(ctx, schema, name)
	if i := slices.IndexFunc(s.plan.Tables, func(t *Table) bool { return t.Target == name }); err == nil && i >= 0 {
		made := s.plan.Tables[i].copied()
		for j := range out.Columns {
			c := &out.Columns[j]
			if slices.ContainsFunc(made, func(m *Column) bool { return m.Target == c.Name }) {
				c.Fixed, c.Computed = "", ""
			}
		}
	}
	return out, err
}

// uncompared says why a column converted was not compared; empty where every one was.
func uncompared(t *Table, compared *datacompare.Table) string {
	for _, c := range compared.Columns {
		if c.Why != "" && c.Target != nil && slices.ContainsFunc(t.copied(), func(m *Column) bool { return m.Target == c.Target.Name }) {
			return c.Target.Name + " was not compared: " + c.Why
		}
	}
	return ""
}

// SchemaDiagram lists the tables converted alone, a partition converted by itself among them, which its database's own
// diagram leaves out.
func (s asCopied) SchemaDiagram(context.Context, string) (*dbselectv1.SchemaDiagram, error) {
	tables := make([]*dbselectv1.DiagramTable, len(s.plan.Tables))
	for i, t := range s.plan.Tables {
		tables[i] = dbselectv1.DiagramTable_builder{Name: &t.Source}.Build()
	}
	return dbselectv1.SchemaDiagram_builder{Tables: tables}.Build(), nil
}

// aging bounds the wait for a snapshot to read the tables just made.
const aging = 30 * time.Second

// settle waits until the target reads each table in a snapshot. An error of another kind is left for the compare.
func (p *Plan) settle(ctx context.Context, specs []datacompare.Spec) error {
	if p.made.Young == nil {
		return nil
	}
	ctx, stop := context.WithTimeoutCause(ctx, aging, errAged)
	defer stop()
	for len(specs) > 0 {
		err := p.peek(ctx, specs[0].Target)
		if err == nil || ctx.Err() == nil && !p.made.Young(err) {
			specs = specs[1:]
			continue
		}
		select {
		case <-ctx.Done():
			if cause := context.Cause(ctx); !errors.Is(cause, errAged) {
				return cause
			}
			return nil
		case <-time.After(time.Second / 2):
		}
	}
	return nil
}

// errAged ends the wait, and errPeeked a read at its first row.
var errAged, errPeeked = errors.New("the wait is over"), errors.New("read")

func (p *Plan) peek(ctx context.Context, table string) error {
	r, err := p.Target.DB.DataReader(ctx, false)
	if err != nil {
		return err
	}
	defer r.Close()
	sql := "SELECT 1 FROM " + p.Target.DB.DataDialect().Quote(p.Target.Schema, table)
	err = r.ReadData(ctx, engine.DataStatement{SQL: sql}, []engine.DataColumn{{}}, func([][]byte) error { return errPeeked })
	if errors.Is(err, errPeeked) {
		return nil
	}
	return err
}

// Prove reads the source and the tables a run made, and compares them. progress is told how many rows of a table
// have been read on each side.
func (o *Outcome) Prove(ctx context.Context, progress func(table int, source, target uint64), done func(table int, r *Proven) error) (*Proof, error) {
	p := o.Plan
	out := &Proof{Tables: make([]*Proven, len(p.Tables))}
	var specs []datacompare.Spec
	var places []int
	for i, m := range o.Tables {
		if m == nil || !m.Created {
			continue
		}
		spec := datacompare.Spec{Source: m.Table.Source, Target: m.Table.Target, Key: m.Table.Key, SourceWhere: m.Table.Where}
		for _, c := range m.Table.copied() {
			spec.Columns = append(spec.Columns, datacompare.ColumnPair{Source: c.Source, Target: c.Target})
		}
		specs, places = append(specs, spec), append(places, i)
	}
	if len(specs) == 0 {
		return out, nil
	}
	if err := p.settle(ctx, specs); err != nil {
		return nil, err
	}
	plan, err := datacompare.NewPlan(ctx, datacompare.Side{DB: asCopied{p.Source.DB, p}, Schema: p.Source.Schema},
		datacompare.Side{DB: asMade{p.Target.DB, p}, Schema: p.Target.Schema}, specs, true)
	if err != nil {
		return nil, err
	}
	told := func(i int) func(source, target uint64) {
		return func(source, target uint64) { progress(places[i], source, target) }
	}
	out.Compare, err = plan.Compare(ctx, func(i int, p datacompare.Progress) { told(i)(p.Source, p.Target) }, func(i int, r *datacompare.TableResult) error {
		proven := &Proven{Table: p.Tables[places[i]], Result: r, Err: r.Err}
		out.Tables[places[i]] = proven
		var key *datacompare.KeyError
		if t := plan.Tables[i]; t.NoKey || errors.As(r.Err, &key) {
			proven.Whole, proven.Err = plan.CompareWhole(ctx, i, told(i))
			if ctx.Err() != nil {
				return ctx.Err()
			}
		} else if t.Why != "" {
			proven.Err = planError("%s", t.Why)
		} else if why := uncompared(proven.Table, t); why != "" && r.Err == nil {
			proven.Err = planError("%s", why)
		}
		return done(places[i], proven)
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
