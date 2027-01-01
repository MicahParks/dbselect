package engine

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// Holding is what keeps an engine from a change. Each refuses to drop a column that a generated column reads.
type Holding struct {
	// Generated is an engine that refuses a new type for a column a generated column reads, and Indexed for one in an
	// index, a key, a foreign key, or a check.
	Generated, Indexed bool
	// Counting is an engine whose counting column has to be the first of a key.
	Counting bool
	// Routines is an engine that drops no function that a view, a default, a check, or an index calls.
	Routines bool
}

// Held are the changes of a plan that the schema itself keeps the database from, a sentence each.
func Held(plan *Blueprint, changes []*dbselectv1.SchemaChange, h Holding) []string {
	var out []string
	add := func(text string, args ...any) {
		if text = fmt.Sprintf(text, args...); !slices.Contains(out, text) {
			out = append(out, text)
		}
	}
	gone := map[[2]string]bool{}
	each(changes, func(_ *dbselectv1.SchemaChange, table string, change *dbselectv1.TableChange) {
		gone[[2]string{table, change.GetDropConstraint().GetName() + change.GetDropIndex()}] = true
	})
	each(changes, func(c *dbselectv1.SchemaChange, table string, change *dbselectv1.TableChange) {
		r, becomes := plan.Relation(table), plan.Becoming(table)
		switch {
		case change.HasDropColumn():
			generatedFrom(r, becomes, change.GetDropColumn(), func(column string) {
				add("Dropping the column %s of %s is refused while the column %s, which is generated from it, is there.", change.GetDropColumn(), table, column)
			})
		case retypesColumn(change):
			name := change.GetAlterColumn().GetName()
			held := func(by string) {
				add("A new type for the column %s of %s is refused while %s is there.", name, table, by)
			}
			if h.Generated {
				generatedFrom(r, becomes, name, func(column string) { held("the column " + column + ", which is generated from it,") })
			}
			if was, _ := plan.Column(table, name); h.Indexed && !longer(was.GetDataType(), change.GetAlterColumn().GetDataType()) {
				for _, by := range namingColumn(plan.Now, r, name, gone) {
					held(by)
				}
			}
		case h.Counting && (change.HasDropConstraint() || change.HasDropIndex()):
			for _, column := range becomes.GetColumns() {
				if column.GetIdentity() != "" && !slices.ContainsFunc(becomes.GetIndexes(), func(i *dbselectv1.Index) bool {
					return len(i.GetColumns()) > 0 && unquoted(i.GetColumns()[0]) == column.GetName()
				}) {
					add("Dropping the key of the column %s of %s is refused while the column is AUTO_INCREMENT.", column.GetName(), table)
				}
			}
		case h.Routines && (c.HasDropRoutine() || c.GetReplaceRoutine().GetRemake()):
			id := c.GetDropRoutine() + c.GetReplaceRoutine().GetId()
			name, _, _ := strings.Cut(id, "(")
			for _, by := range calling(plan, name) {
				add("The routine %s is dropped, which is refused while %s calls it.", id, by)
			}
		}
	})
	return out
}

func generatedFrom(was, becomes *dbselectv1.RelationDetails, name string, found func(column string)) {
	for _, c := range was.GetColumns() {
		if c.GetName() != name && c.GetGenerated() != "" && wordsIn(c.GetGenerated()).has(name) && ColumnOf(becomes, c.GetName()).GetGenerated() != "" {
			found(c.GetName())
		}
	}
}

var heldBy = map[dbselectv1.ConstraintKind]string{
	dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY: "primary key", dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE: "unique key",
	dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY: "foreign key", dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK: "check",
}

// namingColumn is what of a schema is on a column, but for what goes before the column changes.
func namingColumn(in *SchemaSnapshot, r *dbselectv1.RelationDetails, name string, gone map[[2]string]bool) []string {
	var out []string
	add := func(table, kind, name string) {
		if !gone[[2]string{table, name}] {
			out = append(out, "the "+kind+" "+name)
		}
	}
	for _, c := range r.GetConstraints() {
		if namesColumn(c.GetColumns(), name) || isCheck(c) && wordsIn(checkOf(c)).has(name) {
			add(r.GetName(), heldBy[c.GetKind()], c.GetName())
		}
	}
	for _, i := range r.GetIndexes() {
		if (namesColumn(i.GetColumns(), name) || namesColumn(i.GetInclude(), name)) && !hasConstraint(r, i.GetName()) {
			add(r.GetName(), "index", i.GetName())
		}
	}
	for _, other := range in.Relations {
		for _, c := range other.GetConstraints() {
			if c.GetReferencedTable() == r.GetName() && c.GetReferencedSchema() == in.Schema && slices.Contains(c.GetReferencedColumns(), name) {
				add(other.GetName(), "foreign key", c.GetName())
			}
		}
	}
	return out
}

var lengthOf = regexp.MustCompile(`(?i)^(n?varchar|varbinary)\((\d+|max)\)`)

// longer reports the same type with no less room, which an index and a check do not hold a column from.
func longer(was, becomes string) bool {
	from, to := lengthOf.FindStringSubmatch(was), lengthOf.FindStringSubmatch(becomes)
	if from == nil || to == nil || !strings.EqualFold(from[1], to[1]) || strings.EqualFold(from[2], "max") || strings.EqualFold(to[2], "max") {
		return false
	}
	return len(from[2]) < len(to[2]) || len(from[2]) == len(to[2]) && from[2] <= to[2]
}

// calling is what of a schema calls a routine, and does still once the changes are made.
func calling(plan *Blueprint, name string) []string {
	call := regexp.MustCompile(`(?i)(?:^|[^\w$])"?` + regexp.QuoteMeta(name) + `"?\s*\(`)
	var out []string
	for _, r := range plan.Now.Relations {
		becomes := plan.Becoming(r.GetName())
		both := func(kind, name string, texts ...string) {
			if !slices.ContainsFunc(texts, func(text string) bool { return !call.MatchString(text) }) {
				out = append(out, "the "+kind+" "+name)
			}
		}
		if !isTable(r) {
			both(kindName(r), r.GetName(), r.GetViewQuery()+r.GetDefinition(), becomes.GetViewQuery()+becomes.GetDefinition())
			continue
		}
		for _, c := range r.GetColumns() {
			to := ColumnOf(becomes, c.GetName())
			both("column", c.GetName()+" of "+r.GetName(), c.GetDefaultValue()+c.GetGenerated(), to.GetDefaultValue()+to.GetGenerated())
		}
		for _, c := range r.GetConstraints() {
			if to, ok := firstOf(becomes.GetConstraints(), named[*dbselectv1.Constraint](c.GetName())); ok && isCheck(c) {
				both("check", c.GetName(), checkOf(c), checkOf(to))
			}
		}
		for _, i := range r.GetIndexes() {
			if to, ok := firstOf(becomes.GetIndexes(), named[*dbselectv1.Index](i.GetName())); ok {
				both("index", i.GetName(), i.GetDefinition(), to.GetDefinition())
			}
		}
	}
	return out
}
