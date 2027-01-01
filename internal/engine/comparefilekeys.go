package engine

import (
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// ownedKeys is what a table of the target's has, by what a file's would be found by: a file may hold thousands of keys and
// checks in one table.
type ownedKeys struct {
	constraints map[string][]*dbselectv1.Constraint
	// indexes are those of no key, by their columns, and loose by their parts as two expressions compare.
	indexes, loose map[string][]*dbselectv1.Index
	all            []*dbselectv1.Index
}

// builtKeys is what a table of the file's has so far.
type builtKeys struct {
	// constraints are by kind and name, and alike by their name and what they are.
	constraints, alike, indexes map[string]bool
}

func (f *fileReader) ownedBy(old *dbselectv1.RelationDetails) *ownedKeys {
	if o := f.owned[old]; o != nil {
		return o
	}
	o := &ownedKeys{constraints: map[string][]*dbselectv1.Constraint{}, indexes: map[string][]*dbselectv1.Index{}, loose: map[string][]*dbselectv1.Index{}, all: f.k.indexes(old)}
	for _, c := range old.GetConstraints() {
		key := f.constraintAs(c)
		o.constraints[key] = append(o.constraints[key], c)
	}
	for _, i := range o.all {
		columns := make([]string, len(i.GetColumns()))
		for n, c := range i.GetColumns() {
			columns[n] = unquoted(c)
		}
		key, loose := strings.Join(columns, "\x00"), f.looseParts(i.GetColumns())
		o.indexes[key] = append(o.indexes[key], i)
		o.loose[loose] = append(o.loose[loose], i)
	}
	f.owned[old] = o
	return o
}

func (f *fileReader) looseParts(parts []string) string {
	out := make([]string, len(parts))
	for i, part := range parts {
		out[i] = f.w.loose(part)
	}
	return strings.Join(out, "\x00")
}

// constraintAs is what a file's constraint finds the target's by: the kind alone for a primary key, its columns for
// another, those it references, and a check's condition.
func (f *fileReader) constraintAs(c *dbselectv1.Constraint) string {
	key := c.GetKind().String() + "\x00"
	switch c.GetKind() {
	case dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE:
		key += strings.Join(c.GetColumns(), "\x00")
	case dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK:
		key += f.w.loose(checkOf(c))
	case dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY:
		schema := c.GetReferencedSchema()
		if schema == "" {
			schema = f.Schema.Schema
		}
		key += strings.Join(c.GetColumns(), "\x00") + "\x00\x00" + schema + "\x00" + c.GetReferencedTable() + "\x00" + strings.Join(c.GetReferencedColumns(), "\x00")
	}
	return key
}

func (f *fileReader) builtOf(r *dbselectv1.RelationDetails) *builtKeys {
	if f.built[r] == nil {
		f.built[r] = &builtKeys{constraints: map[string]bool{}, alike: map[string]bool{}, indexes: map[string]bool{}}
	}
	return f.built[r]
}

func kindAndName(c *dbselectv1.Constraint) string { return c.GetKind().String() + "\x00" + c.GetName() }

// constraintLike is the target's constraint that a file's is and that no other of the file's has been: one of the name
// the file gives it, else the first. It is then taken.
func (f *fileReader) constraintLike(r, old *dbselectv1.RelationDetails, like *dbselectv1.Constraint) *dbselectv1.Constraint {
	names := f.builtOf(r).constraints
	free := func(c *dbselectv1.Constraint) bool { return !f.took[c] && !names[kindAndName(c)] }
	found := nameFirst(f.ownedBy(old).constraints[f.constraintAs(like)], like.GetName(), f.w.Folds, free)
	if found != nil {
		f.took[found] = true
	}
	return found
}

// nameFirst is the free one of a name, else the first that is free, else nil.
func nameFirst[T interface {
	comparable
	GetName() string
}](from []T, name string, folds bool, free func(T) bool) (first T) {
	var none T
	for _, one := range from {
		if !free(one) {
			continue
		}
		if one.GetName() == name || folds && strings.EqualFold(one.GetName(), name) {
			return one
		}
		if first == none {
			first = one
		}
	}
	return first
}

// add gives a table of the file's a constraint, unless it has one of that name that is the same.
func (f *fileReader) add(r *dbselectv1.RelationDetails, c *dbselectv1.Constraint) {
	b := f.builtOf(r)
	if alike := c.GetName() + "\x00" + f.k.constraintKey(c, true); !b.alike[alike] {
		b.alike[alike], b.constraints[kindAndName(c)] = true, true
		r.SetConstraints(append(r.GetConstraints(), c))
	}
}

// indexLike is constraintLike for an index.
func (f *fileReader) indexLike(r *dbselectv1.RelationDetails, from []*dbselectv1.Index, name string, same func(*dbselectv1.Index) bool) *dbselectv1.Index {
	names := f.builtOf(r).indexes
	return nameFirst(from, name, f.w.Folds, func(i *dbselectv1.Index) bool { return !f.tookIndex[i] && !names[i.GetName()] && same(i) })
}

// pointing is a table's columns and the table they reference, empty for a constraint that is no foreign key.
func pointing(r *dbselectv1.RelationDetails, c *dbselectv1.Constraint) string {
	if c.GetKind() != dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY {
		return ""
	}
	return r.GetName() + "\x00\x00" + strings.Join(c.GetColumns(), "\x00") + "\x00\x00" + c.GetReferencedTable()
}
