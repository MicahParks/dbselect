// Package convert makes the tables of a schema in another database, of its engine or of another, copies every row,
// and proves the copy by reading both sides again. It knows no pair of engines: each reads its own types into terms
// that belong to none, and names the type of its own that holds one.
package convert

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/crash"
	"github.com/MicahParks/dbselect/internal/datacompare"
	"github.com/MicahParks/dbselect/internal/engine"
)

// readers is how many tables are read from a catalog at once.
const readers = 4

// Source is the schema a conversion reads, and Side the one it writes.
type Source struct {
	DB     engine.ConvertSource
	Schema string
}

type Side struct {
	DB     engine.Converter
	Schema string
}

// Spec is what the customer asks of a conversion.
type Spec struct {
	// Tables are those converted, every one of the source's where it is nil.
	Tables []TableSpec
	// Exact keeps each name as the source has it, where the target would give it its own case.
	Exact bool
}

// TableSpec is one table and what of its plan the customer chose. What is empty is the plan's to choose.
type TableSpec struct {
	Source, Target string
	// Where is the condition of the rows copied.
	Where   string
	Columns []ColumnSpec
}

type ColumnSpec struct {
	Source, Target, Type string
	// Leave is a column not copied, and Null one made nullable whatever the source says.
	Leave, Null bool
	// Choices say what becomes of the values the type does not hold.
	Choices map[Issue]Choice
}

// Plan is what a conversion would make, and what it would not.
type Plan struct {
	Source Source
	Target Side
	Tables []*Table
	// Left is what stays behind that belongs to no table converted.
	Left []Left
	// Notes are what changes meaning for every table.
	Notes []string

	made     *engine.ConvertTarget
	exact    bool
	cascades cascades
	parts    map[string]engine.PartitionOf
}

// Table is one table's plan.
type Table struct {
	Source, Target string
	Where          string
	// Rows is the source's estimate, negative where it has none.
	Rows    float64
	Columns []*Column
	// Key is the target's names of its primary key's columns.
	Key []string
	// Problems are why the table cannot be made as it is planned.
	Problems []string
	Left     []Left
	Notes    []string
	// Create makes the table and its comments, before its rows. Objects follow them.
	Create  []engine.Statement
	Objects []Object
	// bare makes the table without the defaults that may call what the target lacks, empty where it has none.
	bare engine.Statement

	// inline are the kinds of the keys and the checks in the statement that makes the table.
	inline []string
	// links are the foreign keys among them, and remake the statement with some of them, and its bare form.
	links  []inlineKey
	remake func(keep []inlineKey) (create, bare engine.Statement, err error)

	from    *dbselectv1.RelationDetails
	data    engine.DataTable
	uniques []unique
}

// Makes is the kind of each key, index, and check made of the table.
func (t *Table) Makes() []string {
	var out []string
	for _, o := range t.Objects {
		out = append(out, o.Kind)
	}
	return append(out, t.inline...)
}

// Object is a key, an index, or a check made once the rows are there.
type Object struct {
	Kind, Name string
	SQL        engine.Statement
	// references is a foreign key's table, by the target's name.
	references string
}

// Left is something of the source's the target does not get, and why.
type Left struct {
	// Kind is what a sentence calls it: "view", "default", "index".
	Kind, Name string
	// Table is the source's table it belongs to; empty where it belongs to none.
	Table string
	Why   string
	// Err is what the target refused it with, which may name a row's values.
	Err    error
	Source string
}

// Reason is why it was left behind, in the target's own words where it has some.
func (l Left) Reason() string {
	if l.Err == nil {
		return l.Why
	}
	return l.Why + ": " + l.Err.Error()
}

// Column is one column's plan.
type Column struct {
	Source, SourceType string
	Target             string
	// Type is the target's type, and Suggested the one the plan chose; the same unless the customer picked another.
	Type, Suggested string
	Nullable        bool
	// Default is in the target's SQL.
	Default  string
	Identity bool
	// Key is a column of the primary key, a unique key, or a foreign key.
	Key bool
	// Why says why the column is not copied; empty where it is. Left is one the customer left out.
	Why     string
	Left    bool
	Notes   []string
	Choices map[Issue]Choice

	details *dbselectv1.ColumnDetails
	// data is the source's column as its engine reads it, and from as the copy does.
	data engine.DataColumn
	from carried
	// holds and to are the target's column.
	holds  engine.ColumnType
	limits limits
	// same is a column of the very type it had, which holds whatever that one did.
	same   bool
	to     engine.DataColumn
	values *datacompare.Values
	// suffix follows the type in the statement that makes the column.
	suffix string
	folded bool
	// keep is a type the target has as the source declares it.
	keep bool
	// unread is a default kept word for word that may call what the target lacks.
	unread bool
}

// carried is a source's column as the copy and the proof read it: its own type, or the text of one the target lacks.
type carried struct {
	t       engine.ColumnType
	column  engine.DataColumn
	carried bool
	// text writes a value in its kind's one form, for a column kept as text whose kind is another.
	text *datacompare.Values
}

type unique struct {
	name    string
	columns []string
}

// Error is a request the plan cannot be made by.
type Error struct{ reason string }

func (e *Error) Error() string { return e.reason }

func planError(format string, args ...any) error { return &Error{reason: fmt.Sprintf(format, args...)} }

// NewPlan reads both sides' catalogs and plans the tables of spec.
func NewPlan(ctx context.Context, source Source, target Side, spec Spec) (*Plan, error) {
	if source.Schema == "" || target.Schema == "" {
		return nil, planError("a conversion needs a schema on each side")
	}
	p := &Plan{Source: source, Target: target, exact: spec.Exact, cascades: cascades{}}
	var snapshot *engine.SchemaSnapshot
	var folded map[[2]string]bool
	var remains []engine.Remainder
	g, gctx := crash.WithContext(ctx)
	g.Go(func() (err error) {
		snapshot, err = engine.ReadSchema(gctx, source.DB, source.Schema)
		return err
	})
	g.Go(func() (err error) {
		folded, err = source.DB.Folded(gctx, source.Schema)
		return err
	})
	g.Go(func() (err error) {
		remains, err = source.DB.Remains(gctx, source.Schema)
		return err
	})
	g.Go(func() (err error) {
		p.made, err = target.DB.Convert(gctx, target.Schema)
		return err
	})
	if err := g.Wait(); err != nil {
		return nil, err
	}
	if err := p.choose(ctx, snapshot, spec); err != nil {
		return nil, err
	}
	for i, t := range p.Tables {
		var asked TableSpec
		if spec.Tables != nil {
			asked = spec.Tables[i]
		}
		if err := p.columns(ctx, t, asked, folded); err != nil {
			return nil, err
		}
	}
	p.name(spec)
	p.alike(spec)
	for _, t := range p.Tables {
		if err := p.types(ctx, t); err != nil {
			return nil, err
		}
	}
	names := p.names()
	for _, t := range p.Tables {
		p.objects(ctx, t, names)
	}
	p.remain(remains, snapshot)
	p.compare()
	p.doubt()
	return p, nil
}

// doubt says which tables' rows the source is not sure of.
func (p *Plan) doubt() {
	source, ok := p.Source.DB.(engine.DoubtedSource)
	if !ok {
		return
	}
	tables := make([]string, len(p.Tables))
	for i, t := range p.Tables {
		tables[i] = t.Source
	}
	if why := source.Doubt(tables); why != "" {
		p.Notes = append(p.Notes, why)
	}
}

func isTable(r *dbselectv1.RelationDetails) bool {
	return r.GetKind() == dbselectv1.RelationKind_RELATION_KIND_TABLE || r.GetKind() == dbselectv1.RelationKind_RELATION_KIND_PARTITIONED_TABLE
}

// choose reads the tables the spec names, or every one. A partition is its table's, and no table of its own.
func (p *Plan) choose(ctx context.Context, snapshot *engine.SchemaSnapshot, spec Spec) error {
	var err error
	if p.parts, err = engine.PartitionsOf(ctx, p.Source.DB, p.Source.Schema); err != nil {
		return err
	}
	for _, r := range snapshot.Relations {
		// One whose table is in another schema is converted here or nowhere.
		of, part := p.parts[r.GetName()]
		if isTable(r) && (spec.Tables != nil || !part || of.Schema != p.Source.Schema) {
			p.Tables = append(p.Tables, &Table{Source: r.GetName(), Rows: r.GetEstimatedRows(), from: r})
		}
	}
	if spec.Tables != nil {
		all := p.Tables
		p.Tables = make([]*Table, len(spec.Tables))
		for i, asked := range spec.Tables {
			at := slices.IndexFunc(all, func(t *Table) bool { return t.Source == asked.Source })
			if at < 0 {
				return planError("the source has no table %q", asked.Source)
			}
			if slices.Contains(p.Tables[:i], all[at]) {
				return planError("the table %q is named twice", asked.Source)
			}
			p.Tables[i] = all[at]
			p.Tables[i].Where = asked.Where
		}
	}
	g, gctx := crash.WithContext(ctx)
	g.SetLimit(readers)
	for _, t := range p.Tables {
		g.Go(func() (err error) {
			if t.data, err = p.Source.DB.DataTable(gctx, p.Source.Schema, t.Source); err != nil {
				return fmt.Errorf("failed to read %s.%s: %w", p.Source.Schema, t.Source, err)
			}
			return nil
		})
	}
	return g.Wait()
}

func (p *Plan) oneEngine() bool { return p.Source.DB.Info().Engine == p.Target.DB.Info().Engine }

// family is a pair whose types are one engine's, MySQL's and MariaDB's.
func (p *Plan) family() bool {
	mysql := func(db engine.DB) bool {
		e := db.Info().Engine
		return e == dbselectv1.Engine_ENGINE_MYSQL || e == dbselectv1.Engine_ENGINE_MARIADB
	}
	return p.oneEngine() || mysql(p.Source.DB) && mysql(p.Target.DB)
}

// columns reads each of a table's columns in terms no engine owns, and says which stay behind.
func (p *Plan) columns(ctx context.Context, t *Table, asked TableSpec, folded map[[2]string]bool) error {
	keyed := map[string]bool{}
	for _, name := range t.from.GetPrimaryKey() {
		keyed[name] = true
	}
	for _, c := range t.from.GetConstraints() {
		if c.GetKind() == dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE || c.GetKind() == dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY {
			for _, name := range c.GetColumns() {
				keyed[name] = true
			}
		}
	}
	plain, _ := engine.OwnIndexes(p.Source.DB.Comparison(), t.from)
	for _, i := range plain {
		for _, name := range i.GetColumns() {
			keyed[name] = keyed[name] || i.GetUnique()
		}
	}
	for i, d := range t.from.GetColumns() {
		data := t.data.Columns[i]
		c := &Column{
			Source: d.GetName(), SourceType: d.GetDataType(), Nullable: d.GetNullable(), Key: keyed[d.GetName()],
			folded: folded[[2]string{t.Source, d.GetName()}], details: d, Choices: map[Issue]Choice{},
		}
		t.Columns = append(t.Columns, c)
		if err := p.read(ctx, t, c, data); err != nil {
			return err
		}
	}
	for _, s := range asked.Columns {
		at := slices.IndexFunc(t.Columns, func(c *Column) bool { return c.Source == s.Source })
		if at < 0 {
			return planError("%s has no column %q", t.Source, s.Source)
		}
		c := t.Columns[at]
		if s.Leave && c.Why == "" {
			c.Why, c.Left = "left out", true
		}
		c.Target, c.Type = s.Target, strings.TrimSpace(s.Type)
		c.Nullable = c.Nullable || s.Null
		if s.Choices != nil {
			c.Choices = s.Choices
		}
	}
	return nil
}

// read says what a source's column holds, and what it is read as where the target has no such type.
func (p *Plan) read(ctx context.Context, t *Table, c *Column, data engine.DataColumn) error {
	declared := c.SourceType
	if data.Base != "" {
		declared = data.Base
		c.Notes = append(c.Notes, fmt.Sprintf("%s is a type of the database's own: the column becomes one of the type beneath it, %s.", c.SourceType, declared))
	}
	ct, _, known := p.Source.DB.ColumnType(declared)
	if labels := c.details.GetEnumLabels(); len(labels) > 0 {
		if !known || ct.Kind != engine.KindText {
			ct = engine.ColumnType{Kind: engine.KindText}
		}
		if ct.Labels == nil && data.Type.Kind == engine.KindText && !strings.HasPrefix(strings.ToLower(declared), "set(") {
			ct.Labels = labels
		}
	}
	for _, label := range ct.Labels {
		ct.Length = max(ct.Length, utf8.RuneCountInString(label))
	}
	c.data, c.from = data, carried{t: ct, column: data}
	kind := data.Type.Kind
	_, _, exists := p.Target.DB.ColumnType(declared)
	switch {
	case p.family() && exists && kind != engine.KindNone && (len(c.details.GetEnumLabels()) == 0 || p.mysql()):
		if kind == engine.KindOwn && !p.oneEngine() {
			break
		}
		if kind == engine.KindOwn && p.made.Known != nil {
			has, err := p.made.Known(ctx, declared)
			if err != nil {
				return fmt.Errorf("failed to look for the type %s: %w", declared, err)
			}
			if !has {
				break
			}
		}
		if data.Exact != nil && data.Exact.Tagged {
			c.from.column = *data.Exact
		}
		if c.keep, c.Suggested = true, declared; declared == "" {
			// SQLite's column with no type keeps each value as it came, as one of bytes does.
			c.Suggested = p.made.Type(engine.ColumnType{Kind: engine.KindBytes}, false)
		}
	}
	if !c.keep && !p.carry(c) {
		if c.Why = data.Type.Why; c.Why == "" {
			c.Why = "no other database has a type like " + declared
		}
		t.Left = append(t.Left, Left{Kind: "column", Name: c.Source, Table: t.Source, Why: c.Why})
		return nil
	}
	if g := c.details.GetGenerated(); g != "" {
		if p.Source.DB.Info().Engine == dbselectv1.Engine_ENGINE_SQLITE {
			// Its catalog says only that the column is stored or virtual, and the table's own text how.
			g = t.from.GetDefinition()
		}
		t.Left = append(t.Left, Left{Kind: "generated column", Name: c.Source, Table: t.Source, Source: g,
			Why: "it becomes a plain column that holds the values it had"})
	}
	if data.Always {
		t.Left = append(t.Left, Left{Kind: "on update", Name: c.Source, Table: t.Source, Source: "ON UPDATE CURRENT_TIMESTAMP",
			Why: "an update no longer sets it"})
	}
	return nil
}

// carry reads a column of the source's own type as one any database has, and is false where it cannot be.
func (p *Plan) carry(c *Column) bool {
	if kind := c.data.Type.Kind; kind != engine.KindOwn && kind != engine.KindNone {
		return true
	}
	as, column, words, ok := p.Source.DB.Carry(c.data)
	if !ok {
		return false
	}
	c.from = carried{t: as, column: column, carried: true}
	c.Notes = append(c.Notes, fmt.Sprintf("%s is kept as %s.", c.SourceType, words))
	return true
}

func (p *Plan) mysql() bool {
	e := p.Target.DB.Info().Engine
	return e == dbselectv1.Engine_ENGINE_MYSQL || e == dbselectv1.Engine_ENGINE_MARIADB
}

var titles = map[dbselectv1.Engine]string{
	dbselectv1.Engine_ENGINE_POSTGRESQL: "PostgreSQL", dbselectv1.Engine_ENGINE_MYSQL: "MySQL", dbselectv1.Engine_ENGINE_MARIADB: "MariaDB",
	dbselectv1.Engine_ENGINE_SQLITE: "SQLite", dbselectv1.Engine_ENGINE_SQLSERVER: "SQL Server", dbselectv1.Engine_ENGINE_ORACLE: "Oracle",
	dbselectv1.Engine_ENGINE_ACCESS: "Access",
}

func title(db engine.DB) string { return titles[db.Info().Engine] }

// alike gives a foreign key's columns the type of the columns it references, which most engines ask for.
func (p *Plan) alike(spec Spec) {
	chosen := func(t *Table, c *Column) bool {
		for _, s := range spec.Tables {
			if s.Source == t.Source {
				return slices.ContainsFunc(s.Columns, func(cs ColumnSpec) bool { return cs.Source == c.Source && cs.Type != "" })
			}
		}
		return false
	}
	for _, t := range p.Tables {
		for _, c := range t.Columns {
			if c.Why != "" {
				continue
			}
			if !c.keep {
				ct := c.from.t
				if c.details.GetIdentity() != "" && ct.Kind == engine.KindNumber && ct.Bits == 0 {
					// A number the database gives is a whole one, whatever its type says.
					ct = engine.ColumnType{Kind: engine.KindNumber, Bits: 64}
				}
				c.Suggested = p.made.Type(ct, c.Key)
			}
			if c.Type == "" {
				c.Type = c.Suggested
			}
		}
	}
	if p.made.IndexBytes > 0 {
		for _, t := range p.Tables {
			for _, key := range t.keys(p) {
				p.shorten(t, key, chosen)
			}
		}
	}
	// A chain of keys settles in as many rounds as it is long.
	for range p.Tables {
		changed := false
		for _, t := range p.Tables {
			for _, fk := range t.data.ForeignKeys {
				to := p.table(fk.RefSchema, fk.RefTable)
				if to == nil {
					continue
				}
				for i, name := range fk.Columns {
					c := t.column(name)
					if i >= len(fk.RefColumns) || c == nil || c.Why != "" {
						continue
					}
					if ref := to.column(fk.RefColumns[i]); ref != nil && ref.Why == "" && ref != c && c.Suggested != ref.Type {
						if c.Suggested = ref.Type; !chosen(t, c) {
							c.Type = ref.Type
						}
						c.folded = ref.folded
						changed = true
					}
				}
			}
		}
		if !changed {
			break
		}
	}
	for _, t := range p.Tables {
		p.apart(t, chosen)
	}
	if p.made.RowBytes > 0 {
		for _, t := range p.Tables {
			p.narrow(t, chosen)
		}
	}
}

// shorten keeps a key's text and bytes under what the engine indexes: together, and so each its share.
func (p *Plan) shorten(t *Table, key []string, chosen func(*Table, *Column) bool) {
	var long []*Column
	room := p.made.IndexBytes
	for _, name := range key {
		c := t.column(name)
		if c == nil || c.Why != "" {
			continue
		}
		holds, _, _ := p.Target.DB.ColumnType(c.Type)
		if holds.Kind == engine.KindText && len(holds.Labels) == 0 || holds.Kind == engine.KindBytes {
			long = append(long, c)
			continue
		}
		room -= p.made.Width(holds)
	}
	for _, c := range long {
		holds, _, _ := p.Target.DB.ColumnType(c.Type)
		share := engine.ColumnType{Kind: holds.Kind, Length: 1, Fixed: holds.Fixed, Unit: holds.Unit}
		most := (room/len(long) - p.made.Width(share)) / max(p.made.Width(engine.ColumnType{Kind: holds.Kind, Length: 2, Unit: holds.Unit})-p.made.Width(share), 1)
		if share.Length = most; most < 1 || holds.Length <= most || c.keep || chosen(t, c) {
			continue
		}
		c.Suggested = p.made.Type(share, true)
		c.Type = c.Suggested
	}
}

// narrow keeps a table's row under the engine's limit: its widest columns are kept apart from the row, as long text.
func (p *Plan) narrow(t *Table, chosen func(*Table, *Column) bool) {
	for {
		sum, widest, most := 0, (*Column)(nil), 0
		for _, c := range t.Columns {
			if c.Why != "" {
				continue
			}
			holds, _, _ := p.Target.DB.ColumnType(c.Type)
			width := p.made.Width(holds)
			if sum += width; width > most && !c.Key && !c.keep && !chosen(t, c) && width > 100 {
				widest, most = c, width
			}
		}
		if sum <= p.made.RowBytes || widest == nil {
			return
		}
		widest.Suggested = p.made.Type(engine.ColumnType{Kind: widest.from.t.Kind}, false)
		widest.Type = widest.Suggested
		widest.Notes = append(widest.Notes, fmt.Sprintf("%s holds no row of more than 65,535 bytes: the column is kept apart from it.", title(p.Target.DB)))
	}
}

func (p *Plan) table(schema, name string) *Table {
	if schema != p.Source.Schema {
		return nil
	}
	i := slices.IndexFunc(p.Tables, func(t *Table) bool { return t.Source == name })
	if i < 0 {
		return nil
	}
	return p.Tables[i]
}

// column is the plan of a source's column, nil where the table has none of the name.
func (t *Table) column(source string) *Column {
	i := slices.IndexFunc(t.Columns, func(c *Column) bool { return c.Source == source })
	if i < 0 {
		return nil
	}
	return t.Columns[i]
}

// copied are the columns the target gets.
func (t *Table) copied() []*Column {
	var out []*Column
	for _, c := range t.Columns {
		if c.Why == "" {
			out = append(out, c)
		}
	}
	return out
}

func (t *Table) problem(format string, args ...any) {
	t.Problems = append(t.Problems, fmt.Sprintf(format, args...))
}

// types reads each target's type, and how its values are written.
func (p *Plan) types(ctx context.Context, t *Table) error {
	if len(t.copied()) == 0 {
		t.problem("no column of it is converted")
	}
	if t.data.Hidden != "" {
		t.problem("%s, and a conversion copies every row or none: convert as a login that sees them all", t.data.Hidden)
	}
	identities := 0
	for _, c := range t.copied() {
		var ok bool
		if c.keep && !strings.EqualFold(c.Type, c.Suggested) {
			// Another type than its own is written as any database's would be.
			c.keep, c.from.column = false, c.data
			if !p.carry(c) {
				t.problem("%s keeps its values in %s alone, for %s", title(p.Target.DB), c.Suggested, c.Source)
				continue
			}
		}
		if c.holds, c.to, ok = p.Target.DB.ColumnType(c.Type); !ok {
			t.problem("%s has no type %s that dbSelect writes, for %s", title(p.Target.DB), c.Type, c.Source)
			continue
		}
		if c.to.Type.Kind == engine.KindOwn && p.made.Known != nil {
			has, err := p.made.Known(ctx, c.Type)
			if err != nil {
				return fmt.Errorf("failed to look for the type %s: %w", c.Type, err)
			}
			if !has {
				t.problem("the target has no type %s, for %s", c.Type, c.Source)
				continue
			}
		}
		if c.keep && c.from.column.Tagged && c.to.Exact != nil {
			c.to = *c.to.Exact
		}
		if from, to := c.data.Exact, c.to.Exact; p.oneEngine() && from != nil && to != nil && (from.Type.Region && to.Type.Region || typed(from.Type) && typed(to.Type)) {
			c.from.column, c.to = *from, *to
		}
		from := &c.from
		if why := datacompare.Unreadable(from.column.Type, c.to.Type, p.oneEngine()); why != "" {
			if c.holds.Kind != engine.KindText {
				t.problem("%s cannot be converted to %s: %s", c.Source, c.Type, why)
				continue
			}
			from.text, from.carried = datacompare.ValuesOf(from.column.Type, from.column.Type), true
			from.column.Type = engine.DataType{Kind: engine.KindText, EmptyNull: from.column.Type.EmptyNull}
			from.column.Tagged = false
		}
		p.limit(c)
		c.values = datacompare.ValuesOf(from.column.Type, c.to.Type)
		c.suffix = p.made.Collate(c.holds, c.folded, c.Key)
		if c.details.GetIdentity() != "" || p.numbered(c) {
			c.Identity = identities == 0 || !p.made.OneIdentity
			first := len(t.from.GetPrimaryKey()) > 0 && t.from.GetPrimaryKey()[0] == c.Source
			sole := first && len(t.from.GetPrimaryKey()) == 1
			if !p.made.Numbers(c.holds) || p.made.SoleIdentity && !sole || p.made.KeyIdentity && !first {
				c.Identity = false
			}
			if c.Identity {
				identities++
			} else {
				t.Left = append(t.Left, Left{Kind: "identity", Name: c.Source, Table: t.Source,
					Why: title(p.Target.DB) + " numbers no column of this type and place: it holds the numbers it had, and a new row must bring its own"})
			}
		}
		p.meaning(c)
		p.fallback(t, c)
	}
	return nil
}

// numbered reports a default that takes its number from a sequence, as PostgreSQL's serial does.
func (p *Plan) numbered(c *Column) bool {
	e := p.parse(c.details.GetDefaultValue(), nil)
	return e != nil && e.uncast().op == opSequence
}

func (p *Plan) parse(text string, columns []string) *expr {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	e := p.Source.DB.Info().Engine
	return parse(text, columns, e == dbselectv1.Engine_ENGINE_MYSQL || e == dbselectv1.Engine_ENGINE_MARIADB)
}

// meaning says what a value means otherwise in its new type.
func (p *Plan) meaning(c *Column) {
	note := func(format string, args ...any) { c.Notes = append(c.Notes, fmt.Sprintf(format, args...)) }
	from, to := c.from.t, c.holds
	switch {
	case c.keep || c.from.carried && c.from.text == nil:
	case from.Kind == engine.KindInstant && to.Kind == engine.KindTimestamp:
		note("%s holds no time zone: each value is the same moment, in UTC.", c.Type)
	case from.Zoned && to.Kind == engine.KindInstant && !to.Zoned:
		note("%s keeps no offset: each value stays the same moment.", c.Type)
	case from.Kind == engine.KindTimestamp && to.Kind == engine.KindInstant:
		note("Each value is taken as a moment in UTC, since the source says no time zone.")
	case c.from.text != nil:
		note("%s has no type for it: each value is kept as its text.", title(p.Target.DB))
	case from.Kind == engine.KindText && to.Kind == engine.KindText && len(from.Labels) > 0 && len(to.Labels) == 0:
		note("The values it may have are held by a check.")
	}
}

// remain lists what belongs to no table converted, and to one that is.
func (p *Plan) remain(remains []engine.Remainder, snapshot *engine.SchemaSnapshot) {
	for _, r := range remains {
		why := "dbSelect converts tables: its source is here to make it again by hand"
		if r.Kind == "sequence" {
			why = "no column is numbered by it"
		}
		why = cmp.Or(r.Why, why)
		left := Left{Kind: r.Kind, Name: r.Name, Table: r.Table, Why: why, Source: r.Source}
		if r.Table != "" {
			if t := p.table(p.Source.Schema, r.Table); t != nil {
				t.Left = append(t.Left, left)
				continue
			}
			if slices.ContainsFunc(snapshot.Relations, func(d *dbselectv1.RelationDetails) bool { return d.GetName() == r.Table && isTable(d) }) {
				// Its table stays behind too.
				continue
			}
		}
		p.Left = append(p.Left, left)
	}
	p.Left = append(p.Left, Left{Kind: "grants", Name: p.Source.Schema, Why: "a login of the target gets its rights from you"})
	divided := map[string]string{}
	for _, of := range p.parts {
		if of.Schema == p.Source.Schema {
			divided[of.Table] = of.Key
		}
	}
	for _, t := range p.Tables {
		if key, ok := divided[t.Source]; ok {
			t.Left = append(t.Left, Left{Kind: "partitions", Name: t.Source, Table: t.Source, Why: "every row goes into one table", Source: "PARTITION BY " + key})
		}
	}
}

// compare says how text compares otherwise in the target.
func (p *Plan) compare() {
	if i := slices.IndexFunc(p.Tables, func(t *Table) bool { return t.data.Unsure != "" }); i >= 0 {
		p.Notes = append(p.Notes, "In the source, "+p.Tables[i].data.Unsure+".")
	}
	folds, keeps := 0, 0
	for _, t := range p.Tables {
		for _, c := range t.copied() {
			if c.from.t.Kind != engine.KindText || c.holds.Kind != engine.KindText {
				continue
			}
			if c.folded {
				folds++
			} else {
				keeps++
			}
		}
	}
	if folds > 0 && !p.made.FoldsCase {
		p.Notes = append(p.Notes, fmt.Sprintf(
			"%s takes no notice of case in %s, and %s does: a search that found Smith and smith will find one, and a unique key may now take both.",
			title(p.Source.DB), columnsOf(folds), title(p.Target.DB)))
	}
	if keeps > 0 && !p.made.KeepsCase {
		p.Notes = append(p.Notes, fmt.Sprintf("%s takes no notice of case where %s does.", title(p.Target.DB), title(p.Source.DB)))
	}
}

func columnsOf(n int) string {
	if n == 1 {
		return "1 column of text"
	}
	return fmt.Sprintf("%d columns of text", n)
}
