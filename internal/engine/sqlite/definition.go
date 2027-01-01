package sqlite

import (
	"errors"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// errDefinition is a CREATE TABLE text this package cannot read.
var errDefinition = errors.New("dbSelect cannot read the table's definition")

type tokenKind int

const (
	wordToken tokenKind = iota
	quotedToken
	stringToken
	numberToken
	blobToken
	symbolToken
)

// token is one token of SQL text, start and end its byte offsets there. Spaces and comments are no token.
type token struct {
	kind       tokenKind
	start, end int
	text       string
}

// is reports a bare word that is one of words, in any case.
func (t token) is(words ...string) bool {
	if t.kind != wordToken {
		return false
	}
	return slices.ContainsFunc(words, func(w string) bool { return strings.EqualFold(t.text, w) })
}

// name is the identifier a token holds: a bare word as written, else its quotes taken off.
func (t token) name() string {
	switch t.kind {
	case quotedToken, stringToken:
		if t.text[0] == '[' {
			return t.text[1 : len(t.text)-1]
		}
		q := t.text[:1]
		return strings.ReplaceAll(t.text[1:len(t.text)-1], q+q, q)
	}
	return t.text
}

// tokenize splits SQLite's SQL into tokens.
func tokenize(text string) ([]token, error) {
	var out []token
	for i := 0; i < len(text); {
		c := text[i]
		start := i
		kind := symbolToken
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f':
			i++
			continue
		case strings.HasPrefix(text[i:], "--"):
			if j := strings.IndexByte(text[i:], '\n'); j >= 0 {
				i += j + 1
			} else {
				i = len(text)
			}
			continue
		case strings.HasPrefix(text[i:], "/*"):
			if j := strings.Index(text[i+2:], "*/"); j >= 0 {
				i += j + 4
			} else {
				i = len(text)
			}
			continue
		case c == '\'':
			kind, i = stringToken, closing(text, i, '\'')
		case c == '"' || c == '`':
			kind, i = quotedToken, closing(text, i, c)
		case c == '[':
			j := strings.IndexByte(text[i:], ']')
			if j < 0 {
				return nil, errDefinition
			}
			kind, i = quotedToken, i+j+1
		case (c == 'x' || c == 'X') && strings.HasPrefix(text[i+1:], "'"):
			kind, i = blobToken, closing(text, i+1, '\'')
		case isDigit(c) || c == '.' && i+1 < len(text) && isDigit(text[i+1]):
			kind, i = numberToken, number(text, i)
		case isWordStart(c):
			kind = wordToken
			for i < len(text) && (isWordStart(text[i]) || isDigit(text[i]) || text[i] == '$') {
				i++
			}
		default:
			i++
		}
		if i < 0 {
			return nil, errDefinition
		}
		out = append(out, token{kind: kind, start: start, end: i, text: text[start:i]})
	}
	return out, nil
}

// closing is the offset after the quote that closes the one at i, a doubled quote kept inside, or -1.
func closing(text string, i int, q byte) int {
	for j := i + 1; j < len(text); j++ {
		if text[j] != q {
			continue
		}
		if j+1 < len(text) && text[j+1] == q {
			j++
			continue
		}
		return j + 1
	}
	return -1
}

func number(text string, i int) int {
	if strings.HasPrefix(text[i:], "0x") || strings.HasPrefix(text[i:], "0X") {
		i += 2
		for i < len(text) && (isDigit(text[i]) || strings.IndexByte("abcdefABCDEF_", text[i]) >= 0) {
			i++
		}
		return i
	}
	for i < len(text) && (isDigit(text[i]) || text[i] == '.' || text[i] == '_') {
		i++
	}
	if i < len(text) && (text[i] == 'e' || text[i] == 'E') {
		j := i + 1
		if j < len(text) && (text[j] == '+' || text[j] == '-') {
			j++
		}
		if j < len(text) && isDigit(text[j]) {
			for i = j; i < len(text) && isDigit(text[i]); i++ {
			}
		}
	}
	return i
}

func isDigit(c byte) bool { return '0' <= c && c <= '9' }

func isWordStart(c byte) bool {
	return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || c == '_' || c >= 0x80
}

type clauseKind int

const (
	primaryKeyClause clauseKind = iota
	uniqueClause
	checkClause
	foreignKeyClause
	notNullClause
	nullClause
	defaultClause
	collateClause
	generatedClause
)

// clause is one constraint of a column or of the table, as its definition writes it.
type clause struct {
	kind clauseKind
	// name is its CONSTRAINT's, empty where none is written; label is the name a listing gives it (named).
	name  string
	label string
	// lead is where the space before it begins; start and end are its own text, its CONSTRAINT included.
	lead, start, end int
	// column is the column it is written on, nil for one of the table's own.
	column *columnDef
	part   *part
	// columns are a key's, a foreign key's, or a column check's.
	columns []string
	// check is a check's condition.
	check string
	// references and referenced are a foreign key's table and columns, none where it names the primary key.
	references    string
	referenced    []string
	autoincrement bool
}

// constraint reports a clause a listing shows as a constraint: a key, a foreign key, or a check.
func (c *clause) constraint() bool {
	return c.kind <= foreignKeyClause
}

type columnDef struct {
	name string
	// nameEnd is where the name ends; typeStart and typeEnd the type's text, both nameEnd where it has none.
	nameEnd            int
	typeStart, typeEnd int
	part               *part
}

// part is one of the body's comma-separated parts: a column, or one or more of the table's constraints.
type part struct {
	start, end int
	column     *columnDef
	clauses    []*clause
}

// definition is a table's CREATE TABLE text, read into the parts a rebuild changes. The rest is kept as written.
type definition struct {
	text string
	// name is the table's name as written; open and close are the offsets of the body's parentheses.
	name        token
	open, close int
	parts       []*part
	columns     []*columnDef
	// clauses are every column's and the table's, in the order written.
	clauses []*clause
}

// columnWords begin a column's constraint, which ends its type.
var columnWords = []string{"CONSTRAINT", "PRIMARY", "NOT", "NULL", "UNIQUE", "CHECK", "DEFAULT", "COLLATE", "REFERENCES", "GENERATED", "AS"}

// parseDefinition reads a table's text as sqlite_schema holds it.
func parseDefinition(text string) (*definition, error) {
	tokens, err := tokenize(text)
	if err != nil {
		return nil, err
	}
	p := &parser{text: text, tokens: tokens}
	if err := p.expect("CREATE"); err != nil {
		return nil, err
	}
	p.skip("TEMP", "TEMPORARY")
	if err := p.expect("TABLE"); err != nil {
		return nil, err
	}
	if p.at("IF") {
		p.i++
		if err := p.expect("NOT"); err != nil {
			return nil, err
		}
		if err := p.expect("EXISTS"); err != nil {
			return nil, err
		}
	}
	name, err := p.identifier()
	if err != nil {
		return nil, err
	}
	if p.symbol(".") {
		p.i++
		if name, err = p.identifier(); err != nil {
			return nil, err
		}
	}
	if !p.symbol("(") {
		return nil, errDefinition
	}
	d := &definition{text: text, name: name, open: p.tokens[p.i].start}
	p.i++
	for {
		pt := &part{start: p.peek().start}
		if p.at("CONSTRAINT", "PRIMARY", "UNIQUE", "CHECK", "FOREIGN") {
			for !p.done() && !p.symbol(",") && !p.symbol(")") {
				c, err := p.tableClause(pt)
				if err != nil {
					return nil, err
				}
				pt.clauses = append(pt.clauses, c)
			}
		} else if err := p.column(d, pt); err != nil {
			return nil, err
		}
		pt.end = p.tokens[p.i-1].end
		d.parts = append(d.parts, pt)
		d.clauses = append(d.clauses, pt.clauses...)
		switch {
		case p.symbol(","):
			p.i++
		case p.symbol(")"):
			d.close = p.tokens[p.i].start
			return d, nil
		default:
			return nil, errDefinition
		}
	}
}

type parser struct {
	text   string
	tokens []token
	i      int
}

func (p *parser) done() bool { return p.i >= len(p.tokens) }

// peek is the next token, or an empty one at the text's end.
func (p *parser) peek() token {
	if p.done() {
		return token{kind: symbolToken, start: len(p.text), end: len(p.text)}
	}
	return p.tokens[p.i]
}

func (p *parser) at(words ...string) bool { return p.peek().is(words...) }

// atPair reports the next two tokens are the words first and second.
func (p *parser) atPair(first, second string) bool {
	return p.at(first) && p.i+1 < len(p.tokens) && p.tokens[p.i+1].is(second)
}

func (p *parser) symbol(s string) bool {
	t := p.peek()
	return t.kind == symbolToken && t.text == s
}

func (p *parser) skip(words ...string) {
	if p.at(words...) {
		p.i++
	}
}

func (p *parser) expect(words ...string) error {
	if !p.at(words...) {
		return errDefinition
	}
	p.i++
	return nil
}

// identifier takes a name: a bare word, a quoted name, or a string.
func (p *parser) identifier() (token, error) {
	t := p.peek()
	if t.kind != wordToken && t.kind != quotedToken && t.kind != stringToken {
		return token{}, errDefinition
	}
	p.i++
	return t, nil
}

// any takes the next token, whatever it is.
func (p *parser) any() error {
	if p.done() {
		return errDefinition
	}
	p.i++
	return nil
}

// group takes a parenthesized group and returns the text inside it.
func (p *parser) group() (string, error) {
	if !p.symbol("(") {
		return "", errDefinition
	}
	open := p.tokens[p.i]
	depth := 0
	for ; p.i < len(p.tokens); p.i++ {
		t := p.tokens[p.i]
		if t.kind != symbolToken {
			continue
		}
		switch t.text {
		case "(":
			depth++
		case ")":
			if depth--; depth == 0 {
				p.i++
				return strings.TrimSpace(p.text[open.end:t.start]), nil
			}
		}
	}
	return "", errDefinition
}

// names takes a parenthesized list of columns, each with its COLLATE and its order.
func (p *parser) names() ([]string, error) {
	if !p.symbol("(") {
		return nil, errDefinition
	}
	p.i++
	var out []string
	for {
		t, err := p.identifier()
		if err != nil {
			return nil, err
		}
		out = append(out, t.name())
		for !p.done() && !p.symbol(",") && !p.symbol(")") {
			p.i++
		}
		if p.done() {
			return nil, errDefinition
		}
		closed := p.symbol(")")
		p.i++
		if closed {
			return out, nil
		}
	}
}

// conflict takes an ON CONFLICT clause where there is one.
func (p *parser) conflict() error {
	if !p.atPair("ON", "CONFLICT") {
		return nil
	}
	p.i += 2
	return p.any()
}

// lead is where the space before the next token begins, no earlier than from.
func (p *parser) lead(from int) int {
	if p.i == 0 {
		return from
	}
	return max(p.tokens[p.i-1].end, from)
}

func (p *parser) column(d *definition, pt *part) error {
	name, err := p.identifier()
	if err != nil {
		return err
	}
	c := &columnDef{name: name.name(), nameEnd: name.end, typeStart: name.end, typeEnd: name.end, part: pt}
	pt.column = c
	d.columns = append(d.columns, c)
	first := p.i
	for t := p.peek(); (t.kind == wordToken && !t.is(columnWords...)) || t.kind == quotedToken || t.kind == stringToken; t = p.peek() {
		p.i++
	}
	if p.i > first {
		if p.symbol("(") {
			if _, err := p.group(); err != nil {
				return err
			}
		}
		c.typeStart, c.typeEnd = p.tokens[first].start, p.tokens[p.i-1].end
	}
	for !p.done() && !p.symbol(",") && !p.symbol(")") {
		cl := &clause{lead: p.lead(pt.start), start: p.peek().start, column: c, part: pt, columns: []string{c.name}}
		if err := p.columnClause(cl); err != nil {
			return err
		}
		cl.end = p.tokens[p.i-1].end
		pt.clauses = append(pt.clauses, cl)
	}
	return nil
}

func (p *parser) constraintName(cl *clause) error {
	if !p.at("CONSTRAINT") {
		return nil
	}
	p.i++
	t, err := p.identifier()
	cl.name = t.name()
	return err
}

func (p *parser) columnClause(cl *clause) error {
	if err := p.constraintName(cl); err != nil {
		return err
	}
	var err error
	switch {
	case p.at("PRIMARY"):
		p.i++
		cl.kind = primaryKeyClause
		if err := p.expect("KEY"); err != nil {
			return err
		}
		p.skip("ASC", "DESC")
		if err := p.conflict(); err != nil {
			return err
		}
		if p.at("AUTOINCREMENT") {
			p.i++
			cl.autoincrement = true
		}
	case p.at("NOT"):
		p.i++
		cl.kind = notNullClause
		if err := p.expect("NULL"); err != nil {
			return err
		}
		err = p.conflict()
	case p.at("NULL"):
		p.i++
		cl.kind = nullClause
		err = p.conflict()
	case p.at("UNIQUE"):
		p.i++
		cl.kind = uniqueClause
		err = p.conflict()
	case p.at("CHECK"):
		p.i++
		cl.kind = checkClause
		cl.check, err = p.group()
	case p.at("DEFAULT"):
		p.i++
		cl.kind = defaultClause
		switch {
		case p.symbol("("):
			_, err = p.group()
		case p.symbol("+"), p.symbol("-"):
			p.i++
			err = p.any()
		default:
			err = p.any()
		}
	case p.at("COLLATE"):
		p.i++
		cl.kind = collateClause
		_, err = p.identifier()
	case p.at("REFERENCES"):
		cl.kind = foreignKeyClause
		err = p.references(cl)
	case p.at("GENERATED"), p.at("AS"):
		cl.kind = generatedClause
		if p.at("GENERATED") {
			p.i++
			if err := p.expect("ALWAYS"); err != nil {
				return err
			}
		}
		if err := p.expect("AS"); err != nil {
			return err
		}
		if _, err := p.group(); err != nil {
			return err
		}
		p.skip("STORED", "VIRTUAL")
	default:
		return errDefinition
	}
	return err
}

func (p *parser) tableClause(pt *part) (*clause, error) {
	cl := &clause{lead: p.lead(pt.start), start: p.peek().start, part: pt}
	if err := p.constraintName(cl); err != nil {
		return nil, err
	}
	var err error
	switch {
	case p.at("PRIMARY"), p.at("UNIQUE"):
		cl.kind = uniqueClause
		if p.at("PRIMARY") {
			p.i++
			cl.kind = primaryKeyClause
			if err := p.expect("KEY"); err != nil {
				return nil, err
			}
		} else {
			p.i++
		}
		if cl.columns, err = p.names(); err != nil {
			return nil, err
		}
		err = p.conflict()
	case p.at("CHECK"):
		p.i++
		cl.kind = checkClause
		cl.check, err = p.group()
	case p.at("FOREIGN"):
		p.i++
		cl.kind = foreignKeyClause
		if err := p.expect("KEY"); err != nil {
			return nil, err
		}
		if cl.columns, err = p.names(); err != nil {
			return nil, err
		}
		if !p.at("REFERENCES") {
			return nil, errDefinition
		}
		err = p.references(cl)
	default:
		return nil, errDefinition
	}
	if err != nil {
		return nil, err
	}
	cl.end = p.tokens[p.i-1].end
	return cl, nil
}

// references takes a foreign key's REFERENCES and what follows it.
func (p *parser) references(cl *clause) error {
	p.i++
	t, err := p.identifier()
	if err != nil {
		return err
	}
	cl.references = t.name()
	if p.symbol("(") {
		if cl.referenced, err = p.names(); err != nil {
			return err
		}
	}
	for {
		switch {
		case p.at("ON") && !p.atPair("ON", "CONFLICT"):
			p.i++
			if err := p.expect("DELETE", "UPDATE"); err != nil {
				return err
			}
			switch {
			case p.at("SET"):
				p.i++
				err = p.expect("NULL", "DEFAULT")
			case p.at("NO"):
				p.i++
				err = p.expect("ACTION")
			default:
				err = p.expect("CASCADE", "RESTRICT")
			}
			if err != nil {
				return err
			}
		case p.at("MATCH"):
			p.i++
			if err := p.any(); err != nil {
				return err
			}
		case p.atPair("NOT", "DEFERRABLE"), p.at("DEFERRABLE"):
			p.skip("NOT")
			p.i++
			if p.at("INITIALLY") {
				p.i++
				if err := p.expect("DEFERRED", "IMMEDIATE"); err != nil {
					return err
				}
			}
		default:
			return nil
		}
	}
}

// column is the column of that name, in any case, or nil.
func (d *definition) column(name string) *columnDef {
	for _, c := range d.columns {
		if strings.EqualFold(c.name, name) {
			return c
		}
	}
	return nil
}

// named are the table's columns an expression names, in the order it first names them. A function's name is
// no column's.
func (d *definition) named(expression string) []string {
	var out []string
	for _, n := range sqlsplit.Names(expression, sqlsplit.SQLite) {
		if c := d.column(n.Text); c != nil && !n.Called && !slices.Contains(out, c.name) {
			out = append(out, c.name)
		}
	}
	return out
}

// constraints are the clauses of a kind, in the order written.
func (d *definition) constraints(kind clauseKind) []*clause {
	var out []*clause
	for _, c := range d.clauses {
		if c.kind == kind {
			out = append(out, c)
		}
	}
	return out
}

// foreignKeyNames names a table's foreign keys in turn, as its pragma lists them: each takes the label of its clause.
func (d *definition) foreignKeyNames() func(references string, columns []string) string {
	written := d.foreignKeysWritten()
	return func(references string, columns []string) string {
		if c := written(references, columns); c != nil {
			return c.label
		}
		return ""
	}
}

// foreignKeysWritten is the first foreign key written on the columns to the table that no earlier call took, else nil.
func (d *definition) foreignKeysWritten() func(references string, columns []string) *clause {
	written := d.constraints(foreignKeyClause)
	return func(references string, columns []string) *clause {
		for i, w := range written {
			if strings.EqualFold(w.references, references) && slices.EqualFunc(w.columns, columns, strings.EqualFold) {
				written = slices.Delete(written, i, i+1)
				return w
			}
		}
		return nil
	}
}

// label names each key, foreign key, and check: by its CONSTRAINT, else as PostgreSQL would name it,
// table_pkey, table_columns_key, table_columns_fkey, table_column_check, numbered where the name is taken.
func (d *definition) label(table string) {
	taken := map[string]bool{}
	for _, c := range d.clauses {
		if c.constraint() && c.name != "" {
			taken[strings.ToLower(c.name)] = true
		}
	}
	for _, c := range d.clauses {
		if !c.constraint() {
			continue
		}
		if c.name != "" {
			c.label = c.name
			continue
		}
		var base string
		switch c.kind {
		case primaryKeyClause:
			base = table + "_pkey"
		case uniqueClause:
			base = table + "_" + strings.Join(c.columns, "_") + "_key"
		case foreignKeyClause:
			base = table + "_" + strings.Join(c.columns, "_") + "_fkey"
		case checkClause:
			columns := c.columns
			if columns == nil {
				columns = d.named(c.check)
			}
			base = table + "_check"
			if len(columns) > 0 {
				base = table + "_" + columns[0] + "_check"
			}
		}
		c.label = base
		for n := 1; taken[strings.ToLower(c.label)]; n++ {
			c.label = base + strconv.Itoa(n)
		}
		taken[strings.ToLower(c.label)] = true
	}
}

// rewrite is a definition changed: what is dropped, retyped, and added. The rest is written as it was.
type rewrite struct {
	d       *definition
	dropped map[*part]bool
	cut     map[*clause]bool
	types   map[*columnDef]string
	// appended are clauses written at a column's end, and added the table's new parts.
	appended map[*columnDef][]string
	added    []string
}

func newRewrite(d *definition) *rewrite {
	return &rewrite{d: d, dropped: map[*part]bool{}, cut: map[*clause]bool{}, types: map[*columnDef]string{}, appended: map[*columnDef][]string{}}
}

// cutClause takes a clause out, and its part with it when nothing else of the part is left.
func (r *rewrite) cutClause(c *clause) {
	r.cut[c] = true
	if c.column == nil && !slices.ContainsFunc(c.part.clauses, func(o *clause) bool { return !r.cut[o] }) {
		r.dropped[c.part] = true
	}
}

// kept reports a clause neither cut nor in a dropped part.
func (r *rewrite) kept(c *clause) bool {
	return !r.cut[c] && !r.dropped[c.part]
}

// dropColumn drops a column and, as PostgreSQL's DROP COLUMN does, the keys, foreign keys, and checks that name it.
func (r *rewrite) dropColumn(c *columnDef) {
	r.dropped[c.part] = true
	for _, cl := range r.d.clauses {
		if !cl.constraint() || cl.column == c || !r.kept(cl) {
			continue
		}
		columns := cl.columns
		if cl.kind == checkClause {
			columns = r.d.named(cl.check)
		}
		if slices.ContainsFunc(columns, func(name string) bool { return strings.EqualFold(name, c.name) }) {
			r.cutClause(cl)
		}
	}
}

// render writes the changed definition as a CREATE TABLE of name.
func (r *rewrite) render(name string) string {
	d := r.d
	var b strings.Builder
	b.WriteString(d.text[:d.name.start])
	b.WriteString(quote(name))
	b.WriteString(d.text[d.name.end : d.open+1])
	lead := d.text[d.open+1 : d.parts[0].start]
	separator := ", "
	if len(d.parts) > 1 {
		separator = d.text[d.parts[len(d.parts)-2].end:d.parts[len(d.parts)-1].start]
	}
	wrote := false
	for i, pt := range d.parts {
		if r.dropped[pt] {
			continue
		}
		if !wrote {
			b.WriteString(lead)
		} else {
			b.WriteString(d.text[d.parts[i-1].end:pt.start])
		}
		b.WriteString(r.partText(pt))
		wrote = true
	}
	for _, added := range r.added {
		if wrote {
			b.WriteString(separator)
		} else {
			b.WriteString(lead)
		}
		b.WriteString(added)
		wrote = true
	}
	b.WriteString(d.text[d.parts[len(d.parts)-1].end:])
	return b.String()
}

type edit struct {
	start, end int
	with       string
}

func (r *rewrite) partText(pt *part) string {
	text := r.d.text
	var edits []edit
	if c := pt.column; c != nil {
		if t, ok := r.types[c]; ok {
			if c.typeStart == c.typeEnd {
				t = " " + t
			}
			edits = append(edits, edit{c.typeStart, c.typeEnd, t})
		}
	}
	for _, cl := range pt.clauses {
		if r.cut[cl] {
			edits = append(edits, edit{cl.lead, cl.end, ""})
		}
	}
	sort.Slice(edits, func(i, j int) bool { return edits[i].start < edits[j].start })
	var b strings.Builder
	at := pt.start
	for _, e := range edits {
		b.WriteString(text[at:e.start])
		b.WriteString(e.with)
		at = e.end
	}
	b.WriteString(text[at:pt.end])
	for _, s := range r.appended[pt.column] {
		b.WriteString(" " + s)
	}
	return strings.TrimLeft(b.String(), " \t\r\n")
}
