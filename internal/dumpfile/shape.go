package dumpfile

import (
	"context"
	"errors"
	"slices"
	"strings"
)

// ConstraintKind is what a Constraint is.
type ConstraintKind int

const (
	Unique ConstraintKind = iota
	ForeignKey
	Check
	Exclusion
)

// Constraint is a key or a check of a table beside its primary key.
type Constraint struct {
	Kind    ConstraintKind
	Name    string
	Columns []string
	// References names a foreign key's table, as the dump does, and To its columns.
	References Name
	To         []string
	// OnDelete and OnUpdate are a foreign key's actions, empty where it names none.
	OnDelete, OnUpdate string
	// Condition is a check's.
	Condition  string
	Definition string
}

// Name is a table's, with the database and the schema it is in.
type Name struct{ Database, Schema, Name string }

// Index is one made beside the table's keys. A column of it that is an expression, a prefix, or has an order of its
// own is that text, which is no column's name.
type Index struct {
	Name, Method string
	Columns      []string
	Include      []string
	Unique       bool
	Definition   string
}

// Attached is something else a dump makes on a table: a trigger, a rule, a policy.
type Attached struct{ Kind, Name, Definition string }

// Shape is what a dump says of a table beyond its columns' names and types.
type Shape struct {
	Constraints []Constraint
	Indexes     []Index
	Attached    []Attached
	// Defaults are those set after the table was made, Numbered the columns the database numbers, each as "always" or
	// "by default", Computed the text of those it computes, Updated those an update sets, and Folded those of text
	// that takes no notice of case, all by the column's name.
	Defaults, Numbered, Computed map[string]string
	Updated, Folded              map[string]bool
	// Lost is a table some of whose definitions were not kept.
	Lost bool
}

// ErrReading is a dump whose keys and indexes, which follow the rows, are still to be read.
var ErrReading = errors.New("the dump is still being read, and its keys and indexes come after its rows: try again once it is read")

// Read returns once nothing more of the dump will be read, and ErrStopped where its read was stopped.
func (d *Dump) Read(ctx context.Context) error {
	return d.wait(ctx, func() (bool, error) {
		if d.facts.Lists {
			return true, nil
		}
		if d.state == Stopped {
			return false, ErrStopped
		}
		return d.state != Reading, nil
	})
}

// Shape reads what the dump makes on the table, as far as it is read.
func (t *Table) Shape() *Shape {
	t.dump.mu.Lock()
	text := slices.Clone(t.text)
	t.dump.mu.Unlock()
	s := &shaper{table: t, Shape: &Shape{
		Defaults: map[string]string{}, Numbered: map[string]string{}, Computed: map[string]string{}, Updated: map[string]bool{}, Folded: map[string]bool{},
	}}
	for _, one := range text {
		if one == tooMany {
			s.Lost = true
			continue
		}
		one = strings.TrimSuffix(one, ";")
		s.words = s.over(one)
		s.statement(one)
	}
	return s.Shape
}

type shaper struct {
	*Shape
	*words
	table *Table
}

func (s *shaper) over(text string) *words {
	return &words{text: []byte(text), dialect: s.table.dump.sql, escapes: s.table.dump.sql == mysql}
}

func (s *shaper) mysql() bool { return s.dialect == mysql }

// place is a name where the table's own schema is meant by one that names none.
func (s *shaper) place(names []string) Name {
	if len(names) == 0 {
		return Name{}
	}
	database, schema, name := s.table.dump.place(names, &state{database: s.table.Database, schema: s.table.Schema})
	return Name{database, schema, name}
}

func (s *shaper) statement(text string) {
	unique := false
	switch first := s.next(); {
	case first.is("ALTER"):
		for t := s.next(); t.kind != noToken && !t.is("TABLE"); t = s.next() {
		}
		s.take("IF", "EXISTS")
		s.take("ONLY")
		s.names()
		s.actions()
		return
	case !first.is("CREATE"):
		return
	}
	for t := s.next(); t.kind != noToken; t = s.next() {
		switch {
		case t.is("UNIQUE"):
			unique = true
		case t.is("TABLE"):
			s.create()
			return
		case t.is("INDEX"):
			s.index(text, unique)
			return
		case t.is("TRIGGER"), t.is("RULE"), t.is("POLICY"):
			s.take("IF", "NOT", "EXISTS")
			names := s.names()
			if len(names) == 0 {
				return
			}
			kind := strings.ToLower(t.text)
			if kind == "policy" {
				kind = "row security policy"
			}
			s.Attached = append(s.Attached, Attached{Kind: kind, Name: names[len(names)-1], Definition: text + ";"})
			return
		}
	}
}

// parts are the texts between the commas that stand in no parentheses, up to the parenthesis that ends them.
func (s *shaper) parts() (out []string) {
	from, to := s.here(), s.here()
	add := func() {
		if text := strings.TrimSpace(string(s.text[from:to])); text != "" {
			out = append(out, text)
		}
	}
	for {
		t := s.peek()
		switch {
		case t.kind == noToken || t.mark(")"):
			add()
			s.next()
			return out
		case t.mark(","):
			add()
			s.next()
			from, to = s.here(), s.here()
		case t.mark("("):
			s.skipGroup()
			to = s.at
		default:
			s.next()
			to = t.to
		}
	}
}

func (s *shaper) create() {
	s.take("IF", "NOT", "EXISTS")
	s.names()
	for t := s.peek(); t.kind != noToken && !t.mark("("); t = s.peek() {
		s.next()
	}
	if s.next().kind == noToken {
		return
	}
	items := s.parts()
	folds := false
	if s.mysql() {
		folds = s.collation(s.words)
	}
	outer := s.words
	for _, item := range items {
		s.words = s.over(item)
		if !s.constraint(item, "") {
			s.column(item, folds)
		}
	}
	s.words = outer
}

// collation reports a table's default, or a column's own, that takes no notice of case. MySQL's own default does not.
func (s *shaper) collation(w *words) bool {
	folds := true
	for t := w.next(); t.kind != noToken; t = w.next() {
		switch {
		case t.is("COLLATE"):
			if w.peek().mark("=") {
				w.next()
			}
			return folding(w.next().text)
		case t.is("CHARSET") || t.is("SET"):
			if w.peek().mark("=") {
				w.next()
			}
			folds = !strings.EqualFold(w.peek().text, "binary")
		}
	}
	return folds
}

func folding(collation string) bool { return strings.HasSuffix(strings.ToLower(collation), "_ci") }

// list reads the columns in the parentheses that are next. One that is more than a name is its text.
func (s *shaper) list() []string {
	if !s.peek().mark("(") {
		return nil
	}
	s.next()
	parts := s.parts()
	for i, part := range parts {
		w := s.over(part)
		if t := w.next(); t.name() && w.peek().kind == noToken {
			parts[i] = valid([]byte(t.text))
		} else if t.name() && w.take("ASC") && w.peek().kind == noToken {
			parts[i] = valid([]byte(t.text))
		}
	}
	return parts
}

// constraint reads an item that is a key, a check, or an index, and is false for a column.
func (s *shaper) constraint(text, name string) bool {
	first := s.peek()
	if first.kind != wordToken {
		return false
	}
	named := func() string {
		if t := s.peek(); t.name() && !t.is("USING") {
			s.next()
			return valid([]byte(t.text))
		}
		return ""
	}
	switch strings.ToUpper(first.text) {
	case "CONSTRAINT":
		s.next()
		if t := s.peek(); t.kind == nameToken || !t.is("FOREIGN") && !t.is("UNIQUE") && !t.is("CHECK") && !t.is("PRIMARY") {
			name = named()
		}
		return s.constraint(text, name)
	case "PRIMARY", "LIKE", "PERIOD":
		return true
	case "EXCLUDE":
		s.Constraints = append(s.Constraints, Constraint{Kind: Exclusion, Name: name, Definition: text})
		return true
	case "UNIQUE":
		s.next()
		if s.mysql() {
			_ = s.take("KEY") || s.take("INDEX")
			if own := named(); own != "" {
				name = own
			}
			s.method()
			columns := s.list()
			if !slices.ContainsFunc(columns, func(c string) bool { return !s.has(c) }) {
				s.Constraints = append(s.Constraints, Constraint{Kind: Unique, Name: name, Columns: columns, Definition: text})
			} else {
				s.Indexes = append(s.Indexes, Index{Name: name, Method: "btree", Columns: columns, Unique: true, Definition: text})
			}
			return true
		}
		if s.take("NULLS", "NOT", "DISTINCT") {
			s.Indexes = append(s.Indexes, Index{Name: name, Method: "nulls not distinct", Columns: s.list(), Unique: true, Definition: text})
			return true
		}
		s.Constraints = append(s.Constraints, Constraint{Kind: Unique, Name: name, Columns: s.list(), Definition: text})
		return true
	case "FOREIGN":
		s.next()
		s.take("KEY")
		if own := named(); name == "" {
			name = own
		}
		c := Constraint{Kind: ForeignKey, Name: name, Columns: s.list(), Definition: text}
		s.take("REFERENCES")
		s.reference(&c)
		s.Constraints = append(s.Constraints, c)
		return true
	case "CHECK":
		s.next()
		s.Constraints = append(s.Constraints, Constraint{Kind: Check, Name: name, Condition: s.condition(), Definition: text})
		return true
	case "KEY", "INDEX", "FULLTEXT", "SPATIAL":
		if !s.mysql() {
			return false
		}
		s.next()
		method := "btree"
		if first.is("FULLTEXT") || first.is("SPATIAL") {
			method = strings.ToLower(first.text)
			_ = s.take("KEY") || s.take("INDEX")
		}
		i := Index{Name: named(), Method: method, Definition: text}
		if own := s.method(); own != "" {
			i.Method = own
		}
		i.Columns = s.list()
		s.Indexes = append(s.Indexes, i)
		return true
	}
	return false
}

func (s *shaper) has(column string) bool {
	return slices.ContainsFunc(s.table.Columns, func(c Column) bool { return c.Name == column })
}

func (s *shaper) method() string {
	if s.take("USING") {
		return strings.ToLower(s.next().text)
	}
	return ""
}

// condition is what is in the parentheses that are next.
func (s *shaper) condition() string {
	if !s.peek().mark("(") {
		return ""
	}
	return strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(s.skipGroup(), "("), ")"))
}

// reference reads what follows REFERENCES.
func (s *shaper) reference(c *Constraint) {
	c.References = s.place(s.names())
	c.To = s.list()
	if len(c.To) == 0 {
		if to := s.table.dump.find(c.References); to != nil {
			c.To = to.Key()
		}
	}
	for t := s.peek(); t.kind != noToken; t = s.peek() {
		if !s.take("ON") {
			s.next()
			continue
		}
		into := &c.OnDelete
		if s.next().is("UPDATE") {
			into = &c.OnUpdate
		}
		switch t := s.next(); {
		case t.is("SET"), t.is("NO"):
			*into = strings.ToUpper(t.text + " " + s.next().text)
		default:
			*into = strings.ToUpper(t.text)
		}
	}
}

// find is a table by its name.
func (d *Dump) find(n Name) *Table {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.byName[key(n.Database, n.Schema, n.Name)]
}

// column reads what a column's own text says beside its type.
func (s *shaper) column(text string, folds bool) {
	first := s.next()
	if !first.name() {
		return
	}
	name := valid([]byte(first.text))
	if s.mysql() {
		if s.has(name) && folds {
			s.Folded[name] = true
		}
		delete(s.Numbered, name)
	}
	constraint := ""
	for t := s.peek(); t.kind != noToken; t = s.peek() {
		if t.mark("(") {
			s.skipGroup()
			continue
		}
		s.next()
		switch {
		case t.is("CONSTRAINT"):
			constraint = s.next().text
		case t.is("COLLATE"):
			s.Folded[name] = folding(s.next().text)
			if !s.Folded[name] {
				delete(s.Folded, name)
			}
		case t.is("BINARY") && s.mysql():
			delete(s.Folded, name)
		case t.is("COMMENT") && s.mysql():
			s.next()
		case t.is("AUTO_INCREMENT"):
			s.Numbered[name] = "auto_increment"
		case t.is("UNIQUE"):
			s.take("KEY")
			s.Constraints = append(s.Constraints, Constraint{Kind: Unique, Name: constraint, Columns: []string{name}, Definition: text})
			constraint = ""
		case t.is("REFERENCES"):
			// MySQL reads one here and makes no key of it.
			c := Constraint{Kind: ForeignKey, Name: constraint, Columns: []string{name}, Definition: text}
			s.reference(&c)
			if !s.mysql() {
				s.Constraints = append(s.Constraints, c)
			}
			return
		case t.is("CHECK"):
			s.Constraints = append(s.Constraints, Constraint{Kind: Check, Name: constraint, Condition: s.condition(), Definition: text})
			constraint = ""
		case t.is("ON") && s.take("UPDATE"):
			s.Updated[name] = true
		case t.is("GENERATED"), t.is("AS"):
			s.generated(name, t.is("AS"))
		}
	}
}

// generated reads GENERATED … AS IDENTITY, or a computed column's expression.
func (s *shaper) generated(name string, as bool) {
	how := "always"
	if !as {
		if s.take("BY", "DEFAULT") {
			how = "by default"
		} else {
			s.take("ALWAYS")
		}
		if !s.take("AS") {
			return
		}
	}
	if s.take("IDENTITY") {
		s.Numbered[name] = how
		return
	}
	if text := s.condition(); text != "" {
		s.Computed[name] = text
	}
}

// actions reads an ALTER TABLE's, one or several.
func (s *shaper) actions() {
	outer := s.words
	for _, action := range s.parts() {
		s.words = s.over(action)
		switch first := s.next(); {
		case first.is("ADD"):
			if s.take("COLUMN") {
				continue
			}
			rest := strings.TrimSpace(action[s.here():])
			s.constraint(rest, "")
		case first.is("MODIFY"):
			s.take("COLUMN")
			rest := strings.TrimSpace(action[s.here():])
			w := s.over(rest)
			name := valid([]byte(w.next().text))
			folded := s.Folded[name]
			s.words = s.over(rest)
			s.column(rest, folded)
		case first.is("ALTER"):
			s.take("COLUMN")
			name := valid([]byte(s.next().text))
			switch {
			case s.take("SET", "DEFAULT"):
				s.Defaults[name] = strings.TrimSpace(action[s.here():])
			case s.take("ADD", "GENERATED"):
				s.generated(name, false)
			}
		}
	}
	s.words = outer
}

func (s *shaper) index(text string, unique bool) {
	s.take("CONCURRENTLY")
	s.take("IF", "NOT", "EXISTS")
	i := Index{Unique: unique, Method: "btree", Definition: text}
	if names := s.names(); len(names) > 0 {
		i.Name = names[len(names)-1]
	}
	for t := s.peek(); t.kind != noToken && !t.is("ON"); t = s.peek() {
		s.next()
	}
	s.next()
	s.take("ONLY")
	s.names()
	if method := s.method(); method != "" {
		i.Method = method
	}
	i.Columns = s.list()
	if s.take("INCLUDE") {
		i.Include = s.list()
	}
	if s.take("NULLS", "NOT", "DISTINCT") {
		i.Method = "nulls not distinct"
	}
	s.Indexes = append(s.Indexes, i)
}

// Declared is what a column's type is beneath one the dump makes: base is a domain's, and labels an enum's. Both are
// empty for a type of the database's own.
func (d *Dump) Declared(declared string) (base string, labels []string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.sql == mysql {
		return "", nil
	}
	find := func(declared string) (userType, string, bool) {
		name := bare(declared)
		if t, ok := d.types[strings.ReplaceAll(name, `"`, "")]; ok && !strings.HasSuffix(name, "]") {
			return t, strings.ReplaceAll(name, `"`, ""), true
		}
		return userType{}, "", false
	}
	for range 16 {
		t, name, ok := find(declared)
		switch {
		case !ok:
			return base, labels
		case t.kind == KindEnum:
			for _, o := range d.listed {
				if o.Kind == Enum && (strings.EqualFold(o.Schema+"."+o.Name, name) || strings.EqualFold(o.Name, name)) {
					return base, slices.Clone(o.Labels)
				}
			}
			return base, nil
		case t.base == "":
			return base, labels
		}
		base, declared = t.base, t.base
	}
	return base, labels
}

// InUTC reports a dump whose moments are written in UTC, or with their offset: MySQL's say so by a setting.
func (d *Dump) InUTC() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.sql == postgres || slices.ContainsFunc(d.items[Setting], func(i Item) bool {
		return strings.Contains(strings.ToUpper(i.Text), "TIME_ZONE") && strings.Contains(i.Text, "+00:00")
	})
}
