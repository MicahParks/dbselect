package convert

import (
	"context"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/datacompare"
	"github.com/MicahParks/dbselect/internal/engine"
)

// name gives each table and column its name in the target: in the target's own case, or as the source has it where
// the customer asked for that or where two names differ by case alone and the target tells them apart.
func (p *Plan) name(spec Spec) {
	give := func(names []string, given func(i int) string, byCase bool) []string {
		out := make([]string, len(names))
		for i, name := range names {
			if out[i] = given(i); out[i] != "" {
				continue
			}
			out[i] = p.fold(name)
			for j, other := range names {
				if i != j && byCase && p.fold(other) == out[i] {
					out[i] = name
				}
			}
		}
		return out
	}
	tables := make([]string, len(p.Tables))
	for i, t := range p.Tables {
		tables[i] = t.Source
	}
	named := give(tables, func(i int) string {
		if spec.Tables == nil {
			return ""
		}
		return spec.Tables[i].Target
	}, p.made.TablesByCase)
	for i, t := range p.Tables {
		t.Target = named[i]
		p.fits(t, "the table", t.Target)
		for j, other := range named {
			if i != j && one(named[i], other, p.made.TablesByCase) {
				t.problem("%s and %s become one name in %s: give one of them another", t.Source, tables[j], title(p.Target.DB))
				break
			}
		}
		if slices.ContainsFunc(p.made.Taken, func(taken string) bool { return one(taken, t.Target, p.made.TablesByCase) }) {
			t.problem("%s is taken in %s, and nothing there is changed: give the table another name, or leave it out", t.Target, p.Target.Schema)
		}
		columns := t.copied()
		sources := make([]string, len(columns))
		for i, c := range columns {
			sources[i] = c.Source
		}
		names := give(sources, func(i int) string { return columns[i].Target }, p.made.ColumnsByCase)
		for i, c := range columns {
			c.Target = names[i]
			p.fits(t, "the column", c.Target)
			for j := range i {
				if one(names[i], names[j], p.made.ColumnsByCase) {
					t.problem("%s and %s become one name in %s: give one of them another", sources[j], c.Source, title(p.Target.DB))
					break
				}
			}
		}
	}
}

// fold is a name in the target's own case, where the customer did not ask for the source's.
func (p *Plan) fold(name string) string {
	if p.made.Fold == nil || p.exact || p.oneEngine() {
		return name
	}
	return p.made.Fold(name)
}

// one reports two names the target takes for the same.
func one(a, b string, byCase bool) bool { return a == b || !byCase && strings.EqualFold(a, b) }

func (p *Plan) fits(t *Table, what, name string) {
	if length := p.length(name); length > p.made.NameLength {
		unit := "characters"
		if p.made.NameBytes {
			unit = "bytes"
		}
		t.problem("%s %s has a name of %d %s, and %s takes %d: give it a shorter one", what, name, length, unit, title(p.Target.DB), p.made.NameLength)
	}
}

func (p *Plan) length(name string) int {
	if p.made.NameBytes {
		return len(name)
	}
	return utf8.RuneCountInString(name)
}

// namer gives keys, indexes, and checks names no other object of the target has.
type namer struct {
	p    *Plan
	used map[string]bool
}

func (p *Plan) names() *namer {
	n := &namer{p: p, used: map[string]bool{}}
	for _, name := range p.made.Taken {
		n.used[strings.ToLower(name)] = true
	}
	for _, t := range p.Tables {
		n.used[strings.ToLower(t.Target)] = true
	}
	return n
}

// give is the source's own name where it is free, else one made of the table and the columns. scope is the table for
// an object whose name is free in another.
func (n *namer) give(scope, own, table string, columns []string, suffix string) string {
	fold := n.p.fold
	free := func(name string) bool {
		key := strings.ToLower(name)
		if name == "" || n.p.length(name) > n.p.made.NameLength || n.used[key] || n.used[scope+"\x00"+key] {
			return false
		}
		if scope != "" {
			key = scope + "\x00" + key
		}
		n.used[key] = true
		return true
	}
	generated := n.p.Source.DB.Comparison().Generated
	if own != "" && (generated == nil || !generated(own)) && free(fold(own)) {
		return fold(own)
	}
	base := table + "_" + strings.Join(columns, "_")
	for i := 0; ; i++ {
		tail := "_" + suffix
		if i > 0 {
			tail = fmt.Sprintf("_%d%s", i, tail)
		}
		name := base
		for n.p.length(name+fold(tail)) > n.p.made.NameLength {
			_, size := utf8.DecodeLastRuneInString(name)
			name = name[:len(name)-size]
		}
		if name += fold(tail); free(name) {
			return name
		}
	}
}

// keys are the columns of the table's keys, by the source's names: its primary key, its unique ones, and those of
// its unique indexes.
func (t *Table) keys(p *Plan) [][]string {
	out := [][]string{t.from.GetPrimaryKey()}
	for _, c := range t.from.GetConstraints() {
		if c.GetKind() == dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE {
			out = append(out, c.GetColumns())
		}
	}
	plain, _ := engine.OwnIndexes(p.Source.DB.Comparison(), t.from)
	for _, i := range plain {
		if i.GetUnique() {
			out = append(out, i.GetColumns())
		}
	}
	return slices.DeleteFunc(out, func(key []string) bool { return len(key) == 0 })
}

// targets are the target's names for a source's columns, or why they are not all there.
func (t *Table) targets(p *Plan, columns []string, indexed bool) (names []string, why string) {
	for _, name := range columns {
		c := t.column(name)
		if c == nil || c.Why != "" {
			return nil, "its column " + name + " is not converted"
		}
		if indexed {
			if why := p.made.Unindexed(c.holds); why != "" {
				return nil, name + ": " + why
			}
		}
		names = append(names, c.Target)
	}
	return names, ""
}

// objects plans the statements that make a table, its keys, its indexes, and its checks.
func (p *Plan) objects(ctx context.Context, t *Table, names *namer) {
	if len(t.Problems) > 0 {
		return
	}
	left := func(kind, name, why, source string) {
		t.Left = append(t.Left, Left{Kind: kind, Name: name, Table: t.Source, Why: why, Source: source})
	}
	spec := &dbselectv1.TableSpec{}
	for _, c := range t.copied() {
		declared := c.Type
		if c.suffix != "" {
			declared += " " + c.suffix
		}
		// A table has to have a column that is not.
		if c.details.GetInvisible() && p.made.Invisible != "" && slices.ContainsFunc(t.copied(), func(c *Column) bool { return !c.details.GetInvisible() }) {
			declared += " " + p.made.Invisible
		}
		if c.Identity && p.made.Identity != "" {
			declared += " " + p.made.Identity
		}
		nullable := c.Nullable && !slices.Contains(t.from.GetPrimaryKey(), c.Source)
		c.Nullable = nullable
		spec.SetColumns(append(spec.GetColumns(), dbselectv1.ColumnSpec_builder{
			Name: new(c.Target), DataType: new(declared), Nullable: new(nullable), DefaultValue: new(c.Default),
		}.Build()))
	}
	if len(t.from.GetPrimaryKey()) > 0 {
		key, why := t.targets(p, t.from.GetPrimaryKey(), true)
		if why != "" {
			left("primary key", t.Source, why, "")
		}
		t.Key = key
		spec.SetPrimaryKey(key)
	}

	type planned struct {
		kind       string
		name       string
		references string
		change     *dbselectv1.TableChange
		where      string
	}
	var after []planned
	constraint := func(kind string, c *dbselectv1.ConstraintSpec, references string) {
		after = append(after, planned{kind: kind, name: c.GetName(), references: references, change: dbselectv1.TableChange_builder{AddConstraint: c}.Build()})
	}
	index := func(kind string, i *dbselectv1.IndexSpec, where string) {
		after = append(after, planned{kind: kind, name: i.GetName(), change: dbselectv1.TableChange_builder{AddIndex: i}.Build(), where: where})
	}
	scope := ""
	if p.made.IndexesByTable {
		scope = t.Target
	}

	for _, c := range t.from.GetConstraints() {
		if c.GetKind() != dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE {
			continue
		}
		columns, why := t.targets(p, c.GetColumns(), true)
		if why != "" {
			left("unique key", c.GetName(), why, c.GetDefinition())
			continue
		}
		t.uniques = append(t.uniques, unique{name: c.GetName(), columns: c.GetColumns()})
		if where := p.several(t, c.GetColumns()); where != "" {
			index("unique index", dbselectv1.IndexSpec_builder{Name: new(names.give(scope, c.GetName(), t.Target, columns, "key")), Columns: columns, Unique: new(true)}.Build(), where)
			continue
		}
		constraint("unique key", dbselectv1.ConstraintSpec_builder{
			Name: new(names.give("", c.GetName(), t.Target, columns, "key")), Kind: c.GetKind().Enum(), Columns: columns,
		}.Build(), "")
	}
	plain, other := engine.OwnIndexes(p.Source.DB.Comparison(), t.from)
	for _, i := range plain {
		columns, why := t.targets(p, i.GetColumns(), true)
		if why == "" && !i.GetUnique() {
			why = p.tooWide(t, i.GetColumns())
		}
		if why != "" {
			left("index", i.GetName(), why, "")
			continue
		}
		where, suffix, kind := "", "idx", "index"
		if i.GetUnique() {
			t.uniques = append(t.uniques, unique{name: i.GetName(), columns: i.GetColumns()})
			where, suffix, kind = p.several(t, i.GetColumns()), "key", "unique index"
		}
		var descending []string
		for n, column := range i.GetColumns() {
			if slices.Contains(i.GetDescending(), column) {
				descending = append(descending, columns[n])
			}
		}
		index(kind, dbselectv1.IndexSpec_builder{
			Name: new(names.give(scope, i.GetName(), t.Target, columns, suffix)), Columns: columns, Unique: new(i.GetUnique()), Descending: descending,
		}.Build(), where)
		if len(i.GetInclude()) > 0 {
			left("included columns", i.GetName(), "the index is made on its own columns alone", strings.Join(i.GetInclude(), ", "))
		}
	}
	if t.from.GetUnreadable() != "" {
		left("definition", t.Source, t.from.GetUnreadable(), "")
	}
	for _, i := range other {
		left("index", i.GetName(), "it is no plain list of columns: a condition, an expression, an order, or a method of the source's own", i.GetDefinition())
	}
	for _, c := range t.copied() {
		if len(c.from.t.Labels) > 0 && len(c.holds.Labels) == 0 && c.holds.Kind == engine.KindText {
			e := &expr{op: opIn, args: []*expr{{op: opColumn, text: c.Source}}}
			for _, label := range c.from.t.Labels {
				if label != "" || !c.holds.EmptyNull {
					e.args = append(e.args, &expr{op: opText, text: label})
				}
			}
			w := p.writer(t)
			if check := w.condition(e); w.failed == "" {
				constraint("check", dbselectv1.ConstraintSpec_builder{
					Name: new(names.give("", "", t.Target, []string{c.Target}, "check")), Kind: dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK.Enum(), Check: new(check),
				}.Build(), "")
			}
		}
	}
	for _, c := range t.from.GetConstraints() {
		switch c.GetKind() {
		case dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK:
			condition := engine.CheckCondition(c)
			if condition == "" {
				continue
			}
			check, why := p.condition(t, condition)
			if why != "" {
				left("check", c.GetName(), why, condition)
				continue
			}
			constraint("check", dbselectv1.ConstraintSpec_builder{
				Name: new(names.give("", c.GetName(), t.Target, nil, "check")), Kind: c.GetKind().Enum(), Check: new(check),
			}.Build(), "")
		case dbselectv1.ConstraintKind_CONSTRAINT_KIND_EXCLUSION:
			left("exclusion constraint", c.GetName(), title(p.Target.DB)+" is given none", c.GetDefinition())
		case dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY:
			key, references, why := p.reference(t, c)
			if why != "" {
				left("foreign key", c.GetName(), why, c.GetDefinition())
				continue
			}
			key.SetName(names.give("", c.GetName(), t.Target, key.GetColumns(), "fkey"))
			if key.GetOnDelete() != "" && p.made.OneCascade && !p.cascades.add(references, t.Target) {
				left("on delete", c.GetName(), title(p.Target.DB)+" lets no delete reach one table by two ways, or its own", "ON DELETE "+key.GetOnDelete())
				key.SetOnDelete("")
				constraint("foreign key", key, references)
				continue
			}
			constraint("foreign key", key, references)
			if action := engine.DeleteAction(c); action != "NO ACTION" && key.GetOnDelete() == "" && action != "RESTRICT" {
				left("on delete", c.GetName(), "a foreign key of "+title(p.Target.DB)+" cannot "+action, "ON DELETE "+action)
			}
			for _, word := range []string{"ON UPDATE CASCADE", "ON UPDATE SET NULL", "ON UPDATE SET DEFAULT", "DEFERRABLE"} {
				if at := strings.Index(strings.ToUpper(c.GetDefinition()), word); at >= 0 && !strings.Contains(strings.ToUpper(c.GetDefinition()), "NOT "+word) {
					left("foreign key's rule", c.GetName(), "the key is made without it", word)
				}
			}
		}
	}

	d := p.Target.DB.DataDialect()
	rel := d.Quote(p.Target.Schema, t.Target)
	var inline []*dbselectv1.ConstraintSpec
	if p.made.Inline {
		rest := after[:0:0]
		for _, o := range after {
			if o.change.HasAddConstraint() {
				inline, t.inline = append(inline, o.change.GetAddConstraint()), append(t.inline, o.kind)
				if o.references != "" {
					t.links = append(t.links, inlineKey{name: o.name, references: o.references})
				}
				continue
			}
			rest = append(rest, o)
		}
		after = rest
	}
	t.remake = func(keep []inlineKey) (create, bare engine.Statement, err error) {
		keys := slices.DeleteFunc(slices.Clone(inline), func(c *dbselectv1.ConstraintSpec) bool {
			link := func(k inlineKey) bool { return k.name == c.GetName() }
			return slices.ContainsFunc(t.links, link) && !slices.ContainsFunc(keep, link)
		})
		if create, err = d.CreateTableWith(rel, spec, keys); err != nil || !slices.ContainsFunc(t.copied(), func(c *Column) bool { return c.unread }) {
			return create, bare, err
		}
		plain := proto.CloneOf(spec)
		for i, c := range t.copied() {
			if c.unread {
				plain.GetColumns()[i].SetDefaultValue("")
			}
		}
		bare, err = d.CreateTableWith(rel, plain, keys)
		return create, bare, err
	}
	create, bare, err := t.remake(t.links)
	if err != nil {
		t.problem("its CREATE TABLE cannot be written: %s", err)
		return
	}
	t.Create, t.bare = []engine.Statement{create}, bare
	ctx = engine.WithTable(ctx, p.Target.Schema, t.Target, t.Create)
	if comments := p.comments(t); len(comments) > 0 {
		stmts, err := p.Target.DB.PlanAlter(ctx, p.Target.Schema, t.Target, comments)
		if err != nil {
			t.problem("its comments cannot be written: %s", err)
			return
		}
		t.Create = append(t.Create, stmts...)
	}
	for _, o := range after {
		stmts, err := p.Target.DB.PlanAlter(ctx, p.Target.Schema, t.Target, []*dbselectv1.TableChange{o.change})
		if err != nil {
			left(o.kind, o.name, err.Error(), "")
			continue
		}
		for _, st := range stmts {
			if o.where != "" {
				st = engine.DDL(st.SQL + o.where)
			}
			t.Objects = append(t.Objects, Object{Kind: o.kind, Name: o.name, SQL: st, references: o.references})
		}
	}
}

// several is the condition that has a unique key take NULL more than once, as the source's does, on an engine whose
// own takes it once. A key a foreign key references has none.
func (p *Plan) several(t *Table, columns []string) string {
	if !p.made.OneNull || p.oneEngine() || p.referenced(t, columns) {
		return ""
	}
	var nullable []string
	for _, name := range columns {
		if c := t.column(name); c.Nullable {
			nullable = append(nullable, p.Target.DB.DataDialect().Quote(c.Target)+" IS NOT NULL")
		}
	}
	if len(nullable) == 0 {
		return ""
	}
	return " WHERE " + strings.Join(nullable, " AND ")
}

func (p *Plan) referenced(t *Table, columns []string) bool {
	for _, other := range p.Tables {
		for _, fk := range other.data.ForeignKeys {
			if p.table(fk.RefSchema, fk.RefTable) == t && slices.Equal(slices.Sorted(slices.Values(fk.RefColumns)), slices.Sorted(slices.Values(columns))) {
				return true
			}
		}
	}
	return false
}

func (p *Plan) tooWide(t *Table, columns []string) string {
	if p.made.IndexBytes == 0 {
		return ""
	}
	sum := 0
	for _, name := range columns {
		sum += p.made.Width(t.column(name).holds)
	}
	if sum <= p.made.IndexBytes {
		return ""
	}
	return fmt.Sprintf("its columns hold up to %d bytes, and %s indexes %d", sum, title(p.Target.DB), p.made.IndexBytes)
}

// reference is a foreign key between two tables converted.
func (p *Plan) reference(t *Table, c *dbselectv1.Constraint) (key *dbselectv1.ConstraintSpec, table, why string) {
	schema := c.GetReferencedSchema()
	if schema == "" {
		schema = p.Source.Schema
	}
	to := p.table(schema, c.GetReferencedTable())
	if to == nil {
		return nil, "", "the table it references, " + c.GetReferencedTable() + ", is not converted"
	}
	columns, why := t.targets(p, c.GetColumns(), false)
	if why != "" {
		return nil, "", why
	}
	references, why := to.targets(p, c.GetReferencedColumns(), false)
	if why != "" {
		return nil, "", why
	}
	action := engine.DeleteAction(c)
	if !slices.Contains(p.made.Actions, action) || action == "NO ACTION" {
		action = ""
	}
	return dbselectv1.ConstraintSpec_builder{
		Kind: c.GetKind().Enum(), Columns: columns, ReferencedSchema: new(p.Target.Schema), ReferencedTable: new(to.Target),
		ReferencedColumns: references, OnDelete: new(action),
	}.Build(), to.Target, ""
}

// cascades are the tables a delete from each table reaches by a foreign key's action.
type cascades map[string][]string

// add keeps a key's action, and is false for one by which a delete would reach a table twice.
func (c cascades) add(from, to string) bool {
	c[from] = append(c[from], to)
	for start := range c {
		seen := map[string]bool{start: true}
		var twice func(at string) bool
		twice = func(at string) bool {
			for _, next := range c[at] {
				if seen[next] {
					return true
				}
				if seen[next] = true; twice(next) {
					return true
				}
			}
			return false
		}
		if twice(start) {
			c[from] = c[from][:len(c[from])-1]
			return false
		}
	}
	return true
}

func (p *Plan) comments(t *Table) []*dbselectv1.TableChange {
	if !engine.Has(p.Target.DB, dbselectv1.Capability_CAPABILITY_ALTER_COMMENTS) {
		if t.from.GetComment() != "" || slices.ContainsFunc(t.copied(), func(c *Column) bool { return c.details.GetComment() != "" }) {
			t.Left = append(t.Left, Left{Kind: "comments", Name: t.Source, Table: t.Source, Why: title(p.Target.DB) + " keeps no comments"})
		}
		return nil
	}
	var out []*dbselectv1.TableChange
	if t.from.GetComment() != "" {
		out = append(out, dbselectv1.TableChange_builder{SetComment: new(t.from.GetComment())}.Build())
	}
	for _, c := range t.copied() {
		if comment := c.details.GetComment(); comment != "" {
			out = append(out, dbselectv1.TableChange_builder{SetColumnComment: dbselectv1.ColumnComment_builder{Name: new(c.Target), Comment: new(comment)}.Build()}.Build())
		}
	}
	return out
}

func (p *Plan) writer(t *Table) *writer {
	return &writer{e: p.made.Expressions, source: p.Source.DB.Info().Engine, target: p.Target.DB.Info().Engine, quote: p.Target.DB.DataDialect().Quote, column: func(source string) *Column {
		if c := t.column(source); c != nil && c.Why == "" {
			return c
		}
		return nil
	}}
}

// condition is a check's condition in the target's SQL, or why there is none.
func (p *Plan) condition(t *Table, condition string) (check, why string) {
	columns := make([]string, len(t.Columns))
	same := p.oneEngine()
	for i, c := range t.Columns {
		columns[i] = c.Source
		same = same && c.Why == "" && c.Target == c.Source && c.keep
	}
	if same {
		return condition, ""
	}
	why = "it is written in SQL " + title(p.Target.DB) + " may not have"
	if e := p.parse(condition, columns); e != nil {
		w := p.writer(t)
		if check = w.condition(e); w.failed == "" {
			return check, ""
		}
		why = w.failed
	}
	return "", why
}

// fallback translates a column's default.
func (p *Plan) fallback(t *Table, c *Column) {
	text := strings.TrimSpace(c.details.GetDefaultValue())
	if text == "" || c.Identity || c.details.GetIdentity() != "" {
		return
	}
	e := p.parse(text, nil)
	why := "it is written in SQL " + title(p.Target.DB) + " may not have"
	switch {
	case e != nil && (e.op == opSequence || e.op == opNull):
		return
	case p.oneEngine() && c.keep:
		c.Default, c.unread = text, e == nil
		return
	case e != nil:
		w := p.writer(t)
		value := c.defaulted(w, e)
		if w.failed == "" {
			c.Default = value
			return
		}
		why = w.failed
	}
	t.Left = append(t.Left, Left{Kind: "default", Name: c.Source, Table: t.Source, Why: why, Source: text})
}

var castKinds = map[string]engine.DataKind{
	"date": engine.KindDate, "timestamp": engine.KindTimestamp, "timestamp without time zone": engine.KindTimestamp, "timestamp with time zone": engine.KindInstant,
}

// defaulted is a default in the target's SQL.
func (c *Column) defaulted(w *writer, e *expr) string {
	kind := c.holds.Kind
	// SQLite's clock has no zone but UTC.
	utc := w.source == dbselectv1.Engine_ENGINE_SQLITE
	// A value is made the column's own type as it is kept, whatever it was before.
	if e.op == opCast && e.size == "" && (e.args[0].op == opNow || e.args[0].op == opUTC || e.args[0].op == opToday) && c.from.t.Kind == castKinds[e.text] {
		if e = e.args[0]; c.from.t.Kind == engine.KindDate {
			e = &expr{op: opToday}
		}
	}
	switch e.op {
	case opText, opNumber, opBool, opBytes:
		value := c.literal(w, e)
		if w.e.Wrap && (kind == engine.KindJSON || (kind == engine.KindText || kind == engine.KindBytes) && (c.holds.Length == 0 || c.holds.Unit == engine.UnitBytes) && len(c.holds.Labels) == 0) {
			return "(" + value + ")"
		}
		return value
	case opNegative:
		return w.value(e, c)
	case opNow, opUTC:
		if c.from.carried {
			break
		}
		utc = utc || e.op == opUTC
		if kind == engine.KindDate {
			if utc {
				return w.fail("it is the day in UTC")
			}
			return w.e.Today
		}
		if kind != engine.KindTimestamp && kind != engine.KindInstant {
			break
		}
		if kind == engine.KindTimestamp && utc || c.from.t.Kind == engine.KindInstant && kind == engine.KindTimestamp {
			return w.e.UTC
		}
		if w.e.NowDigits && c.holds.Fraction > 0 {
			return fmt.Sprintf("%s(%d)", w.e.Now, c.holds.Fraction)
		}
		return w.e.Now
	case opToday:
		if utc {
			return w.fail("it is the day in UTC")
		}
		if kind == engine.KindDate || kind == engine.KindTimestamp && c.from.t.Kind == engine.KindDate {
			return w.e.Today
		}
	case opUUID:
		if w.e.UUID != "" && c.from.t.Kind == engine.KindUUID {
			return w.e.UUID
		}
	}
	return w.fail("it has no translation")
}

// literal writes a constant of the source's as the target's column has it.
func (c *Column) literal(w *writer, e *expr) string {
	text := e.text
	if e.op == opBytes || c.holds.Kind == engine.KindBytes {
		if e.op != opBytes {
			return w.fail("it is no literal of bytes")
		}
		raw, err := hex.DecodeString(text)
		if err != nil || c.holds.Kind != engine.KindBytes {
			return w.fail("it is no literal of bytes")
		}
		return w.e.Bytes(raw)
	}
	from := c.from.t.Kind
	if c.from.carried && c.from.text == nil {
		from = engine.KindText
	}
	if from == engine.KindText || from == engine.KindJSON {
		if from == engine.KindJSON && c.holds.Kind == engine.KindJSON && w.e.Moment != "" {
			return w.fail("Oracle has no literal of JSON")
		}
		return w.e.Text(text)
	}
	values := datacompare.ValuesOf(engine.DataType{Kind: from, Scale: engine.AnyScale, Fraction: 9, Bits: floatBits(from)}, c.to.Type)
	if c.from.text != nil {
		kept, _, ok := c.from.text.Kept([]byte{}, []byte(text))
		if !ok {
			return w.fail("its value is not one the column holds")
		}
		return w.e.Text(string(kept))
	}
	kept, rounded, ok := values.Kept([]byte{}, []byte(text))
	if !ok || rounded {
		return w.fail("its value is not one the column holds")
	}
	value := string(kept)
	switch c.holds.Kind {
	case engine.KindNumber, engine.KindFloat:
		return value
	case engine.KindBool:
		return w.truth(value == "true", c)
	case engine.KindDate, engine.KindTimestamp, engine.KindInstant:
		value = string(values.Written([]byte(text)))
		form := w.e.Moment
		if c.holds.Kind == engine.KindDate {
			form = w.e.Date
		} else if !strings.Contains(value, ":") {
			value += " 00:00:00"
		}
		if form != "" {
			return strings.ReplaceAll(form, "%s", engine.Literal(value))
		}
	}
	return w.e.Text(value)
}

func floatBits(k engine.DataKind) int {
	if k == engine.KindFloat {
		return 64
	}
	return 0
}
