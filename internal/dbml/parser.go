package dbml

import (
	"context"
	"fmt"
	"slices"
	"strings"
)

// parser reads the file's elements. After its first error every token is the end of the file, so each loop ends.
type parser struct {
	ctx      context.Context
	lexer    *lexer
	ahead    []token
	read     int
	err      error
	file     *File
	tables   []*body
	partials map[string]*body
	// enums are the enums' aliases.
	enums []alias
	refs  []reference
	// injected is what the partials have come to, and public a file that names the schema public.
	injected int
	public   bool
}

type alias struct {
	name string
	enum *Enum
}

// body is a table or a partial as it is written: its columns and the partials injected among them, in order.
type body struct {
	*Table
	alias string
	parts []part
}

// part is a column, or the partial injected at its place.
type part struct {
	column  *Column
	partial token
}

// endpoint is one side of a reference as it is written.
type endpoint struct {
	at            token
	schema, table string
	columns       []string
}

// reference is a reference before its tables are found.
type reference struct {
	ref         *Ref
	operator    string
	left, right endpoint
}

// inline is a reference written on its column.
type inline struct {
	at       token
	operator string
	to       endpoint
}

func (p *parser) fail(at token, format string, args ...any) {
	if p.err == nil {
		p.err = &Error{Line: at.line, Column: at.column, Message: fmt.Sprintf(format, args...)}
	}
}

// stopped reports the caller gone, as the file's error.
func (p *parser) stopped() bool {
	if err := p.ctx.Err(); err != nil && p.err == nil {
		p.err = err
	}
	return p.err != nil
}

func (p *parser) peek(n int) token {
	for len(p.ahead) <= n && p.err == nil {
		if p.read++; p.read%1024 == 0 && p.stopped() {
			break
		}
		t, err := p.lexer.next()
		if err != nil {
			p.err = err
			break
		}
		p.ahead = append(p.ahead, t)
	}
	if p.err != nil {
		return token{kind: kindEOF, first: true}
	}
	return p.ahead[n]
}

func (p *parser) next() token {
	t := p.peek(0)
	if p.err == nil && t.kind != kindEOF {
		p.ahead = p.ahead[1:]
	}
	return t
}

func (p *parser) at(sign string) bool { return p.peek(0).is(sign) }

func (p *parser) take(sign string) bool {
	if !p.at(sign) {
		return false
	}
	p.next()
	return true
}

func (p *parser) expect(sign, where string) {
	if t := p.peek(0); !p.take(sign) {
		p.fail(t, "expected %s %s, found %s", sign, where, t.shown())
	}
}

func (p *parser) name(what string) token {
	t := p.next()
	if !t.named() || t.text == "" {
		p.fail(t, "expected %s, found %s", what, t.shown())
	}
	if strings.ContainsRune(t.text, 0) {
		p.fail(t, "%s has a zero byte", what)
	}
	return t
}

// path is a name with those before it, a point between each two.
func (p *parser) path(what string) []token {
	path := []token{p.name(what)}
	for p.take(".") {
		if path = append(path, p.name(what)); len(path) > maxPath {
			p.fail(path[0], "%s has too many parts", what)
		}
	}
	return path
}

// qualified is a schema's part and a name, the schema empty where there is none.
func (p *parser) qualified(what string) (schema string, name token) {
	path := p.path(what)
	name = path[len(path)-1]
	switch len(path) {
	case 1:
	case 2:
		schema = path[0].text
	default:
		p.fail(path[2], "%s has a schema and a name at most", what)
	}
	return schema, name
}

func (p *parser) element() {
	t := p.next()
	if t.kind != kindWord {
		p.fail(t, "expected Table, Enum, Ref, or another of DBML's elements, found %s", t.shown())
		return
	}
	switch strings.ToLower(t.text) {
	case "table":
		p.table()
	case "tablepartial":
		name := p.name("the partial's name")
		b := &body{Table: &Table{Line: name.line, Name: name.text}}
		p.tableBody(b)
		if p.partials[name.text] != nil {
			p.fail(name, "the partial %s is defined twice", name.shown())
		}
		p.partials[name.text] = b
	case "enum":
		p.enum()
	case "ref":
		p.ref(t)
	case "project":
		p.project()
	case "records":
		p.file.Passed = append(p.file.Passed, Passed{Line: t.line, What: "records"})
		p.pass(t)
	case "tablegroup", "note", "diagramview", "metadata":
		p.pass(t)
	case "dep":
		p.pass(t)
	case "use", "reuse":
		p.fail(t, "%s takes tables from another file, which dbSelect does not read: put them all in one", t.shown())
	default:
		p.fail(t, "%s is none of DBML's elements for a schema: Table, Enum, Ref, TablePartial, TableGroup, Project, Note, Records", t.shown())
	}
}

// pass goes past an element that is not read: to the end of its braces, or of the line of one written after a colon.
func (p *parser) pass(element token) {
	short := false
	for {
		switch t := p.peek(0); {
		case t.kind == kindEOF:
			if !short {
				p.fail(element, "%s has no { }", element.shown())
			}
			return
		case short && t.first:
			return
		case t.is("{"):
			p.balanced()
			return
		case t.is("["), t.is("("):
			p.balanced()
		case t.is(":"):
			short = true
			p.next()
		default:
			p.next()
		}
	}
}

var closing = map[string]string{"{": "}", "[": "]", "(": ")"}

// balanced goes past a bracket and all it holds.
func (p *parser) balanced() {
	var open []token
	for {
		t := p.next()
		switch {
		case t.kind == kindEOF:
			p.fail(open[len(open)-1], "the %s opened here is never closed", open[len(open)-1].text)
			return
		case t.kind != kindSign:
		case closing[t.text] != "":
			if open = append(open, t); len(open) > maxDepth {
				p.fail(t, "brackets nest more than %d deep", maxDepth)
				return
			}
		case t.text == "}", t.text == "]", t.text == ")":
			last := open[len(open)-1]
			if closing[last.text] != t.text {
				p.fail(t, "expected %s for the %s of line %d, found %s", closing[last.text], last.text, last.line, t.text)
				return
			}
			if open = open[:len(open)-1]; len(open) == 0 {
				return
			}
		}
	}
}

func (p *parser) project() {
	for p.peek(0).named() {
		p.next()
	}
	p.expect("{", "to open the project")
	for !p.at("}") {
		t := p.peek(0)
		switch {
		case t.kind == kindEOF:
			p.fail(t, "the project is never closed")
			return
		case t.word("database_type") && p.peek(1).is(":"):
			p.next()
			p.next()
			p.file.DatabaseType = p.next().text
		case t.is("{"), t.is("["), t.is("("):
			p.balanced()
		default:
			p.next()
		}
	}
	p.next()
}

func (p *parser) table() {
	schema, name := p.qualified("the table's name")
	b := &body{Table: &Table{Line: name.line, Schema: schema, Name: name.text}}
	if p.peek(0).word("as") {
		p.next()
		b.alias = p.name("the table's alias").text
	}
	p.tableBody(b)
	p.file.Tables = append(p.file.Tables, b.Table)
	p.tables = append(p.tables, b)
	if len(p.tables) > maxTables {
		p.fail(name, "the file has more than %d tables", maxTables)
	}
}

// noteOf reads the note among settings that say nothing else of a schema.
func (p *parser) noteOf(settings []setting, note *string) {
	for _, s := range settings {
		if s.key == "note" {
			*note = p.text(s)
		}
	}
}

func (p *parser) tableBody(b *body) {
	open := p.peek(0)
	p.noteOf(p.settings(), &b.Note)
	p.expect("{", "to open the table")
	for !p.take("}") {
		t, after := p.peek(0), p.peek(1)
		switch {
		case t.kind == kindEOF:
			p.fail(open, "the table is never closed")
			return
		case t.is("~"):
			p.next()
			b.parts = append(b.parts, part{partial: p.name("the partial's name")})
		case t.word("note") && (after.is(":") || after.is("{")):
			b.Note = p.note()
		case t.word("indexes") && after.is("{"):
			p.next()
			p.next()
			p.indexes(b.Table)
		case t.word("checks") && after.is("{"):
			p.next()
			p.next()
			p.checks(b.Table)
		case t.word("records") && (after.is("{") || after.is("(") || after.is("[")):
			p.file.Passed = append(p.file.Passed, Passed{Line: t.line, What: "records"})
			p.pass(p.next())
		default:
			if c := p.column(); c != nil {
				b.parts = append(b.parts, part{column: c})
			}
		}
		if len(b.parts)+len(b.Indexes)+len(b.Checks) > maxParts {
			p.fail(t, "%s has more than %d columns, keys, indexes, and checks", b.Name, maxParts)
		}
	}
}

// note is "note: 'text'" or "Note { 'text' }".
func (p *parser) note() string {
	p.next()
	braces := p.next().is("{")
	t := p.next()
	if t.kind != kindString && t.kind != kindQuoted {
		p.fail(t, "a note is text in quotes, found %s", t.shown())
	}
	if braces {
		p.expect("}", "after the note")
	}
	return t.text
}

func (p *parser) column() *Column {
	name := p.name("a column's name")
	c := &Column{Line: name.line, Name: name.text}
	if t := p.peek(0); t.first || !t.named() {
		p.fail(t, "column %s needs a type, found %s", name.shown(), t.shown())
		return nil
	}
	c.Type = p.columnType()
	// The syntax before there were settings.
	for t := p.peek(0); !t.first && (t.word("pk") || t.word("unique")); t = p.peek(0) {
		p.next()
		c.PrimaryKey = c.PrimaryKey || t.word("pk")
		c.Unique = c.Unique || t.word("unique")
	}
	settings := p.settings()
	if t := p.peek(0); !t.first && !t.is("}") {
		p.fail(t, "expected the column's [settings] or the next line, found %s: a type of several words goes in double quotes", t.shown())
		return nil
	}
	for _, s := range settings {
		switch s.key {
		case "pk", "primary key":
			c.PrimaryKey = true
		case "unique":
			c.Unique = true
		case "increment":
			c.Increment = true
		case "not null":
			c.NotNull = true
		case "null":
			c.Null = true
		case "note":
			c.Note = p.text(s)
		case "default":
			c.Default = p.defaultOf(s)
		case "check":
			if s.value.kind != kindExpression {
				p.fail(s.at, "a check is an expression in backticks")
			}
			c.Checks = append(c.Checks, &Check{Line: s.at.line, Expression: s.value.text})
		case "ref":
			c.refs = append(c.refs, inline{at: s.at, operator: s.operator, to: s.to})
		default:
			p.custom(s)
		}
	}
	if c.Null && c.NotNull {
		p.fail(name, "column %s is both null and not null", name.shown())
	}
	return c
}

// custom is a setting of the file's own, which has a value.
func (p *parser) custom(s setting) {
	if !s.valued {
		p.fail(s.at, "%s is no setting here", s.at.shown())
	}
}

// columnType reads a type: its names, what it takes in parentheses, and the brackets of an array, which touch it.
func (p *parser) columnType() Type {
	var b strings.Builder
	for i, t := range p.path("the column's type") {
		if i > 0 {
			b.WriteByte('.')
		}
		b.WriteString(t.text)
	}
	if t := p.peek(0); t.is("(") && !t.first {
		p.next()
		b.WriteByte('(')
		for !p.take(")") {
			switch t := p.next(); {
			case t.kind == kindEOF:
				p.fail(t, "the type's ( is never closed")
				return Type{}
			case t.is(","):
				b.WriteByte(',')
			case t.kind == kindString:
				b.WriteString("'" + strings.ReplaceAll(t.text, "'", "''") + "'")
			case t.kind == kindNumber, t.named(), t.is("-"), t.is("*"):
				if t.spaced && !strings.HasSuffix(b.String(), ",") && !strings.HasSuffix(b.String(), "(") {
					b.WriteByte(' ')
				}
				b.WriteString(t.text)
			default:
				p.fail(t, "a type takes numbers and words, found %s", t.shown())
				return Type{}
			}
		}
		b.WriteByte(')')
	}
	arrays := 0
	for p.at("[") && !p.peek(0).spaced && (p.peek(1).is("]") || p.peek(1).kind == kindNumber && p.peek(2).is("]")) {
		open := p.next()
		if p.next().kind == kindNumber {
			p.next()
		}
		if arrays++; arrays > maxDepth {
			p.fail(open, "a type is an array at most %d deep", maxDepth)
			return Type{}
		}
	}
	return Type{Text: b.String(), Array: strings.Repeat("[]", arrays)}
}

func (p *parser) defaultOf(s setting) *Default {
	switch v := s.value; v.kind {
	case kindNumber:
		return &Default{Kind: DefaultNumber, Text: v.text}
	case kindString, kindQuoted:
		return &Default{Kind: DefaultString, Text: v.text}
	case kindExpression:
		return &Default{Kind: DefaultExpression, Text: strings.TrimSpace(v.text)}
	case kindWord:
		switch word := strings.ToLower(v.text); {
		case word == "null":
			return &Default{Kind: DefaultNull}
		case word == "true", word == "false":
			return &Default{Kind: DefaultBoolean, Text: word}
		case strings.Contains(v.text, "."):
			// An enum's label: status.active.
			return &Default{Kind: DefaultString, Text: v.text[strings.LastIndexByte(v.text, '.')+1:]}
		}
	}
	p.fail(s.at, "a default is a number, 'text', true, false, null, or an `expression`")
	return nil
}

// setting is one of a [list]: its key, in lower case with one space between words, and its value.
type setting struct {
	at     token
	key    string
	valued bool
	value  token
	// operator and to are a ref's.
	operator string
	to       endpoint
}

// text is a note's or a name's value.
func (p *parser) text(s setting) string {
	if s.value.kind != kindString && s.value.kind != kindQuoted {
		p.fail(s.at, "%s takes text in quotes", s.key)
	}
	return s.value.text
}

// words is first and the words after it, a space between each two.
func (p *parser) words(first string) string {
	if p.peek(0).kind != kindWord {
		return first
	}
	var b strings.Builder
	b.WriteString(first)
	for p.peek(0).kind == kindWord {
		b.WriteByte(' ')
		b.WriteString(p.next().text)
	}
	return b.String()
}

func (p *parser) settings() []setting {
	open := p.peek(0)
	if !p.take("[") {
		return nil
	}
	var out []setting
	for !p.take("]") {
		at := p.name("a setting")
		key := strings.ToLower(p.words(at.text))
		s := setting{at: at, key: key}
		if p.take(":") {
			s.valued = true
			switch key {
			case "ref":
				operator := p.next()
				if !relates(operator) {
					p.fail(operator, "expected >, <, -, or <> of a reference, found %s", operator.shown())
				}
				s.operator, s.to = strings.ReplaceAll(operator.text, "?", ""), p.endpoint()
			case "dep":
				p.next()
				p.path("the table it depends on")
			default:
				s.value = p.value()
			}
		}
		if out = append(out, s); len(out) > maxParts {
			p.fail(at, "a list holds more than %d settings", maxParts)
			return nil
		}
		if t := p.peek(0); !p.take(",") && !p.at("]") {
			if t.kind == kindEOF {
				t = open
			}
			p.fail(t, "expected , or ] after the setting %s, found %s", at.shown(), t.shown())
			return nil
		}
	}
	return out
}

// value is a setting's value, one of several words or with a sign as one token.
func (p *parser) value() token {
	t := p.next()
	switch {
	case t.is("-") || t.is("+"):
		negative := t.is("-")
		n := p.next()
		for ; n.is("-") || n.is("+"); n = p.next() {
			negative = negative != n.is("-")
		}
		if n.kind != kindNumber {
			p.fail(n, "expected a number after the sign, found %s", n.shown())
		}
		if negative {
			n.text = "-" + n.text
		}
		return n
	case t.kind == kindWord:
		if p.at(".") {
			var b strings.Builder
			b.WriteString(t.text)
			for p.take(".") {
				b.WriteByte('.')
				b.WriteString(p.name("a name").text)
			}
			t.text = b.String()
		}
		t.text = p.words(t.text)
	case t.kind == kindSign, t.kind == kindEOF:
		p.fail(t, "expected the setting's value, found %s", t.shown())
	}
	return t
}

func (p *parser) indexes(table *Table) {
	open := p.peek(0)
	for !p.take("}") {
		t := p.peek(0)
		index := &Index{Line: t.line}
		switch {
		case t.kind == kindEOF:
			p.fail(open, "the indexes are never closed")
			return
		case p.take("("):
			for {
				index.Parts = append(index.Parts, p.indexPart(true))
				if !p.take(",") {
					break
				}
			}
			p.expect(")", "after the index's columns")
		default:
			index.Parts = []IndexPart{p.indexPart(false)}
		}
		for _, s := range p.settings() {
			switch s.key {
			case "pk", "primary key":
				index.PrimaryKey = true
			case "unique":
				index.Unique = true
			case "name":
				index.Name = p.text(s)
			case "type":
				index.Method = strings.ToLower(s.value.text)
			case "note":
			default:
				p.custom(s)
			}
		}
		if after := p.peek(0); !after.first && !after.is("}") {
			p.fail(after, "expected the index's [settings] or the next line, found %s: several columns go in parentheses, a comma between each", after.shown())
		}
		table.Indexes = append(table.Indexes, index)
		if len(table.Indexes) > maxParts {
			p.fail(t, "%s has more than %d indexes", table.Name, maxParts)
		}
	}
}

func (p *parser) indexPart(sorted bool) IndexPart {
	t := p.next()
	part := IndexPart{Text: t.text, Expression: t.kind == kindExpression}
	if !t.named() && !part.Expression {
		p.fail(t, "expected a column or an `expression` to index, found %s", t.shown())
	}
	if !sorted {
		return part
	}
	for _, s := range p.settings() {
		switch s.key {
		case "asc":
		case "desc":
			part.Descending = true
		default:
			p.fail(s.at, "an index's column is asc or desc, not %s", s.at.shown())
		}
	}
	return part
}

func (p *parser) checks(table *Table) {
	open := p.peek(0)
	for !p.take("}") {
		t := p.next()
		if t.kind == kindEOF {
			p.fail(open, "the checks are never closed")
			return
		}
		if t.kind != kindExpression {
			p.fail(t, "a check is an expression in backticks, found %s", t.shown())
		}
		check := &Check{Line: t.line, Expression: t.text}
		for _, s := range p.settings() {
			if s.key == "name" {
				check.Name = p.text(s)
			} else {
				p.custom(s)
			}
		}
		table.Checks = append(table.Checks, check)
		if len(table.Checks) > maxParts {
			p.fail(t, "%s has more than %d checks", table.Name, maxParts)
		}
	}
}

func (p *parser) enum() {
	schema, name := p.qualified("the enum's name")
	e := &Enum{Line: name.line, Schema: schema, Name: name.text}
	if p.peek(0).word("as") {
		p.next()
		p.enums = append(p.enums, alias{name: p.name("the enum's alias").text, enum: e})
	}
	p.expect("{", "to open the enum")
	seen := map[string]bool{}
	for !p.take("}") {
		label := p.next()
		if !label.named() && label.kind != kindNumber {
			if label.kind == kindEOF {
				label = name
			}
			p.fail(label, "expected one of the enum's values, found %s", label.shown())
			return
		}
		var note string
		p.noteOf(p.settings(), &note)
		if seen[label.text] {
			p.fail(label, "the enum %s has %s twice", name.shown(), label.shown())
		}
		seen[label.text] = true
		e.Labels = append(e.Labels, label.text)
		if len(e.Labels) > maxParts {
			p.fail(label, "%s has more than %d values", e.Name, maxParts)
		}
	}
	p.file.Enums = append(p.file.Enums, e)
}

func relates(t token) bool {
	return t.kind == kindSign && slices.Contains([]string{"<", ">", "-", "<>"}, strings.ReplaceAll(t.text, "?", ""))
}

// ref is "Ref name: a.b > c.d [settings]" or the same in braces.
func (p *parser) ref(at token) {
	name := ""
	if p.peek(0).named() {
		name = p.next().text
	}
	if p.take(":") {
		p.relation(at, name)
		return
	}
	p.expect("{", "or : after Ref")
	for !p.take("}") {
		if t := p.peek(0); t.kind == kindEOF {
			p.fail(at, "the Ref is never closed")
			return
		}
		p.relation(at, name)
	}
}

func (p *parser) relation(at token, name string) {
	left := p.endpoint()
	operator := p.next()
	if !relates(operator) {
		p.fail(operator, "expected >, <, -, or <> between the columns, found %s", operator.shown())
	}
	r := reference{ref: &Ref{Line: at.line, Name: name}, operator: strings.ReplaceAll(operator.text, "?", ""), left: left, right: p.endpoint()}
	for _, s := range p.settings() {
		switch s.key {
		case "delete":
			r.ref.OnDelete = p.action(s)
		case "update":
			r.ref.OnUpdate = p.action(s)
		case "inactive":
		default:
			p.custom(s)
		}
	}
	p.refs = append(p.refs, r)
}

var actions = []string{"CASCADE", "RESTRICT", "SET NULL", "SET DEFAULT", "NO ACTION"}

func (p *parser) action(s setting) string {
	action := strings.ToUpper(s.value.text)
	if !slices.Contains(actions, action) {
		p.fail(s.at, "%s is cascade, restrict, set null, set default, or no action, not %s", s.key, s.value.shown())
	}
	return action
}

// endpoint is schema.table.column, or schema.table.(column, column).
func (p *parser) endpoint() endpoint {
	e := endpoint{at: p.peek(0)}
	names := []string{p.name("a table").text}
	for p.take(".") {
		if p.take("(") {
			for {
				e.columns = append(e.columns, p.name("a column").text)
				if !p.take(",") {
					break
				}
			}
			p.expect(")", "after the columns")
			break
		}
		names = append(names, p.name("a column").text)
	}
	if e.columns == nil {
		e.columns = names[len(names)-1:]
		names = names[:len(names)-1]
	}
	switch len(names) {
	case 1:
		e.table = names[0]
	case 2:
		e.schema, e.table = names[0], names[1]
	default:
		p.fail(e.at, "a reference names a table and its column, as table.column")
	}
	return e
}
