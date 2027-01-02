package dumpfile

import (
	"bytes"
	"errors"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/text/encoding"
)

const (
	// longestStatement is the most of a statement that is held to be read, and longestHead of what stands before its
	// rows.
	longestStatement = 16 << 20
	// shownText is how much of a statement is shown where it is one of many.
	shownText = 2000
)

// longestRow is the most of a row that is held. PostgreSQL's longest value is 1 GB, and twice that in hexadecimal.
var longestRow = 256 << 20

// errLongRow is a row longer than that: the read goes on after it.
var errLongRow = errors.New("a row is longer than 256 MB, the most dbSelect holds")

// state is what a dump's own statements have decided, up to a place in it, of how the text after it reads.
type state struct {
	database, schema string
	encoding         string
	escapes          bool
}

// body is the rows of one COPY or INSERT.
type body struct {
	copy bool
	// columns are the names the statement gives its values, nil where it gives none.
	columns []string
	// started is an INSERT whose first row has been read, blank one of DEFAULT VALUES, and unreadable a COPY of
	// another layout.
	started, blank, unreadable bool
}

type itemKind int

const (
	// itemEnd is the stream's end, between two statements.
	itemEnd itemKind = iota
	itemComment
	// itemCommand is a command of psql's or mysql's own.
	itemCommand
	itemStatement
	// itemRows is a statement whose rows are read next, by row.
	itemRows
)

// item is what stands next in a dump. Its text holds until the next.
type item struct {
	kind   itemKind
	text   []byte
	line   int64
	offset int64
	// long is a statement too long to hold, whose text is its start.
	long bool
	// name is a table's, as the statement writes it: the last part its own.
	name []string
	// hidden is a statement in a comment that MySQL alone runs, by the version it needs.
	hidden string
}

// reader reads a dump's text an item at a time.
type reader struct {
	lexer
	state state
	body  *body
	// fields is how many values the row read last has, and rowStart where it begins.
	fields   int
	rowStart int64
	// decoder reads text in the encoding decoded, nil for UTF-8's.
	decoder *encoding.Decoder
	decoded string
}

func newReader(s *scanner, d dialect, st state) *reader {
	return &reader{lexer: lexer{scanner: s, dialect: d, escapes: st.escapes, delimiter: ";"}, state: st}
}

// commandText is a psql command, or DELIMITER, in a line of its own.
func (r *reader) command(it item) (item, error) {
	text := r.restOfLine()
	it.kind, it.text = itemCommand, []byte(text)
	if r.dialect == mysql {
		if d := strings.TrimSpace(text[len("DELIMITER"):]); d != "" && len(d) <= 16 {
			r.delimiter = d
		}
		return it, r.failed()
	}
	words := strings.Fields(text)
	if words[0] == `\connect` || words[0] == `\c` {
		r.state.database = connected(strings.TrimSpace(strings.TrimPrefix(text, words[0])))
		r.state.schema = ""
	}
	return it, r.failed()
}

// connected is the database a \connect names: by itself, or in a connection string or a URL, whose other parts may be
// a password.
func connected(args string) string {
	args = strings.TrimSpace(strings.TrimPrefix(args, "-reuse-previous=on"))
	if args == "" {
		return ""
	}
	if q := args[0]; q == '"' || q == '\'' {
		args = strings.ReplaceAll(strings.TrimSuffix(args[1:], string(q)), string([]byte{q, q}), string(q))
	} else if !strings.Contains(args, "=") {
		args = strings.Fields(args)[0]
	}
	if strings.Contains(args, "://") {
		u, err := url.Parse(args)
		if err != nil {
			return ""
		}
		return strings.TrimPrefix(u.Path, "/")
	}
	if !strings.Contains(args, "=") {
		return args
	}
	found := connectedName.FindStringSubmatch(args)
	if found == nil {
		return ""
	}
	name := strings.TrimSuffix(strings.TrimPrefix(found[1], "'"), "'")
	var out strings.Builder
	for i := 0; i < len(name); i++ {
		if name[i] == '\\' && i+1 < len(name) {
			i++
		}
		out.WriteByte(name[i])
	}
	return out.String()
}

var connectedName = regexp.MustCompile(`(?:^|\s)dbname\s*=\s*('(?:[^'\\]|\\.)*'|\S+)`)

// next is what stands after the last item, or after its rows.
func (r *reader) next() (item, error) {
	if r.body != nil {
		if err := r.passOver(); err != nil {
			return item{}, err
		}
	}
	r.limit, r.long, r.keep = longestStatement, false, -1
	var it item
	begun := false
	for {
		r.skipSpace()
		c, ok := r.peek(0)
		if !ok {
			if err := r.failed(); err != nil {
				return item{}, err
			}
			if begun {
				return item{}, errUnfinished
			}
			return item{kind: itemEnd, line: r.lineHere(), offset: r.offset()}, nil
		}
		if !begun {
			it.line, it.offset = r.lineHere(), r.offset()
		}
		after, _ := r.peek(1)
		if !begun && c == '\\' && r.dialect == postgres {
			return r.command(it)
		}
		if c == '-' && after == '-' || c == '#' && r.dialect == mysql {
			if begun {
				r.skipLine()
				continue
			}
			text := r.restOfLine()
			it.kind, it.text = itemComment, []byte(text)
			return it, r.failed()
		}
		if c == '/' && after == '*' || c == '*' && after == '/' && r.dialect == mysql {
			// The line mariadb-dump begins with has its own client refuse commands, and is no statement.
			if r.at(`/*!999999\-`) || r.at(`/*M!999999\-`) {
				r.skipLine()
				continue
			}
			if !begun {
				r.keep = r.pos
			}
			if _, ended := r.skipComment(); !ended {
				return item{}, r.unfinished()
			}
			if !begun {
				if marked := r.buf[r.keep:r.pos]; r.dialect == mysql && marked[0] == '/' && marked[len(marked)-1] != '/' {
					begun, it.hidden = true, strings.TrimLeft(string(marked), "/*M!")
				} else {
					r.keep = -1
				}
			}
			continue
		}
		if c == r.delimiter[0] && r.at(r.delimiter) {
			r.pos += len(r.delimiter)
			begun, r.keep = false, -1
			continue
		}
		break
	}
	if !begun {
		r.keep = r.pos
	}
	back := r.pos - r.keep
	word := r.word()
	switch {
	case word == "DELIMITER" && r.dialect == mysql && !begun:
		r.pos = r.keep
		r.keep = -1
		return r.command(it)
	case word == "INSERT" || word == "REPLACE" && r.dialect == mysql:
		if name, b := r.insertHead(); b != nil {
			it.kind, it.name, r.body = itemRows, r.decodeAll(name), b
			b.columns = r.decodeAll(b.columns)
			r.keep, r.limit = -1, longestRow
			return it, nil
		}
	case word == "COPY" && r.dialect == postgres:
		name, b := r.copyHead()
		if b != nil {
			it.kind, it.name, r.body = itemRows, r.decodeAll(name), b
			b.columns = r.decodeAll(b.columns)
			r.keep, r.limit = -1, longestRow
			return it, nil
		}
	}
	if err := r.failed(); err != nil {
		return item{}, err
	}
	if r.keep >= 0 {
		r.pos = r.keep + back
	}
	var start []byte
	if err := r.skipHolding(&start); err != nil {
		return item{}, err
	}
	it.kind = itemStatement
	if r.long {
		it.text, it.long = start, true
		return it, nil
	}
	it.text = bytes.TrimSpace(bytes.TrimSuffix(r.buf[r.keep:r.pos], []byte(r.delimiter)))
	r.apply(it.text)
	return it, nil
}

// skipHolding reads past a statement, keeping its start where it is too long to hold.
func (r *reader) skipHolding(start *[]byte) error {
	*start = bytes.Clone(r.buf[r.pos:min(r.end, r.pos+shownText)])
	return r.skipStatement()
}

// ident reads a name that is next, quoted or not.
func (r *reader) ident() (string, bool) {
	r.skipSpace()
	c, ok := r.peek(0)
	if !ok {
		return "", false
	}
	if c == '"' || c == '`' && r.dialect == mysql {
		from := r.pos - r.keep
		r.pos++
		if !r.skipString(c, false) || r.keep < 0 || r.pos-r.keep-from > 2000 {
			return "", false
		}
		text := string(r.buf[r.keep+from+1 : r.pos-1])
		return strings.ReplaceAll(text, string([]byte{c, c}), string([]byte{c})), true
	}
	var out []byte
	for {
		c, ok := r.peek(0)
		if !ok || !isWord(c) && c != '$' {
			break
		}
		r.pos++
		if out = append(out, c); len(out) > 2000 {
			return "", false
		}
	}
	if r.dialect == postgres {
		return strings.ToLower(string(out)), len(out) > 0
	}
	return string(out), len(out) > 0
}

// name reads a table's, with what it is qualified by.
func (r *reader) name() []string {
	var out []string
	for len(out) < 4 {
		part, ok := r.ident()
		if !ok {
			return nil
		}
		out = append(out, part)
		if c, ok := r.peek(0); !ok || c != '.' {
			return out
		}
		r.pos++
	}
	return nil
}

// list reads names between parentheses where those are next. No table has more than a few thousand columns.
func (r *reader) list() ([]string, bool) {
	r.skipSpace()
	if c, ok := r.peek(0); !ok || c != '(' {
		return nil, true
	}
	r.pos++
	out := []string{}
	for len(out) <= 5000 {
		r.skipSpace()
		if c, ok := r.peek(0); ok && c == ')' && len(out) == 0 {
			r.pos++
			return out, true
		}
		name, ok := r.ident()
		if !ok {
			return nil, false
		}
		out = append(out, name)
		r.skipSpace()
		c, _ := r.peek(0)
		r.pos++
		if c == ')' {
			return out, true
		}
		if c != ',' {
			return nil, false
		}
	}
	return nil, false
}

// insertHead reads an INSERT up to its first row, its first word read already.
func (r *reader) insertHead() ([]string, *body) {
	word := ""
	for range 5 {
		r.skipSpace()
		if word = r.word(); word == "INTO" {
			break
		}
	}
	if word != "INTO" {
		return nil, nil
	}
	name := r.name()
	if name == nil {
		return nil, nil
	}
	b := &body{}
	var ok bool
	if b.columns, ok = r.list(); !ok {
		return nil, nil
	}
	r.skipSpace()
	word = r.word()
	if word == "OVERRIDING" {
		for range 2 {
			r.skipSpace()
			r.word()
		}
		r.skipSpace()
		word = r.word()
	}
	if word == "DEFAULT" {
		r.skipSpace()
		b.blank = r.word() == "VALUES"
		if !b.blank {
			return nil, nil
		}
		return name, b
	}
	if word != "VALUES" && word != "VALUE" {
		return nil, nil
	}
	r.skipSpace()
	if c, ok := r.peek(0); !ok || c != '(' {
		return nil, nil
	}
	return name, b
}

// copyHead reads a COPY up to its first row.
func (r *reader) copyHead() ([]string, *body) {
	name := r.name()
	if name == nil {
		return nil, nil
	}
	b := &body{copy: true}
	var ok bool
	if b.columns, ok = r.list(); !ok {
		return nil, nil
	}
	r.skipSpace()
	if r.word() != "FROM" {
		return nil, nil
	}
	r.skipSpace()
	if r.word() != "STDIN" {
		return nil, nil
	}
	r.skipSpace()
	if c, _ := r.peek(0); c != ';' {
		b.unreadable = true
	}
	return name, readyCopy(r, b)
}

func readyCopy(r *reader, b *body) *body {
	if err := r.skipStatement(); err != nil || !r.skipLine() {
		return nil
	}
	return b
}

var endOfCopy = []byte(`\.`)

// row reads the next row of the body, as the file has it: a COPY's line, or what is between an INSERT's parentheses.
// It holds until the next. more is false after the last.
func (r *reader) row() (row []byte, more bool, err error) {
	b := r.body
	r.long = false
	if b.copy {
		r.keep, r.rowStart = r.pos, r.offset()
		for {
			if i := bytes.IndexByte(r.buf[r.pos:r.end], '\n'); i >= 0 {
				r.pos += i + 1
				break
			}
			r.pos = r.end
			if !r.fill() {
				return nil, false, r.unfinished()
			}
		}
		if r.long {
			return nil, true, errLongRow
		}
		line := r.buf[r.keep : r.pos-1]
		if n := len(line); n > 0 && line[n-1] == '\r' {
			// A dump written on Windows ends its lines so, and a value's own is escaped.
			line = line[:n-1]
		}
		if bytes.Equal(line, endOfCopy) {
			r.body, r.keep = nil, -1
			return nil, false, nil
		}
		return line, true, nil
	}
	r.keep = -1
	if b.started || b.blank {
		if b.blank && !b.started {
			b.started, r.fields, r.rowStart = true, 0, r.offset()
			return nil, true, nil
		}
		if more, err := r.another(); err != nil || !more {
			return nil, false, err
		}
	}
	b.started = true
	if c, ok := r.peek(0); !ok {
		return nil, false, r.unfinished()
	} else if c != '(' {
		return nil, false, errNotRow
	}
	r.keep, r.rowStart = r.pos, r.offset()
	r.pos++
	if err := r.tuple(); err != nil {
		return nil, false, err
	}
	if r.long {
		return nil, true, errLongRow
	}
	return r.buf[r.keep+1 : r.pos-1], true, nil
}

// passOver reads past the rest of the body's rows.
func (r *reader) passOver() error {
	for {
		if _, more, err := r.row(); err != nil && !errors.Is(err, errLongRow) {
			return err
		} else if !more {
			return nil
		}
	}
}

// another moves to an INSERT's next row, and is false where the statement ends.
func (r *reader) another() (bool, error) {
	for {
		r.skipSpace()
		c, ok := r.peek(0)
		if !ok {
			return false, r.unfinished()
		}
		if was, ended := r.skipComment(); !ended {
			return false, r.unfinished()
		} else if was {
			continue
		}
		if c != ',' {
			break
		}
		r.pos++
		r.skipSpace()
		if c, ok := r.peek(0); !ok {
			return false, r.unfinished()
		} else if c == '(' {
			return true, nil
		}
		return false, errNotRow
	}
	// What may follow the rows, as ON CONFLICT DO NOTHING, says nothing of them.
	if err := r.skipStatement(); err != nil {
		return false, err
	}
	r.body = nil
	return false, nil
}

var errNotRow = errors.New("what follows a row is not another")

// special are the bytes a row's end is looked for by.
var special = func() (out [256]bool) {
	for _, c := range []byte("'\"`(),$/-#") {
		out[c] = true
	}
	return out
}()

// tuple reads to the parenthesis that ends a row, its first read already, and counts the row's values.
func (r *reader) tuple() error {
	if r.escapes && r.wide() {
		return unreadable(r.state.encoding)
	}
	depth, commas, any := 1, 0, false
	for {
		b := r.buf[r.pos:r.end]
		i := 0
		for i < len(b) && !special[b[i]] {
			any = any || !isSpace(b[i])
			i++
		}
		r.pos += i
		if i == len(b) {
			if !r.fill() {
				return r.unfinished()
			}
			continue
		}
		c := b[i]
		ended := true
		switch c {
		case '(':
			depth++
			r.pos++
		case ')':
			r.pos++
			if depth--; depth == 0 {
				r.fields = commas + 1
				if commas == 0 && !any {
					r.fields = 0
				}
				return nil
			}
		case ',':
			r.pos++
			if depth == 1 {
				commas++
			}
		case '\'', '"':
			// PostgreSQL's E'…' reads a backslash as an escape whatever the setting.
			escapes := r.escapes
			if !escapes && r.dialect == postgres && c == '\'' && r.keep >= 0 && r.pos > r.keep {
				p := r.buf[r.pos-1]
				escapes = (p == 'E' || p == 'e') && !isWord(r.buf[r.pos-2])
			}
			r.pos++
			any = true
			ended = r.skipString(c, escapes)
		case '`':
			r.pos++
			if r.dialect == mysql {
				ended = r.skipString(c, false)
			}
		case '$':
			before := byte(0)
			if r.keep >= 0 && r.pos > r.keep {
				before = r.buf[r.pos-1]
			}
			r.pos++
			any = true
			if r.dialect == postgres && !isWord(before) {
				ended = r.skipDollar()
			}
		default:
			was, done := r.skipComment()
			if ended = done; !was {
				any = true
				r.pos++
			}
		}
		if !ended {
			return r.unfinished()
		}
	}
}

// apply takes in what a statement decides of the text after it.
func (r *reader) apply(text []byte) {
	if len(text) > 4096 {
		return
	}
	c := words{text: text, dialect: r.dialect, escapes: r.escapes}
	switch first := c.next(); {
	case first.is("USE") && r.dialect == mysql:
		if t := c.next(); t.name() {
			r.state.database = t.text
		}
	case first.is("SET"):
		r.set(&c)
	case first.is("SELECT") && r.dialect == postgres:
		// SELECT pg_catalog.set_config('search_path', '', false)
		var path []string
		for t := c.next(); t.kind != noToken; t = c.next() {
			if t.kind == stringToken {
				path = append(path, t.text)
			}
		}
		if len(path) >= 2 && path[0] == "search_path" && bytes.Contains(text, []byte("set_config")) {
			r.state.schema = firstSchema(path[1])
		}
	}
}

func firstSchema(path string) string {
	name, _, _ := strings.Cut(path, ",")
	name = strings.Trim(strings.TrimSpace(name), `"`)
	if name == "pg_catalog" {
		return ""
	}
	return name
}

func (r *reader) set(c *words) {
	t := c.next()
	for t.is("SESSION") || t.is("LOCAL") || t.is("GLOBAL") {
		t = c.next()
	}
	if r.dialect == mysql {
		if t.is("NAMES") {
			r.state.encoding = strings.ToLower(c.next().text)
			return
		}
		for ; t.kind != noToken; t = c.next() {
			if !strings.EqualFold(strings.TrimLeft(t.text, "@"), "sql_mode") || t.kind != wordToken {
				continue
			}
			eq := c.next()
			if eq.text == ":" {
				eq = c.next()
			}
			if eq.text != "=" {
				continue
			}
			mode := c.next()
			r.state.escapes = mode.kind != stringToken || !slices.Contains(strings.Split(strings.ToUpper(mode.text), ","), "NO_BACKSLASH_ESCAPES")
			r.escapes = r.state.escapes
		}
		return
	}
	name := strings.ToLower(t.text)
	c.next()
	value := c.next()
	switch name {
	case "client_encoding":
		r.state.encoding = strings.ToUpper(value.text)
	case "standard_conforming_strings":
		r.state.escapes = strings.EqualFold(value.text, "off")
		r.escapes = r.state.escapes
	case "search_path":
		r.state.schema = value.text
		if value.is("pg_catalog") {
			r.state.schema = ""
		}
	}
}
