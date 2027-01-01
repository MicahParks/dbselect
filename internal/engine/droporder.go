package engine

import (
	"context"
	"errors"
	"slices"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// dropped orders the tables that steps drop, each before the tables it references: a database refuses to drop a
// table that another still references. Where tables reference each other in a circle, the foreign keys of one go first.
func dropped(ctx context.Context, db DB, schema string, steps []step) ([]step, error) {
	var drops, out []step
	for _, s := range steps {
		if s.change.HasDropTable() {
			drops = append(drops, s)
		} else {
			out = append(out, s)
		}
	}
	if len(drops) < 2 {
		return steps, nil
	}
	keys := make(map[string][]*dbselectv1.Constraint, len(drops))
	for _, s := range drops {
		r, err := relationNow(ctx, db, schema, s.change.GetDropTable())
		if errors.Is(err, ErrRelationNotFound) {
			// The drop says so.
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, c := range r.GetConstraints() {
			if c.GetKind() == dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY && (c.GetReferencedSchema() == "" || c.GetReferencedSchema() == schema) && c.GetReferencedTable() != r.GetName() {
				keys[r.GetName()] = append(keys[r.GetName()], c)
			}
		}
	}
	free := func(s step) bool {
		return !slices.ContainsFunc(drops, func(other step) bool {
			return slices.ContainsFunc(keys[other.change.GetDropTable()], func(c *dbselectv1.Constraint) bool {
				return c.GetReferencedTable() == s.change.GetDropTable()
			})
		})
	}
	for len(drops) > 0 {
		next := slices.IndexFunc(drops, free)
		if next >= 0 {
			delete(keys, drops[next].change.GetDropTable())
			out = append(out, drops[next])
			drops = slices.Delete(drops, next, next+1)
			continue
		}
		// Each table left is referenced by another, so one of those that reference has to let go.
		next = slices.IndexFunc(drops, func(s step) bool { return len(keys[s.change.GetDropTable()]) > 0 })
		table := drops[next].change.GetDropTable()
		for _, c := range keys[table] {
			out = append(out, step{phase: phaseDropForeignKeys, index: drops[next].index, place: drops[next].place, table: table, alter: dropConstraint(c)})
		}
		delete(keys, table)
	}
	return out, nil
}
