package convert

import (
	"context"
	"fmt"
	"slices"

	"github.com/MicahParks/dbselect/internal/engine"
)

const unmade = "the run ended first"

// inlineKey is a foreign key in the statement that makes the table, for an engine that adds none later.
type inlineKey struct{ name, references string }

// failed reports a table that was tried and is not there. One not reached yet may still come.
func (o *Outcome) failed(target string) bool {
	i := slices.IndexFunc(o.Plan.Tables, func(t *Table) bool { return t.Target == target })
	return i >= 0 && o.Tables[i] != nil && !o.Tables[i].Created
}

func (o *Outcome) there(target string) bool {
	i := slices.IndexFunc(o.Plan.Tables, func(t *Table) bool { return t.Target == target })
	return i >= 0 && o.Tables[i] != nil && o.Tables[i].Created
}

// without is the table less the keys in its statement to tables that failed before it: SQLite refuses each row of a
// table with such a key. It is the table itself where there are none.
func (o *Outcome) without(t *Table, m *Made) (*Table, error) {
	gone := func(key inlineKey) bool { return key.references != t.Target && o.failed(key.references) }
	if !slices.ContainsFunc(t.links, gone) {
		return t, nil
	}
	out := *t
	out.links = nil
	for _, key := range t.links {
		if gone(key) {
			m.Left = append(m.Left, Left{Kind: "foreign key", Name: key.name, Table: t.Source, Why: "the table it references, " + key.references + ", was not made"})
			continue
		}
		out.links = append(out.links, key)
	}
	create, bare, err := t.remake(out.links)
	if err != nil {
		return nil, fmt.Errorf("failed to write %s without its key: %w", t.Target, err)
	}
	out.Create, out.bare = append([]engine.Statement{create}, t.Create[1:]...), bare
	return &out, nil
}

// linked says which foreign keys the tables made do not have, and which a row breaks.
func (o *Outcome) linked(ctx context.Context) {
	for _, m := range o.Tables {
		if m == nil || !m.Created {
			continue
		}
		said := func(name string) bool {
			return slices.ContainsFunc(m.Left, func(l Left) bool { return l.Kind == "foreign key" && l.Name == name })
		}
		for _, key := range m.Table.Objects {
			if key.references != "" && !said(key.Name) && !slices.ContainsFunc(m.Objects, func(made Object) bool { return made.references != "" && made.Name == key.Name }) {
				m.Left = append(m.Left, Left{Kind: key.Kind, Name: key.Name, Table: m.Table.Source, Why: unmade, Source: key.SQL.SQL})
			}
		}
		var broken map[string]uint64
		for _, key := range m.Table.links {
			if said(key.name) {
				continue
			}
			left := Left{Kind: "foreign key", Name: key.name, Table: m.Table.Source}
			if !o.there(key.references) {
				left.Why = key.references + ", the table it references, was not made, and " + title(o.Plan.Target.DB) + " takes no new row here until it is"
				m.Left = append(m.Left, left)
				continue
			}
			if broken == nil {
				var err error
				if broken, err = o.Plan.broken(ctx, m.Table.Target); err != nil {
					left.Why, left.Err = "its rows could not be held to it", err
					m.Left = append(m.Left, left)
					break
				}
			}
			if n := broken[key.references]; n > 0 {
				rows := "1 row here has"
				if n > 1 {
					rows = fmt.Sprintf("%d rows here have", n)
				}
				left.Why = fmt.Sprintf("%s none in %s, and %s holds only new rows to the key", rows, key.references, title(o.Plan.Target.DB))
				m.Left = append(m.Left, left)
				delete(broken, key.references)
			}
		}
	}
}

// broken counts a table's rows that break a key of it, by the table the key references.
func (p *Plan) broken(ctx context.Context, table string) (map[string]uint64, error) {
	out := map[string]uint64{}
	if p.made.Orphans == "" {
		return out, nil
	}
	ctx, stop := context.WithTimeout(context.WithoutCancel(ctx), settling)
	defer stop()
	r, err := p.Target.DB.DataReader(ctx, false)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	err = r.ReadData(ctx, engine.DataStatement{SQL: p.made.Orphans, Args: []any{table}}, []engine.DataColumn{{}, {}}, func(row [][]byte) error {
		var n uint64
		_, err := fmt.Sscan(string(row[1]), &n)
		out[string(row[0])] = n
		return err
	})
	return out, err
}
