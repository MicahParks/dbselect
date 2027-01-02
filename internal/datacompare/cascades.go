package datacompare

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/MicahParks/dbselect/internal/engine"
)

// cascadeDepth is how many foreign keys a count of what a delete takes with it follows, one after another.
const cascadeDepth = 6

// Cascade is rows a delete reaches through a foreign key that none of the selected differences names.
type Cascade struct {
	Schema, Table, Constraint string
	// Action is the key's: "cascade", "set null", or "set default".
	Action string
	Rows   uint64
	// More is a chain of keys longer than was followed.
	More bool
}

func (c Cascade) covers(other Cascade) bool {
	return c.Schema == other.Schema && c.Table == other.Table && c.Constraint == other.Constraint && c.Action == other.Action &&
		c.Rows >= other.Rows && (c.More || !other.More)
}

// CascadeError is a sync that kept nothing, since its deletes reach rows no one agreed to.
type CascadeError struct{ Cascades []Cascade }

func (e *CascadeError) Error() string {
	parts := make([]string, len(e.Cascades))
	for i, c := range e.Cascades {
		parts[i] = fmt.Sprintf("%d of %s (%s, on delete %s)", c.Rows, c.Table, c.Constraint, c.Action)
	}
	return "the deletes reach rows that were not selected: " + strings.Join(parts, ", ")
}

func spreads(fk engine.ForeignKey) bool {
	return fk.OnDelete == "cascade" || fk.OnDelete == "set null" || fk.OnDelete == "set default"
}

// reach counts the rows still there that deleting ops takes or changes through a foreign key.
func (s *syncer) reach(ctx context.Context, w *work, ops []*op, keys []engine.ForeignKey) error {
	if len(keys) == 0 {
		return nil
	}
	db, q := s.res.Plan.Target.database(), s.d.Quote
	type step struct {
		fk    engine.ForeignKey
		outer *step
		depth int
	}
	// where is the rows of the step's table, named c and its depth, that reference a row the one before it holds.
	var where func(at *step, st *statement) string
	where = func(at *step, st *statement) string {
		if at == nil {
			return st.whereOf(w, "c0", keysOf(ops, w.targetKey))
		}
		from := w.from
		if at.outer != nil {
			from = q(at.outer.fk.Schema, at.outer.fk.Table)
		}
		eq := make([]string, len(at.fk.Columns))
		for i, c := range at.fk.Columns {
			eq[i] = fmt.Sprintf("c%d.%s %s c%d.%s", at.depth-1, q(at.fk.Referenced[i]), s.d.Op(at.fk.Operator(i), "="), at.depth, q(c))
		}
		return fmt.Sprintf("EXISTS (SELECT 1 FROM %s c%d WHERE %s AND (%s))", from, at.depth-1, strings.Join(eq, " AND "), where(at.outer, st))
	}
	steps := make([]*step, len(keys))
	for i, fk := range keys {
		steps[i] = &step{fk: fk, depth: 1}
	}
	for len(steps) > 0 {
		at := steps[0]
		steps = steps[1:]
		st := &statement{d: s.d}
		count, err := st.done(fmt.Sprintf("SELECT %s(*) FROM %s c%d WHERE %s", s.d.Func("COUNT"), q(at.fk.Schema, at.fk.Table), at.depth, where(at, st)))
		if err != nil {
			return err
		}
		var rows uint64
		err = s.writer.ReadData(ctx, count, []engine.DataColumn{{Type: engine.DataType{Kind: engine.KindNumber}}}, func(row [][]byte) error {
			_, err := fmt.Sscan(string(row[0]), &rows)
			return err
		})
		if err != nil {
			return fmt.Errorf("failed to count the rows of %s a delete reaches: %w", at.fk.Table, err)
		}
		if rows == 0 {
			continue
		}
		more := at.fk.OnDelete == "cascade" && at.depth == cascadeDepth
		s.found(Cascade{Schema: at.fk.Schema, Table: at.fk.Table, Constraint: at.fk.Name, Action: at.fk.OnDelete, Rows: rows, More: more})
		if at.fk.OnDelete != "cascade" || more {
			continue
		}
		next, err := db.Referencing(ctx, at.fk.Schema, at.fk.Table)
		if err != nil {
			return err
		}
		for _, fk := range next {
			if spreads(fk) {
				steps = append(steps, &step{fk: fk, outer: at, depth: at.depth + 1})
			}
		}
	}
	return nil
}

func (s *syncer) found(c Cascade) {
	for i := range s.cascades {
		at := &s.cascades[i]
		if at.Schema == c.Schema && at.Table == c.Table && at.Constraint == c.Constraint && at.Action == c.Action {
			at.Rows, at.More = at.Rows+c.Rows, at.More || c.More
			return
		}
	}
	s.cascades = append(s.cascades, c)
}

// uncovered are the rows reached that no one has agreed to.
func (s *syncer) uncovered(agreed []Cascade) []Cascade {
	return slices.DeleteFunc(slices.Clone(s.cascades), func(c Cascade) bool {
		return slices.ContainsFunc(agreed, func(a Cascade) bool { return a.covers(c) })
	})
}
