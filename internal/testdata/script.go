package testdata

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/MicahParks/dbselect/internal/engine"
)

// scriptRows is how many rows an insert of a script holds.
const scriptRows = 100

// Write writes a recipe's rows as a script, which adds them all or none where it is run. It counts those written.
func Write(ctx context.Context, facts *Facts, recipe Recipe, to io.Writer, progress func(table int, rows uint64)) (uint64, error) {
	d := facts.DB.DataDialect()
	l := &look{d: d, e: facts.DB.Info().Engine, seen: &seen{}, kept: mostKept}
	p, err := facts.reading(ctx, func(ctx context.Context) (engine.DataReader, error) { return facts.DB.DataReader(ctx, false) }, l, recipe)
	if err != nil {
		return 0, err
	}
	if err := p.ready(recipe); err != nil {
		return 0, err
	}
	for _, t := range p.Order {
		for _, c := range t.Columns {
			if c.numbered && t.referenced(c) {
				return 0, &NotReady{Problems: []string{fmt.Sprintf("Other tables point at %s.%s, whose numbers only the database gives, so a script can't name them.", t.Name, c.Name)}}
			}
		}
	}
	s := &script{Writer: bufio.NewWriterSize(to, 64<<10), d: d}
	s.note("Test data for %s, with seed %s and dates up to %s.", facts.Schema, p.recipe.Seed, p.Today)
	if d.Script.Note != "" {
		s.note("%s", d.Script.Note)
	}
	s.statements(d.Script.Begin...)
	if p.deferred {
		s.statements(facts.rules.Defer)
	}
	var rows uint64
	for i, t := range p.Order {
		progress(i, 0)
		if err := s.table(ctx, t, func(n uint64) { progress(i, n) }); err != nil {
			return 0, err
		}
		rows += t.Rows
	}
	for _, l := range p.late {
		if slices.Contains(p.Order, l.from) {
			if err := s.late(ctx, l); err != nil {
				return 0, err
			}
		}
	}
	after := ""
	if mover, ok := facts.DB.(engine.SequenceMover); ok {
		for _, t := range p.Order {
			if columns := t.moved(); len(columns) > 0 {
				text, late := mover.SequenceScript(t.facts.schema, t.Name, columns)
				if late {
					after += "\n" + text
				} else {
					_, _ = s.WriteString("\n" + text)
				}
			}
		}
	}
	s.statements(d.Script.End...)
	_, _ = s.WriteString(after)
	return rows, s.Flush()
}

// script keeps its first error, as a bufio.Writer does, for the flush.
type script struct {
	*bufio.Writer
	d engine.DataDialect
}

func (s *script) note(format string, args ...any) {
	// A line break in a name would end the comment.
	_, _ = s.WriteString("-- " + strings.Join(strings.Fields(fmt.Sprintf(format, args...)), " ") + "\n")
}

func (s *script) statements(list ...string) {
	_, _ = s.WriteString("\n")
	for _, st := range list {
		if st != "" {
			_, _ = s.WriteString(st + ";\n")
		}
	}
}

func (s *script) literal(c *Column, v []byte) (string, error) {
	if v == nil {
		return "NULL", nil
	}
	text, err := s.d.Literal(c.data, v)
	if err != nil {
		return "", fmt.Errorf("%s.%s: %w", c.table.Name, c.Name, err)
	}
	return text, nil
}

func (s *script) table(ctx context.Context, t *Table, progress func(rows uint64)) error {
	columns := t.written()
	rel := t.plan.look.from(t.facts)
	names := make([]string, len(columns))
	per := uint64(scriptRows)
	identity := false
	for i, c := range columns {
		names[i] = s.d.Quote(c.Name)
		identity = identity || c.data.Identity
		if c.data.Alone {
			per = 1
		}
	}
	into := "INSERT INTO " + rel + " (" + strings.Join(names, ", ") + ")"
	if identity {
		into += s.d.Overriding
	}
	if identity = identity && s.d.IdentityInsert != nil; identity {
		s.statements(s.d.IdentityInsert(rel, true))
	}
	b := &batch{}
	for i := uint64(0); i < t.Rows; i += per {
		if err := ctx.Err(); err != nil {
			return err
		}
		count := min(per, t.Rows-i)
		b.make(t, columns, t.base+i, int(count))
		rows := make([][]string, count)
		for n, row := range b.rows {
			rows[n] = make([]string, len(columns))
			for k, v := range row {
				var err error
				if rows[n][k], err = s.literal(columns[k], v); err != nil {
					return err
				}
			}
		}
		if len(rows) > 1 && s.d.InsertRows != nil {
			for n := range rows {
				rows[n][0] = "\n" + rows[n][0]
			}
			s.statements(into + s.d.InsertRows(rows))
		} else {
			tuples := make([]string, len(rows))
			for n, row := range rows {
				tuples[n] = "(" + strings.Join(row, ", ") + ")"
			}
			s.statements(into + " VALUES\n" + strings.Join(tuples, ",\n"))
		}
		progress(i + count)
	}
	if identity {
		s.statements(s.d.IdentityInsert(rel, false))
	}
	return nil
}

func (s *script) late(ctx context.Context, l *link) error {
	return l.each(func(set, key []*Column, values, where [][]byte) error {
		var sets, wheres []string
		for i, c := range set {
			text, err := s.literal(c, values[i])
			if err != nil {
				return err
			}
			sets = append(sets, s.d.Quote(c.Name)+" = "+text)
		}
		for i, c := range key {
			text, err := s.literal(c, where[i])
			if err != nil {
				return err
			}
			if c.data.Match != nil {
				text = c.data.Match(text)
			}
			wheres = append(wheres, s.d.Quote(c.Name)+" "+s.d.Op(c.data.By.Schema, "=")+" "+text)
		}
		s.statements("UPDATE " + l.from.plan.look.from(l.from.facts) + " SET " + strings.Join(sets, ", ") + " WHERE " + strings.Join(wheres, " AND "))
		return ctx.Err()
	})
}
