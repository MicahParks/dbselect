package dumpfile

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
)

const (
	// maxTables is the most a dump is opened with, and maxColumns the most of one that are read.
	maxTables  = 50_000
	maxColumns = 5_000
	// maxTaken is how many columns the tables may have in all that are another table's or a type's: a line makes a table
	// of any number of them.
	maxTaken = 2_000_000
	// maxHeld is how much of a dump's definitions is kept, in all: past it they are said to be too long.
	maxHeld = 64 << 20
	// maxItems is how many things of one kind are listed.
	maxItems = 500
	// maxObjects is the most views, routines, sequences, and types that are listed.
	maxObjects = 100_000
)

// tooMany is where a definition would be, once maxHeld are kept.
const tooMany = "-- Not kept: this dump's definitions are longer than dbSelect holds."

type Column struct {
	Name string
	// Type is as the dump declares it, empty where it does not.
	Type string
	Kind Kind
	// Generated is one a dump holds no values of.
	Generated bool
	NotNull   bool
	Default   string
	Comment   string
	hidden    bool
}

// ObjectKind is what an Object is.
type ObjectKind int

const (
	View ObjectKind = iota
	MaterializedView
	Routine
	Sequence
	Enum
)

// Object is something a dump defines that is no table: its text alone is read.
type Object struct {
	Kind                   ObjectKind
	Database, Schema, Name string
	// Arguments, Returns, and Language are a routine's, and Procedure that it is one.
	Arguments, Returns, Language string
	Procedure, Aggregate         bool
	Labels                       []string
	Line                         int64
	text                         []string
}

// Definition is the statements that make it, as the dump has them, its secrets hidden.
func (o *Object) Definition() string { return strings.Join(o.text, "\n\n") }

// ItemKind is what an Item is.
type ItemKind int

const (
	ClientCommand ItemKind = iota
	Setting
	Grant
	Comment
	NoRows
	Generated
	LargeObject
	Secret
	Definition
	Statement
	UnknownType
	UnknownBlock
	OddRow
	itemKinds
)

// Item is something in a dump that is no table's row, nor an object's definition.
type Item struct {
	Kind      ItemKind
	Line      int64
	Title     string
	Text      string
	Truncated bool
}

// note counts something met, and lists it where few of its kind have been.
func (d *Dump) note(kind ItemKind, line int64, title string, text []byte) {
	d.counts[kind]++
	if len(d.items[kind]) >= maxItems {
		return
	}
	shown := text[:min(len(text), shownText)]
	if kind != OddRow {
		shown, _ = redact(shown, d.sql, d.sql == mysql)
	}
	d.items[kind] = append(d.items[kind], Item{Kind: kind, Line: line, Title: title, Text: valid(shown), Truncated: len(text) > shownText})
}

func valid(b []byte) string { return strings.ToValidUTF8(string(b), "�") }

// hold is a definition's text where there is room for it.
func (d *Dump) hold(text []byte) string {
	if d.held += len(text); d.held > maxHeld {
		return tooMany
	}
	return valid(text) + ";"
}

// key names a table or an object: no part of a name holds a zero byte.
func key(database, schema, name string) string { return database + "\x00" + schema + "\x00" + name }

// place is a name's database, schema, and own part, as a dump that names less of them means it.
func (d *Dump) place(names []string, st *state) (database, schema, name string) {
	database = st.database
	n := len(names)
	name = names[n-1]
	if d.sql == mysql {
		if n > 1 {
			database = names[n-2]
		}
		return database, "", name
	}
	schema = st.schema
	if n > 1 {
		schema = names[n-2]
	}
	if n > 2 {
		database = names[n-3]
	}
	if schema == "" {
		schema = "public"
	}
	return database, schema, name
}

func (d *Dump) table(names []string, st *state) *Table {
	if len(names) == 0 {
		return nil
	}
	return d.byName[key(d.place(names, st))]
}

// statement takes in one that is not rows. It is called under the lock.
func (d *Dump) statement(text []byte, it item, st *state) error {
	d.statements++
	if len(text) == 0 {
		return nil
	}
	if it.long {
		d.note(Statement, it.line, "a statement longer than 16 MB", text)
		return nil
	}
	if d.sql == mysql {
		text = unwrap(text)
	}
	shown, secret := redact(text, d.sql, st.escapes)
	w := &words{text: text, dialect: d.sql, escapes: st.escapes}
	s := &statement{Dump: d, words: w, shown: shown, line: it.line, state: st, hidden: it.hidden}
	kind, title, err := s.read()
	if err != nil {
		return err
	}
	if secret {
		d.note(Secret, it.line, title, shown)
		return nil
	}
	if kind != nothing {
		d.note(kind, it.line, title, shown)
	}
	return nil
}

// unwrap takes a statement out of the comment that has only MySQL run it.
func unwrap(text []byte) []byte {
	if !bytes.HasPrefix(text, []byte("/*")) || !bytes.HasSuffix(text, []byte("*/")) || bytes.Count(text, []byte("/*")) > 1 {
		return text
	}
	inner := bytes.TrimLeft(text[2:len(text)-2], "M!")
	return bytes.TrimSpace(bytes.TrimLeft(inner, "0123456789"))
}

// nothing is a statement that is no item: it is a table's or an object's.
const nothing ItemKind = -1

type statement struct {
	*Dump
	*words
	shown  []byte
	line   int64
	state  *state
	hidden string
}

func (s *statement) read() (ItemKind, string, error) {
	first := s.next()
	switch strings.ToUpper(first.text) {
	case "CREATE":
		return s.create()
	case "ALTER":
		return s.alter(), "", nil
	case "GRANT", "REVOKE", "SECURITY":
		return Grant, "", nil
	case "COMMENT":
		s.comment()
		return Comment, "", nil
	case "SET", "USE", "RESET", "UNLOCK", "DROP", "BEGIN", "COMMIT", "START", "ANALYZE", "FLUSH", "CHANGE", "OPTIMIZE", "VACUUM", "END", "STOP", "PRAGMA":
		if first.is("UNLOCK") {
			// mysqldump holds a table's lock until its last row.
			s.settle(nil)
			s.awaited = nil
		}
		return Setting, "", nil
	case "LOCK":
		s.next()
		if t := s.table(s.names(), s.state); t != nil {
			t.reached = true
		}
		return Setting, "", nil
	case "REFRESH":
		return Definition, "", nil
	case "DO":
		if s.sql == postgres {
			return Definition, "", nil
		}
		if s.take("SETVAL") {
			s.next()
			s.onSequence(s.names())
		}
		return Setting, "", nil
	case "SELECT":
		return s.call(), "", nil
	case "INSTALL", "CALL", "EXEC", "EXECUTE", "PREPARE", "DEALLOCATE":
		return Definition, "", nil
	}
	return Statement, "", nil
}

// call is a function a dump calls to set something.
func (s *statement) call() ItemKind {
	names := s.names()
	if len(names) == 0 {
		return Statement
	}
	switch name := strings.ToLower(names[len(names)-1]); {
	case name == "set_config":
		return Setting
	case name == "setval":
		s.next()
		if t := s.next(); t.kind == stringToken {
			w := &words{text: []byte(t.text), dialect: s.sql}
			s.onSequence(w.names())
		} else if t.name() {
			s.onSequence([]string{t.text})
		}
		return Setting
	case strings.HasPrefix(name, "lo") && (strings.HasPrefix(name, "lo_") || name == "lowrite" || name == "loread"):
		return LargeObject
	}
	return Statement
}

func (s *statement) object(kind ObjectKind, names []string) *Object {
	if len(names) == 0 {
		return nil
	}
	return s.objects[fmt.Sprint(kind, "\x00", key(s.place(names, s.state)))]
}

// onSequence adds the statement to what the dump says of a sequence.
func (s *statement) onSequence(names []string) {
	if o := s.object(Sequence, names); o != nil && len(o.text) < 8 {
		o.text = append(o.text, s.hold(s.shown))
	}
}

func (s *statement) add(kind ObjectKind, names []string) *Object {
	if len(names) == 0 || len(s.listed) >= maxObjects {
		return nil
	}
	o := &Object{Kind: kind, Line: s.line}
	o.Database, o.Schema, o.Name = s.place(names, s.state)
	id := fmt.Sprint(kind, "\x00", key(o.Database, o.Schema, o.Name))
	o.text = []string{s.hold(s.shown)}
	if before := s.objects[id]; before != nil && kind != Routine {
		// mysqldump makes each view twice: a stand-in the tables after it may name, then itself.
		before.text, before.Line = o.text, o.Line
		return before
	}
	s.objects[id] = o
	s.listed = append(s.listed, o)
	return o
}

func (s *statement) ifNotExists() {
	s.take("IF", "NOT", "EXISTS")
}

func (s *statement) create() (ItemKind, string, error) {
	foreign, materialized, aggregate := false, false, false
	for range 48 {
		t := s.next()
		if t.kind == noToken {
			break
		}
		if t.kind != wordToken {
			continue
		}
		switch strings.ToUpper(t.text) {
		case "FOREIGN":
			foreign = true
		case "MATERIALIZED":
			materialized = true
		case "AGGREGATE":
			if s.sql == mysql {
				aggregate = true
				continue
			}
			s.routine().Aggregate = true
			return nothing, "", nil
		case "DATA", "ACCESS", "TEXT", "OPERATOR", "LANGUAGE", "CAST", "SCHEMA", "EXTENSION", "SERVER", "USER", "ROLE", "GROUP", "SUBSCRIPTION", "PUBLICATION",
			"STATISTICS", "COLLATION", "CONVERSION", "TRANSFORM", "TABLESPACE", "POLICY", "PACKAGE", "SPATIAL":
			return Definition, "", nil
		case "DATABASE":
			return Setting, "", nil
		case "TABLE":
			s.ifNotExists()
			if strings.HasPrefix(s.hidden, "50001") {
				// An older mysqldump's stand-in for a view.
				return Setting, "", nil
			}
			return nothing, "", s.createTable(foreign)
		case "VIEW":
			s.ifNotExists()
			kind := View
			if materialized {
				kind = MaterializedView
			}
			s.add(kind, s.names())
			return nothing, "", nil
		case "FUNCTION", "PROCEDURE":
			if s.sql == mysql {
				s.ifNotExists()
			}
			o := s.routine()
			o.Procedure, o.Aggregate = t.is("PROCEDURE"), aggregate
			return nothing, "", nil
		case "SEQUENCE":
			s.ifNotExists()
			s.add(Sequence, s.names())
			return nothing, "", nil
		case "TYPE", "DOMAIN":
			return s.userType(t.is("DOMAIN")), "", nil
		case "INDEX":
			s.indexes++
			s.onTable("ON")
			return nothing, "", nil
		case "TRIGGER":
			if s.onTable("ON") {
				return nothing, "", nil
			}
			return Definition, "", nil
		case "RULE":
			if s.onTable("TO") {
				return nothing, "", nil
			}
			return Definition, "", nil
		case "EVENT":
			if s.sql == postgres {
				return Definition, "", nil
			}
			s.ifNotExists()
			if o := s.add(Routine, s.names()); o != nil {
				o.Procedure, o.Language = true, "event"
			}
			return nothing, "", nil
		}
	}
	return Statement, "", nil
}

// onTable adds the statement to its table's, which is named after a word.
func (s *statement) onTable(word string) bool {
	for t := s.next(); t.kind != noToken; t = s.next() {
		if !t.is(word) {
			continue
		}
		s.take("ONLY")
		table := s.table(s.names(), s.state)
		if table == nil {
			return false
		}
		s.keepOn(table)
		return true
	}
	return false
}

func (s *statement) keepOn(t *Table) {
	if len(t.text) < 5000 {
		t.text = append(t.text, s.hold(s.shown))
	}
}

func (s *statement) routine() *Object {
	names := s.names()
	arguments := ""
	if s.peek().mark("(") {
		arguments = s.skipGroup()
		arguments = valid([]byte(strings.TrimSuffix(strings.TrimPrefix(arguments, "("), ")")))
	}
	o := &Object{}
	if len(names) > 0 {
		// Those of one name are told apart by what they take.
		names[len(names)-1] += "\x01" + arguments
		if made := s.add(Routine, names); made != nil {
			o = made
			o.Name, _, _ = strings.Cut(o.Name, "\x01")
		}
	}
	o.Arguments = arguments
	for range 64 {
		t := s.next()
		switch {
		case t.kind == noToken || t.kind == stringToken || t.is("BEGIN") || t.is("AS"):
			return o
		case t.is("RETURNS"):
			from := s.here()
			to := from
			for u := s.peek(); u.kind != noToken && !u.is("LANGUAGE") && !u.is("BEGIN") && !u.is("DETERMINISTIC") && !u.is("AS") && !u.is("NO") && !u.is("READS") && !u.is("CHARSET") && !u.is("RETURN") && to-from < 500; u = s.peek() {
				to = u.to
				s.next()
			}
			o.Returns = valid(s.text[from:to])
		case t.is("LANGUAGE"):
			o.Language = strings.ToLower(s.next().text)
		}
	}
	return o
}

func (s *statement) userType(domain bool) ItemKind {
	names := s.names()
	if len(names) == 0 {
		return Statement
	}
	t := userType{kind: KindOther}
	labels := []string(nil)
	s.take("AS")
	switch {
	case domain:
		from, to := s.here(), 0
		for u := s.peek(); u.kind != noToken && (to == 0 || !endsType(u, postgres)); u = s.peek() {
			to = u.to
			if s.next(); s.peek().mark("(") {
				s.skipGroup()
				to = s.at
			}
		}
		t.base = strings.TrimSpace(string(s.text[from:max(from, to)]))
	case s.take("ENUM"):
		t.kind, labels = KindEnum, []string{}
		for u := s.next(); u.kind != noToken && len(labels) < 10_000; u = s.next() {
			if u.kind == stringToken {
				labels = append(labels, u.text)
			}
		}
	case s.peek().mark("("):
		s.next()
		t.columns, _ = s.columns(nil)
	}
	if len(s.types) < maxObjects {
		_, schema, name := s.place(names, s.state)
		s.types[schema+"."+name] = t
		s.types[name] = t
		if strings.ToLower(schema+"."+name) != schema+"."+name {
			// A name in quotes keeps its case, and a type is looked up without them.
			s.types[strings.ToLower(schema+"."+name)] = t
		}
	}
	if labels != nil {
		if o := s.add(Enum, names); o != nil {
			o.Labels = labels
			return nothing
		}
	}
	return Definition
}

func (s *statement) alter() ItemKind {
	if s.take("DEFAULT", "PRIVILEGES") {
		return Grant
	}
	what := s.next()
	if what.is("FOREIGN") || what.is("MATERIALIZED") {
		what = s.next()
	}
	if bytes.Contains(s.text, []byte(" OWNER TO ")) && !bytes.Contains(s.text, []byte("$")) {
		return Grant
	}
	switch strings.ToUpper(what.text) {
	case "TABLE":
	case "SEQUENCE":
		s.onSequence(s.names())
		return nothing
	case "DATABASE", "SYSTEM":
		return Setting
	default:
		return Definition
	}
	s.take("ONLY")
	s.take("IF", "EXISTS")
	s.take("ONLY")
	t := s.table(s.names(), s.state)
	switch next := s.peek(); {
	case next.is("DISABLE") || next.is("ENABLE"):
		s.next()
		if s.take("KEYS") || s.take("TRIGGER") {
			return Setting
		}
	case next.is("ATTACH"):
		s.next()
		s.take("PARTITION")
		if part := s.table(s.names(), s.state); part != nil && t != nil && part != t {
			s.attach(t, part)
		}
	case next.is("INHERIT"):
	}
	if t == nil {
		return Statement
	}
	for u := s.next(); u.kind != noToken; u = s.next() {
		if u.is("PRIMARY") && s.peek().is("KEY") {
			s.next()
			t.PrimaryKey = s.keyColumns()
		}
	}
	s.keepOn(t)
	return nothing
}

// attach makes a table one of a partitioned table's parts: its rows are both's.
func (d *Dump) attach(parent, part *Table) {
	for up := parent; up != nil; up = up.parent {
		if up == part {
			return
		}
	}
	if part.parent == nil && !slices.Contains(parent.Parts, part) {
		part.parent = parent
		parent.Parts = append(parent.Parts, part)
	}
}

// keyColumns are those between the parentheses that are next. MySQL's may have a length, and an order.
func (s *statement) keyColumns() []string {
	var out []string
	for t := s.peek(); t.kind != noToken && !t.mark("("); t = s.peek() {
		s.next()
	}
	s.next()
	depth, first := 1, true
	for t := s.next(); t.kind != noToken && len(out) < 100; t = s.next() {
		switch {
		case t.mark("("):
			depth++
		case t.mark(")"):
			if depth--; depth == 0 {
				return out
			}
		case t.mark(","):
			first = true
		case first && t.name():
			out, first = append(out, t.text), false
		}
	}
	return nil
}

func (s *statement) comment() {
	if !s.take("ON") {
		return
	}
	what := s.next()
	names := s.names()
	if !s.take("IS") || len(names) == 0 {
		return
	}
	text := s.next()
	if text.kind != stringToken || len(text.text) > 10_000 {
		return
	}
	switch {
	case what.is("TABLE"):
		if t := s.table(names, s.state); t != nil {
			t.about = valid(clearText([]byte(text.text)))
		}
	case what.is("COLUMN") && len(names) > 1:
		t := s.table(names[:len(names)-1], s.state)
		if t == nil {
			return
		}
		for i, c := range t.Columns {
			if c.Name == names[len(names)-1] {
				if t.notes == nil {
					t.notes = map[int]string{}
				}
				t.notes[i] = valid(clearText([]byte(text.text)))
			}
		}
	}
}

func (s *statement) createTable(foreign bool) error {
	names := s.names()
	if len(names) == 0 {
		return nil
	}
	t := &Table{dump: s.Dump, Line: s.line, foreign: foreign, text: []string{s.hold(s.shown)}}
	t.Database, t.Schema, t.Name = s.place(names, s.state)
	id := key(t.Database, t.Schema, t.Name)
	if s.byName[id] != nil {
		s.note(Statement, s.line, "a second table named "+t.Name, s.shown)
		return nil
	}
	if s.sql == postgres && s.take("PARTITION", "OF") {
		if parent := s.table(s.names(), s.state); parent != nil {
			t.Columns, t.PrimaryKey = slices.Clip(parent.Columns), slices.Clip(parent.PrimaryKey)
			s.taken += len(t.Columns)
			s.attach(parent, t)
		}
	}
	if s.sql == postgres && s.take("OF") {
		of := s.names()
		if len(of) > 0 {
			_, schema, name := s.place(of, s.state)
			t.Columns = slices.Clip(s.types[schema+"."+name].columns)
			s.taken += len(t.Columns)
		}
	}
	if s.peek().mark("(") {
		s.next()
		columns, keys := s.columns(t)
		t.PrimaryKey = append(t.PrimaryKey, keys...)
		if len(t.Columns) == 0 {
			t.Columns = columns
		}
	}
	for u := s.next(); u.kind != noToken; u = s.next() {
		switch {
		case s.sql == postgres && u.is("INHERITS"):
			s.next()
			var from []Column
			at := map[string]int{}
			for !s.peek().mark(")") && s.peek().kind != noToken {
				if parent := s.table(s.names(), s.state); parent != nil {
					t.Inherits = append(t.Inherits, parent.Name)
					if s.taken += len(parent.Columns); s.taken > maxTaken {
						break
					}
					for _, c := range parent.Columns {
						if _, ok := at[c.Name]; !ok {
							at[c.Name], from = len(from), append(from, c)
						}
					}
				}
				if !s.peek().mark(",") {
					break
				}
				s.next()
			}
			for _, c := range t.Columns {
				if i, ok := at[c.Name]; ok {
					from[i] = c
				} else {
					at[c.Name], from = len(from), append(from, c)
				}
			}
			t.Columns = from
		case s.sql == postgres && u.is("PARTITION") && s.peek().is("BY"):
			t.Partitioned = true
		case s.sql == mysql && u.is("COMMENT"):
			if s.peek().mark("=") {
				s.next()
			}
			if c := s.next(); c.kind == stringToken {
				t.about = valid(clearText([]byte(c.text)))
			}
		}
	}
	if s.taken > maxTaken {
		return fmt.Errorf("its tables take more than %d columns from other tables, the most dbSelect opens", maxTaken)
	}
	return s.addTable(t)
}

func (d *Dump) addTable(t *Table) error {
	if len(d.tables) >= maxTables {
		return fmt.Errorf("it holds more than %d tables, the most dbSelect opens", maxTables)
	}
	owned := false
	for i, c := range t.Columns {
		if c.Generated {
			d.note(Generated, t.Line, t.Name+"."+c.Name, nil)
		}
		if c.Kind == KindUnknown && c.Type != "" {
			d.note(UnknownType, t.Line, fmt.Sprintf("%s.%s is a %s: its values are shown as the dump writes them", t.Name, c.Name, c.Type), nil)
		}
		if hiddenColumn(t.Database, t.Name, c.Name) {
			if !owned {
				// They may be another table's too.
				t.Columns, owned = slices.Clone(t.Columns), true
			}
			t.Columns[i].hidden = true
			d.note(Secret, t.Line, t.Name+"."+c.Name+" holds accounts' passwords", nil)
		}
	}
	t.place = len(d.tables)
	d.tables = append(d.tables, t)
	d.byName[key(t.Database, t.Schema, t.Name)] = t
	d.wake()
	return nil
}

func endsType(t token, d dialect) bool {
	if t.mark(",") || t.mark(")") || t.mark("=") {
		return true
	}
	if t.kind != wordToken {
		return false
	}
	switch strings.ToUpper(t.text) {
	case "NOT", "NULL", "DEFAULT", "CONSTRAINT", "COLLATE", "GENERATED", "PRIMARY", "UNIQUE", "CHECK", "REFERENCES":
		return true
	case "STORAGE", "COMPRESSION", "OPTIONS", "WITH":
		// "timestamp with time zone" is the type itself.
		return d == postgres && !t.is("WITH")
	case "CHARACTER", "CHARSET", "COMMENT", "AUTO_INCREMENT", "ON", "AS", "VIRTUAL", "STORED", "INVISIBLE", "SRID", "KEY", "REF_SYSTEM_ID", "COMPRESSED":
		return d == mysql
	}
	return false
}

// columns reads a table's, its first parenthesis read already, and the primary key among them.
func (s *statement) columns(t *Table) (out []Column, primary []string) {
	for {
		first := s.peek()
		switch {
		case first.kind == noToken:
			return out, primary
		case first.mark(")"):
			s.next()
			return out, primary
		case first.mark(","):
			s.next()
			continue
		case s.constraint(first):
			if s.take("PRIMARY", "KEY") {
				primary = s.keyColumns()
			} else if t != nil && s.sql == mysql && !first.is("CONSTRAINT") && !first.is("CHECK") && !first.is("PERIOD") {
				s.indexes++
			}
			if first.is("CONSTRAINT") {
				s.next()
				s.next()
				if s.take("PRIMARY", "KEY") {
					primary = s.keyColumns()
				}
			}
			s.skipItem()
			continue
		}
		s.next()
		if !first.name() || len(out) >= maxColumns {
			s.skipItem()
			continue
		}
		c := Column{Name: valid([]byte(first.text))}
		from, to := s.here(), 0
		for u := s.peek(); u.kind != noToken && (to == 0 && !u.mark(",") && !u.mark(")") || to > 0 && !endsType(u, s.sql)); u = s.peek() {
			if u.mark("(") {
				s.skipGroup()
				to = s.at
				continue
			}
			to = u.to
			s.next()
		}
		if to > from {
			c.Type = valid(bytes.TrimSpace(s.text[from:to]))
			if len(c.Type) > 2000 {
				c.Type = strings.ToValidUTF8(c.Type[:2000], "") + "…"
			}
		}
		c.Kind = kindOf(c.Type, s.sql, s.types)
		if s.attributes(&c) {
			primary = append(primary, c.Name)
		}
		out = append(out, c)
	}
}

// constraint reports an item of a table's that is no column. The words that begin one are names too, where the
// dialect does not keep them for itself.
func (s *statement) constraint(t token) bool {
	if t.kind != wordToken {
		return false
	}
	switch strings.ToUpper(t.text) {
	case "CONSTRAINT", "PRIMARY", "UNIQUE", "CHECK", "FOREIGN", "LIKE":
		return true
	case "KEY", "INDEX", "FULLTEXT", "SPATIAL":
		return s.sql == mysql
	case "PERIOD":
		at, peeked := s.at, s.peeked
		s.next()
		period := s.next().is("FOR")
		s.at, s.peeked = at, peeked
		return s.sql == mysql && period
	}
	return false
}

// skipItem reads to the comma after an item, or the parenthesis after the last.
func (s *statement) skipItem() {
	for t := s.peek(); t.kind != noToken && !t.mark(",") && !t.mark(")"); t = s.peek() {
		if t.mark("(") {
			s.skipGroup()
		} else {
			s.next()
		}
	}
}

// attributes reads what follows a column's type, and reports the primary key among it.
func (s *statement) attributes(c *Column) (primary bool) {
	for t := s.peek(); t.kind != noToken && !t.mark(",") && !t.mark(")"); t = s.peek() {
		if t.mark("(") {
			s.skipGroup()
			continue
		}
		s.next()
		switch {
		case t.is("NOT") && s.peek().is("NULL"):
			c.NotNull = true
		case t.is("PRIMARY"):
			primary = true
		case t.is("AS"):
			// GENERATED ALWAYS AS (…), and not AS IDENTITY or AS ROW START, whose values a dump holds.
			c.Generated = s.peek().mark("(")
		case t.is("COMMENT") && s.sql == mysql:
			if u := s.next(); u.kind == stringToken {
				c.Comment = valid(clearText([]byte(u.text)))
			}
		case t.is("DEFAULT"):
			from, to := s.here(), 0
			for u := s.peek(); u.kind != noToken && !u.mark(",") && !u.mark(")") && (to == 0 || !endsType(u, s.sql)); u = s.peek() {
				if u.mark("(") {
					s.skipGroup()
					to = s.at
					continue
				}
				to = u.to
				s.next()
			}
			if to > from && to-from < 2000 {
				c.Default = valid(clearText(s.text[from:to]))
			}
		}
	}
	return primary
}

// Hidden reports a column whose values are secrets, which Hidden stands for.
func (c Column) Hidden() bool { return c.hidden }
