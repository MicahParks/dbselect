package engine

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

var constraintWords = map[dbselectv1.ConstraintKind]string{
	dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY: "primary key",
	dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE:      "unique key",
	dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY: "foreign key",
	dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK:       "check",
	dbselectv1.ConstraintKind_CONSTRAINT_KIND_EXCLUSION:   "exclusion constraint",
}

var constraintIDs = map[dbselectv1.ConstraintKind]string{
	dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY: "key",
	dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE:      "key",
	dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY: "foreign-key",
	dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK:       "check",
	dbselectv1.ConstraintKind_CONSTRAINT_KIND_EXCLUSION:   "exclusion",
}

func constraintID(c *dbselectv1.Constraint) string {
	return constraintIDs[c.GetKind()] + ":" + constraintLabel(c)
}

func constraintPart(c *dbselectv1.Constraint) string {
	return constraintWords[c.GetKind()] + " " + constraintLabel(c)
}

// constraintLabel is a constraint's name, or what it is on where a file gives it none.
func constraintLabel(c *dbselectv1.Constraint) string {
	switch {
	case c.GetName() != "":
		return c.GetName()
	case len(c.GetColumns()) > 0:
		return "on " + strings.Join(c.GetColumns(), ", ")
	}
	return checkOf(c)
}

// checkOf is a check's condition: its own where the engine reads it, else its definition's.
func checkOf(c *dbselectv1.Constraint) string {
	if c.GetCheck() != "" {
		return c.GetCheck()
	}
	condition := strings.TrimSpace(c.GetDefinition())
	if inner, ok := strings.CutPrefix(condition, "CHECK ("); ok && strings.HasSuffix(inner, ")") {
		return strings.TrimSuffix(inner, ")")
	}
	return condition
}

// onDeleteOf is a foreign key's action, NO ACTION where it names none.
func onDeleteOf(c *dbselectv1.Constraint) string {
	if action := strings.ToUpper(collapse(c.GetOnDelete())); action != "" {
		return action
	}
	return "NO ACTION"
}

// onUpdateOf is a foreign key's action on update, NO ACTION where it names none.
func onUpdateOf(c *dbselectv1.Constraint) string {
	if action := strings.ToUpper(collapse(c.GetOnUpdate())); action != "" {
		return action
	}
	return "NO ACTION"
}

// constraintKey is what a constraint is, by which a compare matches it: its kind, its columns, a foreign key's
// table, columns, and actions, and a check's condition.
func (k *comparer) constraintKey(c *dbselectv1.Constraint, source bool) string {
	columns := c.GetColumns()
	if c.GetKind() == dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK {
		// Those its condition names, which a catalog lists in no order of its own.
		columns = slices.Sorted(slices.Values(columns))
	}
	key := c.GetKind().String() + "\x00" + strings.Join(columns, "\x00")
	switch c.GetKind() {
	case dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY:
		schema := k.to
		if source {
			schema = k.from
		}
		referenced := c.GetReferencedSchema()
		if referenced == schema {
			referenced = ""
		}
		key += "\x00" + referenced + "\x00" + c.GetReferencedTable() + "\x00" + strings.Join(c.GetReferencedColumns(), "\x00") + "\x00" + onDeleteOf(c) + "\x00" + onUpdateOf(c)
	case dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK:
		key += "\x00" + k.read(checkOf(c), source)
	case dbselectv1.ConstraintKind_CONSTRAINT_KIND_EXCLUSION:
		key += "\x00" + k.read(c.GetDefinition(), source)
	}
	if byHandKey(c) == byHandIncluding {
		key += includeClause.FindString(c.GetDefinition())
	}
	if c.GetBeyond() != "" {
		key += "\x00beyond\x00" + collapse(c.GetBeyond())
	}
	return key
}

// includeClause is the columns a key of PostgreSQL's holds beside its own.
var includeClause = regexp.MustCompile(`\) INCLUDE \(.+\)`)

// byHandKey says why the app does not make a constraint; empty for one it does.
func byHandKey(c *dbselectv1.Constraint) string {
	switch c.GetKind() {
	case dbselectv1.ConstraintKind_CONSTRAINT_KIND_EXCLUSION:
		return byHandExclusion
	case dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY, dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE:
		if includeClause.MatchString(c.GetDefinition()) {
			return byHandIncluding
		}
	}
	return ""
}

// withBeyond is a constraint's definition, with the clauses it does not say.
func withBeyond(c *dbselectv1.Constraint) string {
	if strings.Contains(collapse(c.GetDefinition()), collapse(c.GetBeyond())) {
		return c.GetDefinition()
	}
	return c.GetDefinition() + " " + c.GetBeyond()
}

// byHandKey is the function of that name, and why the app does not write a clause that the constraint has.
func (k *comparer) byHandKey(c *dbselectv1.Constraint) string {
	if why := byHandKey(c); why != "" || k.writes(c.GetBeyond()) {
		return why
	}
	return byHandClauses
}

// writes reports clauses of a constraint or an index that the app writes.
func (k *comparer) writes(beyond string) bool {
	if beyond == "" {
		return true
	}
	if k.c.Clauses == nil {
		return false
	}
	_, ok := k.c.Clauses("", beyond)
	return ok
}

// constraintSpec is the source's constraint as the target adds it, named name unless the database chose it.
func (k *comparer) constraintSpec(c *dbselectv1.Constraint, name string) *dbselectv1.ConstraintSpec {
	if k.generated(name) {
		name = ""
	}
	spec := dbselectv1.ConstraintSpec_builder{Name: new(name), Kind: c.GetKind().Enum(), Columns: c.GetColumns()}.Build()
	if c.GetBeyond() != "" {
		spec.SetBeyond(c.GetBeyond())
	}
	switch c.GetKind() {
	case dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY:
		referenced := c.GetReferencedSchema()
		if referenced == "" || referenced == k.from {
			referenced = k.to
		}
		action := onDeleteOf(c)
		if action == "NO ACTION" {
			action = ""
		}
		spec.SetReferencedSchema(referenced)
		spec.SetReferencedTable(c.GetReferencedTable())
		spec.SetReferencedColumns(c.GetReferencedColumns())
		spec.SetOnDelete(action)
		if action := onUpdateOf(c); action != "NO ACTION" {
			spec.SetOnUpdate(action)
		}
	case dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK:
		spec.SetCheck(k.write(checkOf(c)))
	}
	return spec
}

func dropConstraint(c *dbselectv1.Constraint) *dbselectv1.TableChange {
	return dbselectv1.TableChange_builder{DropConstraint: dbselectv1.DropConstraint_builder{Name: new(c.GetName()), Kind: c.GetKind().Enum()}.Build()}.Build()
}

// matched pairs what two lists hold alike by key, of one name first, then what is left by name: pairs are of an index
// into each, and the rest are each list's own, in order.
func matched[T any](source, target []T, key func(T, bool) string, name func(T) string) (same, renamed, changed [][2]int, added, dropped []int) {
	sides := [2][]T{source, target}
	var keys, names [2][]string
	paired := [2][]bool{make([]bool, len(source)), make([]bool, len(target))}
	for side, list := range sides {
		for _, one := range list {
			keys[side] = append(keys[side], key(one, side == 0))
			names[side] = append(names[side], name(one))
		}
	}
	pair := func(by func(side, i int) string) (pairs [][2]int) {
		free := map[string][]int{}
		for j := range target {
			if !paired[1][j] {
				free[by(1, j)] = append(free[by(1, j)], j)
			}
		}
		for i := range source {
			if paired[0][i] {
				continue
			}
			what := by(0, i)
			if left := free[what]; len(left) > 0 {
				free[what] = left[1:]
				paired[0][i], paired[1][left[0]] = true, true
				pairs = append(pairs, [2]int{i, left[0]})
			}
		}
		return pairs
	}
	same = pair(func(side, i int) string { return keys[side][i] + "\x00\x00" + names[side][i] })
	renamed = pair(func(side, i int) string { return keys[side][i] })
	changed = pair(func(side, i int) string { return names[side][i] })
	rest := func(side int) (out []int) {
		for i, done := range paired[side] {
			if !done {
				out = append(out, i)
			}
		}
		return out
	}
	return same, renamed, changed, rest(0), rest(1)
}

// constraints are the keys, checks, and foreign keys of a table both schemas have, matched by what they are.
func (k *comparer) constraints(s, t *dbselectv1.RelationDetails) {
	table, kind := s.GetName(), dbselectv1.SchemaObjectKind_SCHEMA_OBJECT_KIND_TABLE
	id := objectID(s) + "/"
	add := func(c *dbselectv1.Constraint, name string) *dbselectv1.TableChange {
		return dbselectv1.TableChange_builder{AddConstraint: k.constraintSpec(c, name)}.Build()
	}
	sc, tc := s.GetConstraints(), t.GetConstraints()
	named := func(c *dbselectv1.Constraint) string { return c.GetKind().String() + "\x00" + c.GetName() }
	_, renamed, changed, added, dropped := matched(sc, tc, k.constraintKey, named)
	for _, p := range renamed {
		from, to := tc[p[1]], sc[p[0]]
		if k.generated(to.GetName()) {
			continue
		}
		k.add(difference{kind: kind, object: table, id: id + constraintIDs[to.GetKind()] + ":" + from.GetName() + ">" + to.GetName(),
			part: constraintPart(to), action: dbselectv1.DifferenceAction_DIFFERENCE_ACTION_RENAME, source: to.GetName(), target: from.GetName(),
			change: alterTable(table, dbselectv1.TableChange_builder{RenameConstraint: dbselectv1.RenameObject_builder{
				Name: new(from.GetName()), NewName: new(to.GetName()),
			}.Build()}.Build())})
	}
	for _, p := range changed {
		c, old := sc[p[0]], tc[p[1]]
		d := difference{kind: kind, object: table, id: id + constraintID(c), part: constraintPart(c),
			action: dbselectv1.DifferenceAction_DIFFERENCE_ACTION_CHANGE, source: c.GetDefinition(), target: old.GetDefinition()}
		if why := cmp.Or(k.byHandKey(c), byHandKey(old)); why != "" {
			d.reason, d.phase = why, phaseKeys
		} else {
			d.change = alterTable(table, dropConstraint(old), add(c, c.GetName()))
		}
		k.add(d)
	}
	for _, i := range added {
		c := sc[i]
		d := difference{kind: kind, object: table, id: id + constraintID(c), part: constraintPart(c),
			action: dbselectv1.DifferenceAction_DIFFERENCE_ACTION_ADD, source: c.GetDefinition()}
		if why := k.byHandKey(c); why != "" {
			d.reason, d.phase = why, phaseKeys
		} else {
			d.change = alterTable(table, add(c, c.GetName()))
		}
		k.add(d)
	}
	for _, j := range dropped {
		c := tc[j]
		k.add(difference{kind: kind, object: table, id: id + constraintID(c), part: constraintPart(c),
			action: dbselectv1.DifferenceAction_DIFFERENCE_ACTION_DROP, target: c.GetDefinition(), destructive: true,
			change: alterTable(table, dropConstraint(c))})
	}
}

// indexes are a table's indexes but those behind its keys: the primary key's, one a key or an exclusion names, and a
// unique index of a unique key's columns.
func (k *comparer) indexes(r *dbselectv1.RelationDetails) []*dbselectv1.Index {
	keyNames, keyColumns := map[string]bool{}, map[string]bool{}
	for _, c := range r.GetConstraints() {
		switch c.GetKind() {
		case dbselectv1.ConstraintKind_CONSTRAINT_KIND_EXCLUSION:
			keyNames[c.GetName()] = true
		case dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY, dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE:
			keyNames[c.GetName()] = true
			keyColumns[strings.Join(c.GetColumns(), "\x00")] = true
		}
	}
	var out []*dbselectv1.Index
	for _, i := range r.GetIndexes() {
		if i.GetPrimary() || keyNames[i.GetName()] || i.GetUnique() && len(i.GetInclude()) == 0 && keyColumns[strings.Join(indexedColumns(i), "\x00")] && !slices.ContainsFunc(partOrders(i), hasOrder) {
			continue
		}
		out = append(out, i)
	}
	return out
}

// indexedColumns are the columns an index is on, by their names, an expression as it is written.
func indexedColumns(i *dbselectv1.Index) []string {
	out := make([]string, len(i.GetColumns()))
	for n, c := range i.GetColumns() {
		out[n] = unquoted(c)
	}
	return out
}

// unquoted is a name without the one pair of quotes around it, in any engine's way.
func unquoted(name string) string {
	for _, q := range [][2]string{{`"`, `"`}, {"`", "`"}, {"[", "]"}} {
		if len(name) >= 2 && strings.HasPrefix(name, q[0]) && strings.HasSuffix(name, q[1]) {
			return strings.ReplaceAll(name[1:len(name)-1], q[1]+q[1], q[1])
		}
	}
	return name
}

var whereClause = regexp.MustCompile(`(?i)\sWHERE\s`)

// predicate is a partial index's condition, from its definition: empty for an index of every row.
func predicate(i *dbselectv1.Index) string {
	found := whereClause.FindAllStringIndex(i.GetDefinition(), -1)
	if len(found) == 0 {
		return ""
	}
	return i.GetDefinition()[found[len(found)-1][1]:]
}

// partOrders is what an index's definition has after each of its columns, in upper case: DESC, NULLS LAST, a collation,
// or an operator class. An ascending one's is empty.
func partOrders(i *dbselectv1.Index) []string {
	out := make([]string, len(i.GetColumns()))
	for n, part := range definedParts(i.GetDefinition()) {
		if n >= len(out) {
			break
		}
		column := i.GetColumns()[n]
		rest, found := "", false
		for _, quotes := range []string{`""`, "``", "[]", ""} {
			written := column
			if quotes != "" {
				written = quotes[:1] + strings.ReplaceAll(unquoted(column), quotes[1:], quotes[1:]+quotes[1:]) + quotes[1:]
			}
			if len(part) >= len(written) && strings.EqualFold(part[:len(written)], written) {
				rest = part[len(written):]
				if found = rest == "" || !inName(rune(rest[0])); found {
					break
				}
			}
		}
		if !found {
			rest = descendingPart.FindString(part)
		}
		out[n] = strings.TrimSpace(strings.TrimSuffix(" "+strings.ToUpper(collapse(rest)), " ASC"))
	}
	return out
}

// descendingPart ends an expression that is in descending order.
var descendingPart = regexp.MustCompile(`(?i)\sDESC(\s+NULLS\s+(FIRST|LAST))?$`)

func hasOrder(order string) bool { return order != "" }

// definedParts are the parts of an index as its definition lists them, in the first parentheses outside a quote.
func definedParts(definition string) []string {
	parts, _ := dividedIndex(definition)
	return parts
}

var usingClause = regexp.MustCompile(`^USING \w+`)

// indexBeyond is what an index's definition has after its columns, beside those it only holds and its condition.
func indexBeyond(i *dbselectv1.Index) string {
	_, rest := dividedIndex(i.GetDefinition())
	if at := whereClause.FindStringIndex(rest + " "); at != nil && predicate(i) != "" {
		rest = rest[:at[0]]
	}
	if held, ok := strings.CutPrefix(strings.TrimSpace(rest), "INCLUDE"); ok {
		_, rest = dividedIndex(held)
	}
	// The method is the index's own.
	return collapse(usingClause.ReplaceAllString(strings.TrimSuffix(strings.TrimSpace(rest), ";"), ""))
}

// dividedIndex is an index's parts, and what its definition has after them.
func dividedIndex(definition string) (parts []string, rest string) {
	var out []string
	depth, start := 0, 0
	var quote byte
	for at := range len(definition) {
		switch c := definition[at]; {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '`' || c == '\'':
			quote = c
		case c == '[':
			quote = ']'
		case c == '(':
			if depth++; depth == 1 {
				start = at + 1
			}
		case c == ')' && depth == 1:
			return append(out, strings.TrimSpace(definition[start:at])), definition[at+1:]
		case c == ')':
			depth--
		case c == ',' && depth == 1:
			out, start = append(out, strings.TrimSpace(definition[start:at])), at+1
		}
	}
	return nil, ""
}

func (k *comparer) indexKey(i *dbselectv1.Index, source bool) string {
	parts := make([]string, len(i.GetColumns()))
	orders := partOrders(i)
	for n, c := range i.GetColumns() {
		parts[n] = k.read(unquoted(c), source)
		if orders[n] != "" {
			parts[n] += "\x00" + k.read(orders[n], source)
		}
	}
	key := fmt.Sprint(i.GetUnique()) + "\x00" + strings.ToLower(i.GetMethod()) + "\x00" + strings.Join(parts, "\x00") + "\x00" + k.read(predicate(i), source)
	if len(i.GetInclude()) > 0 {
		// The order of the columns an index holds beside its own says nothing.
		key += "\x00include\x00" + strings.Join(slices.Sorted(slices.Values(i.GetInclude())), "\x00")
	}
	if beyond := indexBeyond(i); beyond != "" {
		key += "\x00beyond\x00" + beyond
	}
	return key
}

// indexSpec is an index as the app makes it, or nil for one it cannot: on an expression, partial, of a method other
// than the engine's default, with a clause the app does not write, or with an order or a collation of a column's own but
// for a descending one.
func (k *comparer) indexSpec(r *dbselectv1.RelationDetails, i *dbselectv1.Index) *dbselectv1.IndexSpec {
	if method := i.GetMethod(); method != "" && !strings.EqualFold(method, k.c.IndexMethod) || predicate(i) != "" {
		return nil
	}
	beyond := indexBeyond(i)
	if !k.writes(beyond) {
		return nil
	}
	columns, orders := make([]string, len(i.GetColumns())), partOrders(i)
	var descending []string
	for n, c := range i.GetColumns() {
		columns[n] = unquoted(c)
		if ColumnOf(r, columns[n]) == nil {
			return nil
		}
		switch orders[n] {
		case "":
		case "DESC":
			descending = append(descending, columns[n])
		default:
			return nil
		}
	}
	spec := dbselectv1.IndexSpec_builder{Name: new(i.GetName()), Columns: columns, Unique: new(i.GetUnique()), Include: i.GetInclude(), Descending: descending}.Build()
	if beyond != "" {
		spec.SetBeyond(beyond)
	}
	return spec
}

// indexDifferences are the indexes of a table both schemas have, matched by what they are.
func (k *comparer) indexDifferences(s, t *dbselectv1.RelationDetails) {
	table, kind := s.GetName(), dbselectv1.SchemaObjectKind_SCHEMA_OBJECT_KIND_TABLE
	id := objectID(s) + "/index:"
	si, ti := k.indexes(s), k.indexes(t)
	// With the columns its parent gives it, which are not among those compared.
	whole := cmp.Or(k.sources[table], s)
	addIndex := func(i *dbselectv1.Index) *dbselectv1.TableChange {
		spec := k.indexSpec(whole, i)
		if spec == nil {
			return nil
		}
		return dbselectv1.TableChange_builder{AddIndex: spec}.Build()
	}
	drop := func(i *dbselectv1.Index) *dbselectv1.TableChange {
		return dbselectv1.TableChange_builder{DropIndex: new(i.GetName())}.Build()
	}
	_, renamed, changed, added, dropped := matched(si, ti, k.indexKey, (*dbselectv1.Index).GetName)
	for _, p := range renamed {
		from, to := ti[p[1]], si[p[0]]
		k.add(difference{kind: kind, object: table, id: id + from.GetName() + ">" + to.GetName(), part: "index " + to.GetName(),
			action: dbselectv1.DifferenceAction_DIFFERENCE_ACTION_RENAME, source: to.GetName(), target: from.GetName(),
			change: alterTable(table, dbselectv1.TableChange_builder{RenameIndex: dbselectv1.RenameObject_builder{
				Name: new(from.GetName()), NewName: new(to.GetName()),
			}.Build()}.Build())})
	}
	for _, p := range changed {
		i, old := si[p[0]], ti[p[1]]
		d := difference{kind: kind, object: table, id: id + i.GetName(), part: "index " + i.GetName(),
			action: dbselectv1.DifferenceAction_DIFFERENCE_ACTION_CHANGE, source: i.GetDefinition(), target: old.GetDefinition()}
		if add := addIndex(i); add != nil {
			d.change = alterTable(table, drop(old), add)
		} else {
			d.reason, d.phase = byHandIndex, phaseKeys
		}
		k.add(d)
	}
	for _, n := range added {
		i := si[n]
		d := difference{kind: kind, object: table, id: id + i.GetName(), part: "index " + i.GetName(),
			action: dbselectv1.DifferenceAction_DIFFERENCE_ACTION_ADD, source: i.GetDefinition()}
		if add := addIndex(i); add != nil {
			d.change = alterTable(table, add)
		} else {
			d.reason, d.phase = byHandIndex, phaseKeys
		}
		k.add(d)
	}
	for _, n := range dropped {
		i := ti[n]
		k.add(difference{kind: kind, object: table, id: id + i.GetName(), part: "index " + i.GetName(),
			action: dbselectv1.DifferenceAction_DIFFERENCE_ACTION_DROP, target: i.GetDefinition(), destructive: true,
			change: alterTable(table, drop(i))})
	}
}

// addTrigger is the changes that make the source's trigger in the target: disabled after, where it is.
func (k *comparer) addTrigger(t *dbselectv1.Trigger) []*dbselectv1.TableChange {
	changes := []*dbselectv1.TableChange{dbselectv1.TableChange_builder{AddTrigger: new(k.write(t.GetDefinition()))}.Build()}
	if !t.GetEnabled() {
		changes = append(changes, enableTrigger(t.GetName(), false))
	}
	return changes
}

func enableTrigger(name string, enabled bool) *dbselectv1.TableChange {
	return dbselectv1.TableChange_builder{SetTriggerEnabled: dbselectv1.TriggerEnabled_builder{Name: new(name), Enabled: new(enabled)}.Build()}.Build()
}

func enabledText(t *dbselectv1.Trigger) string {
	if t.GetEnabled() {
		return "enabled"
	}
	return "disabled"
}

// triggers are a table's or a view's triggers, matched by name.
func (k *comparer) triggers(s, t *dbselectv1.RelationDetails) {
	table, kind := s.GetName(), objectKind(s)
	targets := map[string]*dbselectv1.Trigger{}
	for _, tr := range t.GetTriggers() {
		targets[tr.GetName()] = tr
	}
	for _, tr := range s.GetTriggers() {
		d := difference{kind: kind, object: table, id: objectID(s) + "/trigger:" + tr.GetName(), part: "trigger " + tr.GetName(), source: tr.GetDefinition()}
		old := targets[tr.GetName()]
		delete(targets, tr.GetName())
		switch {
		case old == nil:
			d.action = dbselectv1.DifferenceAction_DIFFERENCE_ACTION_ADD
			d.change = alterTable(table, k.addTrigger(tr)...)
		case k.live && tr.GetDefinition() == "" && old.GetDefinition() == "":
			d.action, d.reason, d.phase = dbselectv1.DifferenceAction_DIFFERENCE_ACTION_CHANGE, byHandUnread, phaseTriggers
		case k.read(tr.GetDefinition(), true) != k.read(old.GetDefinition(), false):
			d.action, d.target = dbselectv1.DifferenceAction_DIFFERENCE_ACTION_CHANGE, old.GetDefinition()
			changes := []*dbselectv1.TableChange{dbselectv1.TableChange_builder{ReplaceTrigger: dbselectv1.TriggerReplacement_builder{
				Name: new(old.GetName()), Definition: new(k.write(tr.GetDefinition())),
			}.Build()}.Build()}
			if !tr.GetEnabled() {
				changes = append(changes, enableTrigger(tr.GetName(), false))
			}
			d.change = alterTable(table, changes...)
		case tr.GetEnabled() != old.GetEnabled():
			d.action, d.source, d.target = dbselectv1.DifferenceAction_DIFFERENCE_ACTION_CHANGE, enabledText(tr), enabledText(old)
			d.change = alterTable(table, enableTrigger(tr.GetName(), tr.GetEnabled()))
		default:
			continue
		}
		k.add(d)
	}
	for _, tr := range t.GetTriggers() {
		if _, ok := targets[tr.GetName()]; !ok {
			continue
		}
		k.add(difference{kind: kind, object: table, id: objectID(s) + "/trigger:" + tr.GetName(), part: "trigger " + tr.GetName(),
			action: dbselectv1.DifferenceAction_DIFFERENCE_ACTION_DROP, target: tr.GetDefinition(), destructive: true,
			change: alterTable(table, dbselectv1.TableChange_builder{DropTrigger: new(tr.GetName())}.Build())})
	}
}

// unread is a table a login could not read all of: what is blank would show as a difference, and be planned away.
func (k *comparer) unread(s, t *dbselectv1.RelationDetails) {
	d := difference{kind: objectKind(s), object: s.GetName(), id: objectID(s), action: dbselectv1.DifferenceAction_DIFFERENCE_ACTION_CHANGE,
		source: summary(s), target: summary(t), reason: "it is not compared. " + cmp.Or(s.GetUnreadable(), t.GetUnreadable()), phase: phaseCreateTables}
	if t == nil {
		d.action = dbselectv1.DifferenceAction_DIFFERENCE_ACTION_ADD
	}
	k.add(d)
}
