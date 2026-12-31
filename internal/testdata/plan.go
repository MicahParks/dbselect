package testdata

import (
	"context"
	"encoding/hex"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/convert"
	"github.com/MicahParks/dbselect/internal/engine"
)

const (
	usualRows  = 100
	sampleRows = 10
	// mostRows is the most a table is filled with at once.
	mostRows = 1_000_000_000
)

// Plan is a recipe over a schema as it stands.
type Plan struct {
	// Tables are every one of the schema, and Order those filled, a parent before those that point at it.
	Tables, Order []*Table
	Today         string

	facts  *Facts
	look   *look
	recipe Recipe
	today  int64
	// most is the rows each table is tried with, 0 for all of them.
	most uint64
	// late are the keys set once every table has its rows, and deferred is one the database checks at the commit.
	late     []*link
	deferred bool
}

type Table struct {
	Name          string
	Filled        bool
	Rows          uint64
	PerParent     *PerParent
	Held          uint64
	HeldEstimated bool
	Parents       []Parent
	Triggers      []string
	UnreadChecks  []string
	Columns       []*Column
	// Samples are the first rows, NULL as nil.
	Samples [][][]byte
	Refusal string
	Problem *Problem
	Notes   []string

	facts   *tableFacts
	plan    *Plan
	spec    TableSpec
	base    uint64
	links   []*link
	oneNull bool
}

// Parent is a foreign key of a table.
type Parent struct {
	ForeignKey, Schema, Table string
	Columns                   []string
	Filled                    bool
	Held                      uint64
	HeldEstimated             bool
}

type Column struct {
	Name, Type       string
	Kind             Kind
	Nullable         bool
	Key, Unique      bool
	References       string
	DatabaseFills    string
	HasDefault       bool
	Generator, Guess Generator
	Null, GuessNull  uint32
	Problem          *Problem
	Notes            []string

	table    *Table
	engine   dbselectv1.Engine
	declared string
	data     engine.DataColumn
	typed    engine.ColumnType
	places   int
	// least and most are the characters a text holds.
	least, most int
	ruled       ruled
	// keys are the links the column is part of, and link the one that fills it, at its place there.
	keys  []*link
	link  *link
	place int
	// owned is a column a sequence of its own numbers, and numbered one the database must number itself.
	owned, numbered bool
	// top is the highest number there, and picks the values of another table's column.
	top      int64
	picks    [][][]byte
	position *position
	made     made
	source   source
	kept     bool
}

// ruled is what the table's checks ask of a column.
type ruled struct {
	json     bool
	in       []string
	from, to *int64
	not      []int64
	after    string
}

// NewPlan plans a recipe with the reader open gives, which is asked for only where the facts do not say yet.
func NewPlan(ctx context.Context, facts *Facts, open func(ctx context.Context) (engine.DataReader, error), recipe Recipe, sampled []string) (*Plan, error) {
	l := &look{d: facts.DB.DataDialect(), e: facts.DB.Info().Engine, seen: facts.seen, kept: plannedKept}
	p, err := facts.reading(ctx, open, l, recipe)
	if err != nil {
		return nil, err
	}
	for _, t := range p.Tables {
		if slices.Contains(sampled, t.Name) {
			t.sample()
		}
	}
	return p, nil
}

const (
	youngWait  = time.Second
	youngTries = 10
)

// reading plans with a reader of its own, and with another where a table was made too short a time before the first.
func (f *Facts) reading(ctx context.Context, open func(ctx context.Context) (engine.DataReader, error), l *look, recipe Recipe) (*Plan, error) {
	for try := 1; ; try++ {
		var held engine.DataReader
		l.open = func(ctx context.Context) (r reader, err error) {
			if held == nil {
				held, err = open(ctx)
			}
			return held, err
		}
		p, err := compile(ctx, f, l, recipe, 0)
		if held != nil {
			held.Close()
		}
		if err == nil || f.rules.Young == nil || !f.rules.Young(err) || try == youngTries {
			return p, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(youngWait):
		}
	}
}

func compile(ctx context.Context, facts *Facts, l *look, recipe Recipe, most uint64) (*Plan, error) {
	p := &Plan{facts: facts, look: l, recipe: recipe, most: most}
	if recipe.Today == "" {
		p.recipe.Today = time.Now().Format(dayText)
	}
	var err error
	if p.today, err = readDay(p.recipe.Today); err != nil {
		return nil, planError("the recipe's day can't be read: %s", err)
	}
	p.Today = p.recipe.Today
	for _, tf := range facts.tables {
		t := &Table{Name: tf.name, facts: tf, plan: p, Triggers: tf.data.Triggers, Refusal: tf.refusal, oneNull: facts.rules.OneNull}
		if i := slices.IndexFunc(recipe.Tables, func(s TableSpec) bool { return s.Table == tf.name }); i >= 0 {
			t.spec = recipe.Tables[i]
			t.Filled = !t.spec.LeftOut && t.Refusal == ""
		}
		p.Tables = append(p.Tables, t)
	}
	for _, t := range p.Tables {
		if err := t.count(ctx, l); err != nil {
			return nil, err
		}
		t.columns()
	}
	for _, t := range p.Tables {
		t.link()
	}
	for _, t := range p.Tables {
		t.choose()
	}
	p.order()
	for _, t := range p.Order {
		if err := t.rows(ctx); err != nil {
			return nil, err
		}
	}
	for _, t := range p.Order {
		// A parent's values are settled before a key that points at them is.
		if err := t.sources(ctx); err != nil {
			return nil, err
		}
		if err := t.unique(ctx); err != nil {
			return nil, err
		}
	}
	return p, nil
}

// table is the plan's own of a name, nil where it is not filled.
func (p *Plan) table(schema, name string) *Table {
	if schema != "" && schema != p.facts.Schema {
		return nil
	}
	i := slices.IndexFunc(p.Tables, func(t *Table) bool { return t.Name == name })
	if i < 0 {
		return nil
	}
	return p.Tables[i]
}

// Problems counts what keeps the plan from being filled.
func (p *Plan) Problems() []string {
	var out []string
	for _, t := range p.Tables {
		if !t.Filled {
			continue
		}
		if t.Problem != nil {
			out = append(out, t.Name+": "+t.Problem.Message)
		}
		for _, c := range t.Columns {
			if c.Problem != nil {
				out = append(out, t.Name+"."+c.Name+": "+c.Problem.Message)
			}
		}
	}
	return out
}

func (t *Table) count(ctx context.Context, l *look) (err error) {
	if !t.Filled && t.facts.data.Rows > 0 {
		t.Held, t.HeldEstimated = uint64(t.facts.data.Rows), true
		return nil
	}
	t.Held, t.HeldEstimated, err = l.count(ctx, t.facts)
	t.base = t.Held
	return err
}

func (t *Table) column(name string) *Column {
	i := slices.IndexFunc(t.Columns, func(c *Column) bool { return c.Name == name })
	if i < 0 {
		return nil
	}
	return t.Columns[i]
}

var kinds = map[engine.DataKind]Kind{
	engine.KindText: KindText, engine.KindNumber: KindNumber, engine.KindFloat: KindNumber, engine.KindBool: KindBoolean,
	engine.KindDate: KindDate, engine.KindTime: KindTime, engine.KindTimestamp: KindMoment, engine.KindInstant: KindMoment,
	engine.KindUUID: KindUUID, engine.KindJSON: KindJSON, engine.KindBytes: KindBytes,
}

func (t *Table) columns() {
	for i, dc := range t.facts.data.Columns {
		d, ct := t.facts.rel.GetColumns()[i], t.facts.types[i]
		c := &Column{
			Name: dc.Name, Type: d.GetDataType(), Nullable: dc.Nullable, HasDefault: d.GetDefaultValue() != "", table: t,
			engine: t.plan.look.e, declared: d.GetDataType(), data: dc, typed: ct, owned: t.facts.owned[dc.Name],
			Key: slices.Contains(t.facts.rel.GetPrimaryKey(), dc.Name),
		}
		if dc.Base != "" {
			c.declared = dc.Base
		}
		if c.Kind = kinds[dc.Type.Kind]; c.Kind == 0 {
			if c.Kind = KindOwn; dc.Tagged || ct.Labels != nil {
				c.Kind = KindText
			}
		}
		if c.Kind == KindNumber {
			switch {
			case ct.Kind == engine.KindFloat, ct.Scale == engine.AnyScale:
				c.places = 2
			default:
				c.places = max(ct.Scale, 0)
			}
		}
		if m := bitsOf.FindStringSubmatch(c.declared); m != nil && c.Kind == KindNumber {
			if n, err := strconv.Atoi(m[1]); err == nil && n < 63 {
				to := int64(1)<<n - 1
				c.ruled.to = &to
			}
		}
		if write := writes[c.engine][dc.Type.Own]; write.to != nil {
			c.data.Read, c.data.Write = write.from, write.to
		}
		if c.Kind == KindText {
			if c.most = ct.Length; ct.Bytes > 0 && (c.most == 0 || ct.Bytes < c.most) {
				c.most = ct.Bytes
			}
		}
		c.Unique = slices.ContainsFunc(t.facts.uniques, func(key []string) bool { return len(key) == 1 && key[0] == c.Name })
		c.numbered = t.facts.called[c.Name] || c.owned && dc.Fixed != "" && t.facts.data.NoInsert != ""
		switch {
		case dc.Computed != "":
			c.DatabaseFills = "generated"
		case t.facts.called[c.Name]:
			c.DatabaseFills = "its sequence"
		case c.numbered:
			c.DatabaseFills = "identity"
		}
		t.Columns = append(t.Columns, c)
	}
	for _, k := range t.facts.checks {
		if c := t.folded(jsonOf(k.text)); c != nil {
			c.ruled.json = true
			continue
		}
		if !k.read || !t.rule(k.rules) {
			t.UnreadChecks = append(t.UnreadChecks, k.text)
		}
	}
}

// folded is a column by a name whose case may be the database's.
func (t *Table) folded(name string) *Column {
	i := slices.IndexFunc(t.Columns, func(c *Column) bool { return strings.EqualFold(c.Name, name) })
	if i < 0 {
		return nil
	}
	return t.Columns[i]
}

// rule keeps what a check asks, and is false where a generator cannot be held to it.
func (t *Table) rule(rules []convert.Rule) bool {
	all := true
	for _, r := range rules {
		c := t.column(r.Column)
		if c == nil {
			return false
		}
		switch {
		case r.Length:
			n, err := scaled(strings.Join(r.Values, ""), 0)
			if err != nil || c.Kind != KindText {
				all = false
				continue
			}
			switch r.Op {
			case "=":
				c.least, c.most = int(n), int(n)
			case ">", ">=":
				c.least = int(n)
				if r.Op == ">" {
					c.least++
				}
			case "<", "<=":
				if r.Op == "<" {
					n--
				}
				if c.most == 0 || int(n) < c.most {
					c.most = int(n)
				}
			}
		case r.Other != "":
			other := t.column(r.Other)
			switch {
			case other == nil || (c.unit() == unitNumber) != (other.unit() == unitNumber) || c.Kind == KindText || other.Kind == KindText:
				all = false
			case r.Op == ">" || r.Op == ">=":
				c.ruled.after = other.Name
			case r.Op == "<" || r.Op == "<=":
				other.ruled.after = c.Name
			default:
				all = false
			}
		case r.Op == "IN" || r.Op == "=":
			c.ruled.in = r.Values
		case r.Op == "IS NOT NULL":
			c.Nullable = false
		case r.Op == "<>" && c.Kind == KindText:
		case c.Kind == KindNumber || c.dated():
			n, err := c.limit(strings.Join(r.Values, ""))
			if err != nil {
				all = false
				continue
			}
			switch r.Op {
			case ">":
				n++
				c.ruled.from = &n
			case ">=":
				c.ruled.from = &n
			case "<":
				n--
				c.ruled.to = &n
			case "<=":
				c.ruled.to = &n
			case "<>":
				c.ruled.not = append(c.ruled.not, n)
			}
		default:
			all = false
		}
	}
	return all
}

func (c *Column) limit(text string) (int64, error) {
	switch c.Kind {
	case KindDate:
		return readDay(text)
	case KindMoment:
		return readMoment(text, false)
	}
	return scaled(text, c.places)
}

// clamp holds a guess to what the column's type and its checks take.
func (c *Column) clamp(t *Table, g *Generator) {
	switch {
	case (g.ID == genNumber || g.ID == genPrice) && c.Kind == KindNumber:
		from, err := scaled(g.From, c.places)
		to, also := scaled(g.To, c.places)
		low, high := c.bounds()
		if err != nil || also != nil {
			return
		}
		if from, to = max(from, low), min(to, high); from > to {
			if from = low; low < 0 && high >= 0 {
				from = 0
			}
			to = min(high, from+999)
		}
		if slices.Contains(c.ruled.not, from) {
			from++
		}
		g.From, g.To = string(appendScaled(nil, from, c.places, true)), string(appendScaled(nil, to, c.places, true))
	case (g.ID == genDate || g.ID == genMoment) && (c.ruled.from != nil || c.ruled.to != nil):
		unit := int64(1)
		if c.Kind == KindMoment {
			unit = day
		}
		from, to := (t.plan.today-int64(max(g.LastDays, 1)))*unit, t.plan.today*unit
		if g.LastDays == 0 && g.From != "" {
			var p *Problem
			if from, to, p = span(*g, func(text string, _ bool) (int64, error) { return c.limit(text) }); p != nil {
				return
			}
		}
		if c.ruled.from != nil {
			from = max(from, *c.ruled.from)
		}
		if c.ruled.to != nil {
			to = min(to, *c.ruled.to)
		}
		if from > to {
			if c.ruled.from != nil && c.ruled.to == nil {
				to = from + 365*unit
			} else {
				from = to - 365*unit
			}
		}
		g.LastDays = 0
		show := appendDay
		if c.Kind == KindMoment {
			show = appendMoment
		}
		g.From, g.To = string(show(nil, from)), string(show(nil, to))
	}
}

// followed are the columns a generator names.
func (t *Table) followed(g Generator) []*Column {
	var out []*Column
	for _, name := range g.Follows {
		if c := t.column(name); c != nil && c.DatabaseFills == "" {
			out = append(out, c)
		}
	}
	return out
}

// choose puts a generator to each column: the recipe's, or the guess.
func (t *Table) choose() {
	guessed := map[*Column]bool{}
	for _, c := range t.Columns {
		if c.DatabaseFills != "" {
			continue
		}
		c.Guess, c.GuessNull = t.guess(c, t.plan.today)
		if other := t.column(c.ruled.after); other != nil && other.DatabaseFills == "" && c.Guess.ID != genKey && c.ruled.in == nil {
			c.Guess = Generator{ID: genLater, Follows: []string{other.Name}}
		}
		c.Generator, c.Null = c.Guess, c.GuessNull
		guessed[c] = true
		if i := slices.IndexFunc(t.spec.Columns, func(s ColumnSpec) bool { return s.Column == c.Name }); i >= 0 {
			if s := t.spec.Columns[i]; s.Generator != nil {
				c.Generator, guessed[c] = *s.Generator, false
			}
			if s := t.spec.Columns[i]; s.Null != nil && c.Nullable {
				c.Null = min(*s.Null, 100)
			}
		}
	}
	for _, c := range t.Columns {
		if c.DatabaseFills != "" {
			continue
		}
		t.lead(&c.Guess, c)
		t.lead(&c.Generator, c)
	}
	for _, c := range t.Columns {
		if around := t.follows(c, map[*Column]bool{}); !around {
			continue
		}
		if guessed[c] {
			c.Generator = t.byKind(c)
			c.clamp(t, &c.Generator)
			c.Guess = c.Generator
			continue
		}
		c.Problem = setting("follows", "%s is made from a column that is made from it.", c.Name)
		c.Generator.Follows = nil
	}
	for c, guess := range guessed {
		switch {
		case !guess:
		case c.Generator.ID == genDefault:
			c.Notes = append(c.Notes, fmt.Sprintf("No generator makes a value of %s, so every row gets the column's default.", c.Type))
		case c.Generator.ID == genNull:
			c.Notes = append(c.Notes, fmt.Sprintf("No generator makes a value of %s, so every row leaves it NULL.", c.Type))
		}
	}
	for _, c := range t.Columns {
		if c.Kind != KindNumber || c.typed.Kind == engine.KindFloat || c.typed.Scale != engine.AnyScale {
			continue
		}
		// A number that keeps any digits is given as many as its range has.
		switch {
		case c.owned || c.numbered || c.Key || c.Generator.ID == genSequence:
			c.places = 0
		case c.Generator.ID == genNumber:
			c.places = max(len(after(c.Generator.From, ".")), len(after(c.Generator.To, ".")))
		}
	}
	for _, l := range t.links {
		l.active = !slices.ContainsFunc(l.columns, func(c *Column) bool { return c.Generator.ID != genKey })
	}
}

// follows reports a column that comes to itself by the columns it is made from.
func (t *Table) follows(c *Column, seen map[*Column]bool) bool {
	if seen[c] {
		return true
	}
	seen[c] = true
	for _, other := range t.followed(c.Generator) {
		if t.follows(other, seen) {
			return true
		}
	}
	delete(seen, c)
	return false
}

// lead gives an email, a username, or a full name the row's own names, and a slug its title, where the generator says
// none.
func (t *Table) lead(g *Generator, c *Column) {
	if len(g.Follows) > 0 || g.ID != genEmail && g.ID != genUsername && g.ID != genFullName && g.ID != genSlug {
		return
	}
	of := func(ids ...string) []string {
		var out []string
		for _, id := range ids {
			for _, other := range t.Columns {
				if other != c && other.Generator.ID == id && !strings.Contains(spelled(other.Name), "middle") {
					out = append(out, other.Name)
					break
				}
			}
		}
		return out
	}
	if g.ID == genSlug {
		if names := of(genTitle, "product", "category", "company"); len(names) > 0 {
			g.Follows = names[:1]
		}
		return
	}
	if names := of("first_name", "last_name"); len(names) > 0 {
		g.Follows = names
	} else if names = of(genFullName); len(names) > 0 && g.ID != genFullName {
		g.Follows = names
	}
}

func (t *Table) rows(ctx context.Context) error {
	t.Rows = usualRows
	if t.spec.Rows != nil {
		t.Rows = *t.spec.Rows
	}
	t.PerParent = t.spec.PerParent
	if each := t.PerParent; each != nil {
		i := slices.IndexFunc(t.links, func(l *link) bool { return l.name == each.ForeignKey })
		switch {
		case i < 0:
			t.Problem = problem("%s has no foreign key %q to count its rows by.", t.Name, each.ForeignKey)
			return nil
		case each.From > each.To:
			t.Problem = problem("From is after To.")
			return nil
		case !t.links[i].active || t.links[i].self || t.links[i].late || t.links[i].deferred:
			t.Problem = problem("%s can't count its rows by %s.", t.Name, each.ForeignKey)
			return nil
		}
		l := t.links[i]
		if err := l.read(ctx); err != nil {
			return err
		}
		stream := streamOf(t.plan.recipe.Seed, t.Name, "rows", l.name)
		if l.size() > mostRows {
			t.Problem = problem("%s has more rows than dbSelect counts by.", l.toName)
			return nil
		}
		layout := perParentOf(stream, uint64(each.From), uint64(each.To), l.size())
		l.layout, t.Rows = layout, layout.rows
		if t.Rows == 0 {
			t.Problem = problem("%s holds no row to count by, or none of them is given one.", l.toName)
		}
	}
	switch {
	case t.Problem != nil:
	case t.Rows == 0:
		t.Problem = problem("%s is to be given no row.", t.Name)
	case t.Rows > mostRows:
		t.Problem = problem("A table is filled with %d rows at most.", mostRows)
		t.Problem.Most = mostRows
	}
	if t.plan.most > 0 {
		t.Rows = min(t.Rows, t.plan.most)
	}
	return nil
}

// sources makes what writes each column, which its unique keys then hold apart.
func (t *Table) sources(ctx context.Context) error {
	l := t.plan.look
	for _, link := range t.links {
		if !link.active {
			continue
		}
		if err := link.read(ctx); err != nil {
			return err
		}
	}
	if err := t.share(); err != nil {
		return err
	}
	for _, c := range t.Columns {
		if c.numbered || c.Generator.ID == genSequence && c.Generator.Start == "" || c.Generator.ID == genPosition {
			if c.Kind == KindNumber && t.Held > 0 {
				top, err := l.highest(ctx, t.facts, c.Name, c.places)
				if err != nil {
					return err
				}
				c.top = top
			}
		}
		if c.numbered {
			// Its numbers are read back once they are given: these are what they are likely to be.
			m, _ := c.sequence(t, Generator{ID: genSequence})
			c.source = m.source
			c.made = made{apart: true, skip: true}
			continue
		}
		if c.DatabaseFills != "" || c.Problem != nil {
			continue
		}
		g := c.Generator
		switch g.ID {
		case genKey:
			t.key(c)
			continue
		case genColumn:
			from := t.plan.facts.table(t.plan.facts.Schema, g.Table)
			if from == nil || from.column(g.Column) < 0 {
				if g.Table != "" && g.Column != "" {
					c.Problem = setting("table", "There is no %s.%s to pick from.", g.Table, g.Column)
					continue
				}
				break
			}
			var err error
			if c.picks, err = l.keys(ctx, from, []string{g.Column}, mostPicked); err != nil {
				return err
			}
		}
		m, p := t.build(c, g)
		if p != nil {
			c.Problem = p
			continue
		}
		if c.made, c.source = m, m.source; m.skip && t.referenced(c) {
			c.Problem = problem("Other tables of the plan point at %s, so dbSelect must know its values.", c.Name)
		}
		if c.data.Tagged {
			c.source = tagged{c.source}
		}
	}
	return nil
}

// referenced reports a column another table of the plan points at.
func (t *Table) referenced(c *Column) bool {
	return slices.ContainsFunc(t.plan.Order, func(other *Table) bool {
		return slices.ContainsFunc(other.links, func(l *link) bool {
			return l.active && l.to == t && slices.Contains(l.refs, c.Name)
		})
	})
}

func (t *Table) key(c *Column) {
	l := c.link
	switch {
	case l == nil:
		c.Problem = problem("%s references no table.", c.Name)
	case !l.active:
		c.Problem = problem("%s is one key with %s: point both at rows of %s, or neither.", c.Name, strings.Join(slices.DeleteFunc(slices.Clone(l.names), func(n string) bool { return n == c.Name }), " and "), l.toName)
	case l.size() == 0 && !l.self:
		if c.Nullable && !c.Key {
			c.Null = 100
			c.Notes = append(c.Notes, fmt.Sprintf("%s holds no row and is given none, so %s is NULL.", l.toName, c.Name))
			break
		}
		c.Problem = problem("%s is not in the plan and holds no row, so %s has nothing to point at.", l.toName, c.Name)
		if l.to != nil {
			c.Problem.AddTable = l.toName
		}
	}
	c.source = &linked{l, c.place}
}

// value is a column's own in a row, false for NULL.
func (c *Column) value(buf []byte, row uint64) ([]byte, bool) {
	if c.source == nil || c.empty(row) {
		return buf, false
	}
	return c.source.write(buf, row)
}

func (c *Column) empty(row uint64) bool {
	if c.Null == 0 || !c.Nullable {
		return false
	}
	stream := streamOf(c.table.plan.recipe.Seed, c.table.Name, "null", c.Name)
	if c.link != nil && c.link.active {
		stream = c.link.stream + golden
	}
	d := drawsOf(stream, row)
	return d.below(100) < uint64(c.Null)
}

func (c *Column) measure(row uint64) (int64, bool) {
	m, ok := c.source.(measured)
	if !ok || c.empty(row) {
		return 0, false
	}
	return m.measure(row)
}

// written are the columns an insert names.
func (t *Table) written() []*Column {
	return slices.DeleteFunc(slices.Clone(t.Columns), func(c *Column) bool { return c.DatabaseFills != "" || c.made.skip })
}

func (t *Table) sample() {
	if !t.Filled {
		return
	}
	for i := range min(t.Rows, sampleRows) {
		row := make([][]byte, len(t.Columns))
		for j, c := range t.Columns {
			if c.Problem != nil {
				continue
			}
			if v, ok := c.value(nil, t.base+i); ok {
				row[j] = c.shown(v)
			}
		}
		t.Samples = append(t.Samples, row)
	}
}

func (c *Column) shown(v []byte) []byte {
	switch {
	case c.data.Show != nil:
		return []byte(c.data.Show(v))
	case c.data.Type.Kind == engine.KindBytes:
		return []byte(`\x` + hex.EncodeToString(v))
	case v == nil:
		return []byte{}
	}
	return v
}

// quoted names several tables in a sentence.
func quoted(names []string) string {
	if len(names) < 3 {
		return strings.Join(names, " and ")
	}
	return strings.Join(names[:len(names)-1], ", ") + ", and " + names[len(names)-1]
}
