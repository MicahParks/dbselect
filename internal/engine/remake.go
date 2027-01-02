package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

var (
	// ErrViewsChanged is a change that would drop and make again other views than the ones it was asked to, or the
	// same ones altered since.
	ErrViewsChanged = errors.New("the views in the way of this change are no longer as they were listed, so nothing was changed")
	// ErrViewNotWhole is a view that was made again without all it had.
	ErrViewNotWhole = errors.New("a view made again is not as it was, so nothing was changed")
)

// CannotRemake refuses a view for the reason BlockingView.by_hand gives.
func CannotRemake(schema, name, reason string) error {
	return fmt.Errorf("the views in the way cannot be dropped and made again: %s.%s %s", schema, name, reason)
}

// RemakeViews plans the views refs name to be dropped and made again around the changes. They must be every view in
// the way of the changes' new types, no more and no fewer, but those the changes drop themselves. Without refs it is
// nil: the database refuses the change where a view is in the way.
func RemakeViews(ctx context.Context, db DB, schema string, changes []*dbselectv1.SchemaChange, refs []*dbselectv1.ViewRef) (*Remake, error) {
	if len(refs) == 0 {
		return nil, nil
	}
	remaker, ok := db.(ViewRemaker)
	if !ok {
		return nil, unsupported("dropping a view and making it again around a change")
	}
	type name struct{ schema, name string }
	dropped := map[name]bool{}
	for _, c := range changes {
		if c.HasDropView() {
			dropped[name{schema, c.GetDropView()}] = true
		}
	}
	listed := map[name]bool{}
	for _, r := range refs {
		listed[name{r.GetSchema(), r.GetName()}] = true
	}
	var views []*dbselectv1.BlockingView
	var names []string
	seen := map[name]bool{}
	for _, c := range changes {
		columns := retyped(c.GetAlterTable().GetChanges())
		if len(columns) == 0 {
			continue
		}
		blocking, err := remaker.BlockingViews(ctx, schema, c.GetAlterTable().GetName(), columns)
		if err != nil {
			return nil, err
		}
		// Each list holds all that is over its views, so one joined to another keeps the order they are dropped in.
		for _, v := range blocking {
			at := name{v.GetSchema(), v.GetName()}
			if seen[at] || dropped[at] {
				continue
			}
			seen[at] = true
			views, names = append(views, v), append(names, at.schema+"."+at.name)
		}
	}
	if len(seen) != len(listed) || slices.ContainsFunc(views, func(v *dbselectv1.BlockingView) bool { return !listed[name{v.GetSchema(), v.GetName()}] }) {
		if len(names) == 0 {
			return nil, fmt.Errorf("%w: none is in the way now", ErrViewsChanged)
		}
		return nil, fmt.Errorf("%w: they are now %s", ErrViewsChanged, strings.Join(names, ", "))
	}
	for _, v := range views {
		if v.GetByHand() != "" {
			return nil, CannotRemake(v.GetSchema(), v.GetName(), v.GetByHand())
		}
	}
	return remaker.PlanRemake(ctx, views)
}

// retyped are the columns changes give another type.
func retyped(changes []*dbselectv1.TableChange) []string {
	var out []string
	for _, c := range changes {
		if retypesColumn(c) {
			out = append(out, c.GetAlterColumn().GetName())
		}
	}
	return out
}

func retypesColumn(c *dbselectv1.TableChange) bool { return c.GetAlterColumn().HasDataType() }

// changing is stmts as statements of the change at a place.
func changing(stmts []Statement, place int) []Statement {
	out := slices.Clone(stmts)
	for i := range out {
		out[i].Change = place
	}
	return out
}

// PlanAlterAround is PlanAlter with a key or an index that changes left as it was where the new one is refused. The remade
// views are dropped right before the first new type and made again right after the last, so that they follow a column
// renamed after it.
func PlanAlterAround(ctx context.Context, alterer TableAlterer, schema, name string, changes []*dbselectv1.TableChange, remake *Remake) ([]Statement, error) {
	if remake == nil {
		db, reads := alterer.(DB)
		if _, joins := alterer.(TogetherAlterer); joins && reads && dropsAndAdds(changes) {
			alter := dbselectv1.TableChanges_builder{Name: proto.String(name), Changes: changes}.Build()
			return PlanSchema(ctx, db, schema, []*dbselectv1.SchemaChange{dbselectv1.SchemaChange_builder{AlterTable: alter}.Build()})
		}
		stmts, err := alterer.PlanAlter(ctx, schema, name, changes)
		if keeper, replaces := alterer.(Replacer); replaces && reads && err == nil {
			stmts, err = replacedInOrder(ctx, db, keeper, schema, name, changes, stmts)
		}
		if err != nil {
			return nil, err
		}
		return inSession(ctx, alterer, stmts)
	}
	first, last := len(changes), 0
	for i, c := range changes {
		if retypesColumn(c) {
			first, last = min(first, i), i+1
		}
	}
	var out []Statement
	from := 0
	for _, part := range [][]*dbselectv1.TableChange{changes[:min(first, last)], changes[min(first, last):last], changes[last:]} {
		if len(part) == 0 {
			continue
		}
		stmts, err := alterer.PlanAlter(ctx, schema, name, part)
		if err != nil {
			return nil, err
		}
		// A part's statements count its own changes.
		for i := range stmts {
			stmts[i].Change += from
		}
		from += len(part)
		if len(retyped(part)) > 0 {
			stmts = slices.Concat(changing(remake.Drop, first), stmts, changing(remake.Make, last-1))
		}
		out = append(out, stmts...)
	}
	return inSession(ctx, alterer, out)
}
