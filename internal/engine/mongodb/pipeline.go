package mongodb

import (
	"slices"
	"strings"
	"unicode"

	"go.mongodb.org/mongo-driver/v2/bson"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

var _ engine.PipelineEditor = (*DB)(nil)

// entry is one element of a pipeline's array, or a stage turned off among them: whole lines of // that read as one
// stage. Its places count characters of the whole text.
type entry struct {
	// from and to are the element alone, or the lines turned off.
	from, to int
	// start and end are from and to with the comments that belong to the entry.
	start, end int
	off        bool
	// source is the element's text, without the marks of a stage turned off.
	source string
	// comma is where the comma after an element is, -1 for none.
	comma int
	// value is the element read, its zero where fault is set.
	value    bson.RawValue
	operator string
	fault    *parseError
}

// pipeline is an aggregate's text read as its stages.
type pipeline struct {
	runes     []rune
	statement sqlsplit.Statement
	// database is the one the statement names, empty for the console's own.
	database   string
	collection string
	// open is after the array's bracket, and shut is at its end.
	open, shut int
	entries    []entry
	// after is where the comments on the lines after the last stage end, 0 for none.
	after int
	rest  []*dbselectv1.PipelineRest
}

// refusedPipeline is why a text has no stages to show.
type refusedPipeline struct {
	kind  dbselectv1.PipelineRefusal
	fault *parseError
}

func unreadable(err error) *refusedPipeline {
	return &refusedPipeline{kind: dbselectv1.PipelineRefusal_PIPELINE_REFUSAL_UNREADABLE, fault: faultOf(err, 0)}
}

func other(at int, what string) *refusedPipeline {
	return &refusedPipeline{kind: dbselectv1.PipelineRefusal_PIPELINE_REFUSAL_OTHER, fault: &parseError{at: at, msg: "the statement at the cursor is " + what}}
}

// faultOf is err as a place in the text: its own, else at.
func faultOf(err error, at int) *parseError {
	if pe, ok := err.(*parseError); ok {
		return pe
	}
	return &parseError{at: at, msg: err.Error()}
}

// readPipeline reads the statement at cursor. A stage that cannot be read is an entry with a fault while its brackets
// are whole, since the stages around it are then known; else the pipeline is refused.
func readPipeline(text string, cursor int) (*pipeline, *refusedPipeline) {
	stmts := split(text)
	if len(stmts) == 0 {
		return nil, &refusedPipeline{kind: dbselectv1.PipelineRefusal_PIPELINE_REFUSAL_EMPTY, fault: &parseError{msg: "there is no statement"}}
	}
	return readStatement([]rune(text), sqlsplit.At(stmts, cursor))
}

func readStatement(runes []rune, stmt sqlsplit.Statement) (*pipeline, *refusedPipeline) {
	pl := &pipeline{runes: runes, statement: stmt}
	// The parser ends where the statement does, and counts from the text's start.
	p := &parser{runes: runes[:stmt.Offset+stmt.Length], i: stmt.Offset}
	if refused := pl.head(p); refused != nil {
		return nil, refused
	}
	if refused := pl.array(p); refused != nil {
		return nil, refused
	}
	if err := pl.tail(p); err != nil && !slices.ContainsFunc(pl.entries, func(e entry) bool { return e.fault != nil }) {
		return nil, unreadable(err)
	}
	pl.own()
	return pl, nil
}

// head reads db and the names to aggregate's opening bracket.
func (pl *pipeline) head(p *parser) *refusedPipeline {
	at := p.i
	if p.peek() == '{' {
		return other(at, "a command document")
	}
	root, err := p.ident()
	if err != nil {
		return other(at, "no aggregate")
	}
	if root != "db" {
		return other(at, root)
	}
	var names []string
	collection := ""
	for {
		name, named := "", false
		switch p.peek() {
		case '.':
			p.i++
			if name, err = p.ident(); err != nil {
				return unreadable(err)
			}
		case '[':
			p.i++
			if r := p.peek(); r != '"' && r != '\'' {
				return unreadable(p.fail("expected a collection's name in quotes"))
			}
			if name, err = p.str(); err != nil {
				return unreadable(err)
			}
			if err := p.expect(']'); err != nil {
				return unreadable(err)
			}
			named = true
		default:
			return other(at, "no aggregate")
		}
		if named || p.peek() != '(' {
			names = append(names, name)
			continue
		}
		if name == "aggregate" {
			p.i++
			if collection == "" {
				collection = strings.Join(names, ".")
			}
			pl.collection = collection
			if p.peek() != '[' {
				return unreadable(p.fail("aggregate takes its stages in one array: aggregate([…])"))
			}
			p.i++
			return nil
		}
		if name != "getSiblingDB" && name != "getCollection" || len(names) > 0 || collection != "" {
			return other(at, name+"()")
		}
		p.i++
		args, err := p.args(')')
		if err != nil {
			return unreadable(err)
		}
		values, err := values(args)
		if err != nil {
			return unreadable(faultOf(err, p.i))
		}
		value := ""
		if len(values) > 0 {
			value, _ = values[0].StringValueOK()
		}
		if value == "" {
			return unreadable(p.fail("%s takes a name", name))
		}
		if name == "getSiblingDB" {
			pl.database = value
		} else {
			collection = value
		}
	}
}

// array reads the pipeline's elements and the comments among them, to its closing bracket.
func (pl *pipeline) array(p *parser) *refusedPipeline {
	pl.open = p.i
	last := -1
	for {
		if refused := pl.gap(p); refused != nil {
			return refused
		}
		if p.i >= len(p.runes) {
			return unreadable(&parseError{at: pl.open - 1, msg: "the pipeline's [ is not closed"})
		}
		switch p.runes[p.i] {
		case ']':
			pl.shut = p.i
			p.i++
			return nil
		case ',':
			if last < 0 || pl.entries[last].comma >= 0 {
				return unreadable(p.fail("expected a stage before ','"))
			}
			pl.entries[last].comma = p.i
			p.i++
			continue
		}
		if last >= 0 && pl.entries[last].comma < 0 {
			return unreadable(p.fail("expected ',' between two stages"))
		}
		e, refused := element(p)
		if refused != nil {
			return refused
		}
		last = len(pl.entries)
		pl.entries = append(pl.entries, e)
	}
}

// element reads one value of the array. One that cannot be read is an entry with a fault where its brackets close.
func element(p *parser) (entry, *refusedPipeline) {
	e := entry{from: p.i, comma: -1}
	text, err := p.value()
	if err == nil {
		e.to = p.i
		var read []bson.RawValue
		if read, err = values([]string{text}); err == nil {
			e.value = read[0]
			e.operator = operatorOf(e.value)
		} else {
			err = faultOf(err, e.from)
		}
	}
	if err != nil {
		end, whole := balanced(p.runes, e.from)
		if !whole {
			return e, unreadable(err)
		}
		e.to, p.i = end, end
		e.fault = faultOf(err, e.from)
	}
	e.source = string(p.runes[e.from:e.to])
	return e, nil
}

// operatorOf is the stage's operator: the one key of its document, which begins with $. It is empty for a value that
// is no stage.
func operatorOf(v bson.RawValue) string {
	doc, ok := v.DocumentOK()
	if !ok {
		return ""
	}
	elems, err := doc.Elements()
	if err != nil || len(elems) != 1 || !strings.HasPrefix(elems[0].Key(), "$") {
		return ""
	}
	return elems[0].Key()
}

// balanced finds the end of the value that begins at i with a bracket, where each closes in its order and no string
// runs past its line.
func balanced(runes []rune, i int) (int, bool) {
	var open []rune
	for ; i < len(runes); i++ {
		switch r := runes[i]; r {
		case '"', '\'':
			end := skipString(runes, i)
			if end >= len(runes) || strings.Contains(strings.ReplaceAll(string(runes[i:end]), "\\\n", ""), "\n") {
				return 0, false
			}
			i = end
		case '/':
			if end, _, comment := commentEnd(runes, i); comment {
				i = end - 1
			} else {
				i = skipRegex(runes, i)
			}
		case '{':
			open = append(open, '}')
		case '[':
			open = append(open, ']')
		case '(':
			open = append(open, ')')
		case '}', ']', ')':
			if len(open) == 0 || open[len(open)-1] != r {
				return 0, false
			}
			open = open[:len(open)-1]
		}
		if len(open) == 0 {
			return i + 1, i < len(runes) && (runes[i] == '}' || runes[i] == ']')
		}
	}
	return 0, false
}

// commentEnd is where the comment that begins at i ends, a line's before the white space its line ends with. One that
// is not closed ends with the text, and closed is false.
func commentEnd(runes []rune, i int) (end int, closed, comment bool) {
	if i+1 >= len(runes) || runes[i] != '/' {
		return 0, false, false
	}
	switch runes[i+1] {
	case '/':
		start := i + 2
		for i < len(runes) && runes[i] != '\n' {
			i++
		}
		for i > start && (runes[i-1] == ' ' || runes[i-1] == '\t' || runes[i-1] == '\r') {
			i--
		}
		return i, true, true
	case '*':
		for i += 3; i < len(runes); i++ {
			if runes[i-1] == '*' && runes[i] == '/' {
				return i + 1, true, true
			}
		}
		return len(runes), false, true
	}
	return 0, false, false
}

// gap passes white space and comments, and reads the stages turned off among them.
func (pl *pipeline) gap(p *parser) *refusedPipeline {
	for p.i < len(p.runes) {
		if unicode.IsSpace(p.runes[p.i]) {
			p.i++
			continue
		}
		end, closed, comment := commentEnd(p.runes, p.i)
		if !comment {
			return nil
		}
		if !closed {
			return unreadable(p.fail("a comment is not closed"))
		}
		if e, ok := turnedOff(p.runes, p.i); ok {
			pl.entries = append(pl.entries, e)
			end = e.to
		}
		p.i = end
	}
	return nil
}

// commentedLine is one line of // alone: its marks, and where its text begins and ends.
type commentedLine struct{ mark, from, to int }

// commentedLines are the lines of // from the one whose marks are at i, blank lines among them passed over.
func commentedLines(runes []rune, i int) []commentedLine {
	var lines []commentedLine
	for {
		line := commentedLine{mark: i, from: i + 2}
		if line.from < len(runes) && runes[line.from] == ' ' {
			line.from++
		}
		line.to, _, _ = commentEnd(runes, i)
		line.to = max(line.to, line.from)
		lines = append(lines, line)
		for i = line.to; i < len(runes) && unicode.IsSpace(runes[i]); {
			i++
		}
		if i+1 >= len(runes) || runes[i] != '/' || runes[i+1] != '/' {
			return lines
		}
	}
}

// lineStart reports a character with nothing but white space before it on its line, and where that line begins.
func lineStart(runes []rune, i int) (int, bool) {
	start := i
	for start > 0 && runes[start-1] != '\n' {
		start--
	}
	return start, strings.TrimSpace(string(runes[start:i])) == ""
}

// turnedOff reads the lines of // from i as one stage, with its comma and a comment after it on its last line.
func turnedOff(runes []rune, i int) (entry, bool) {
	if runes[i+1] != '/' {
		return entry{}, false
	}
	if _, first := lineStart(runes, i); !first {
		return entry{}, false
	}
	lines := commentedLines(runes, i)
	if !strings.HasPrefix(strings.TrimLeftFunc(string(runes[lines[0].from:lines[0].to]), unicode.IsSpace), "{") {
		return entry{}, false
	}
	var source []rune
	ends := make([]int, len(lines))
	for n, line := range lines {
		if n > 0 {
			source = append(source, '\n')
		}
		source = append(source, runes[line.from:line.to]...)
		ends[n] = len(source)
	}
	p := &parser{runes: source}
	p.space()
	from := p.i
	text, err := p.value()
	if err != nil {
		return entry{}, false
	}
	to := p.i
	last := slices.IndexFunc(ends, func(end int) bool { return end >= to })
	// The stage takes its last line whole, which holds no second one.
	p.runes = source[:ends[last]]
	p.eat(',')
	if p.peek() != 0 {
		return entry{}, false
	}
	read, err := values([]string{text})
	if err != nil {
		return entry{}, false
	}
	e := entry{from: i, to: lines[last].to, off: true, source: string(source[from:to]), comma: -1, value: read[0], operator: operatorOf(read[0])}
	return e, e.operator != ""
}

// tail reads what follows the array: options, and the cursor's methods.
func (pl *pipeline) tail(p *parser) error {
	note := func(name string, at int) {
		pl.rest = append(pl.rest, dbselectv1.PipelineRest_builder{Name: proto.String(name), Offset: proto.Uint32(uint32(at))}.Build())
	}
	if p.eat(',') && p.peek() != ')' {
		at := p.i
		if _, err := p.value(); err != nil {
			return err
		}
		note("options", at)
		p.eat(',')
	}
	if err := p.expect(')'); err != nil {
		return err
	}
	for p.peek() == '.' {
		at := p.i
		p.i++
		name, err := p.ident()
		if err != nil {
			return err
		}
		if err := p.expect('('); err != nil {
			return err
		}
		if _, err := p.args(')'); err != nil {
			return err
		}
		note("."+name+"()", at)
	}
	return p.end()
}

// own gives each comment to a stage: one after a stage on its last line to that stage, and any other to the next.
// One on a line after the last stage is the last's to show, whichever that is, and one that ends the line of the
// array's bracket is no stage's.
func (pl *pipeline) own() {
	for i := range pl.entries {
		pl.entries[i].start, pl.entries[i].end = pl.entries[i].from, pl.entries[i].to
	}
	for i := 0; i <= len(pl.entries); i++ {
		at, next, comma := pl.open, pl.shut, -1
		if i > 0 {
			at, comma = pl.entries[i-1].to, pl.entries[i-1].comma
		}
		if i < len(pl.entries) {
			next = pl.entries[i].from
		}
		// first is the bracket's own line.
		beside, first := i > 0, i == 0
		for ; at < next; at++ {
			switch {
			case pl.runes[at] == '\n':
				beside, first = false, false
			case at == comma:
				// With the next stage on the same line, a comment after the comma is that one's.
				beside = beside && (i == len(pl.entries) || pl.lineOver(at+1, next))
			case pl.runes[at] == '/':
				end, _, _ := commentEnd(pl.runes, at)
				lines := strings.ContainsRune(string(pl.runes[at:end]), '\n')
				switch {
				case i > 0 && beside:
					pl.entries[i-1].end = end
				case i > 0 && i == len(pl.entries):
					pl.after = end
				case i == 0 && first && pl.lineOver(end, next):
				case i < len(pl.entries) && pl.entries[i].start == pl.entries[i].from:
					pl.entries[i].start = at
				}
				beside, first = beside && !lines, first && !lines
				at = end - 1
			}
		}
	}
}

// lineOver reports a line that ends between two places, comments passed over.
func (pl *pipeline) lineOver(from, to int) bool {
	for ; from < to; from++ {
		if pl.runes[from] == '\n' {
			return true
		}
		if end, _, comment := commentEnd(pl.runes, from); comment {
			from = end - 1
		}
	}
	return false
}

func (d *DB) ReadPipeline(sql string, cursor int) (*dbselectv1.Pipeline, []*dbselectv1.PipelinePlace) {
	runes := []rune(sql)
	stmts := split(sql)
	var places []*dbselectv1.PipelinePlace
	for _, stmt := range stmts {
		head := &pipeline{runes: runes}
		if head.head(&parser{runes: runes[:stmt.Offset+stmt.Length], i: stmt.Offset}) != nil {
			continue
		}
		places = append(places, dbselectv1.PipelinePlace_builder{
			Offset:     proto.Uint32(uint32(stmt.Offset)),
			Line:       proto.Uint32(uint32(1 + strings.Count(string(runes[:stmt.Offset]), "\n"))),
			Database:   proto.String(head.database),
			Collection: proto.String(head.collection),
		}.Build())
	}
	pl, refused := readPipeline(sql, cursor)
	if refused != nil {
		return dbselectv1.Pipeline_builder{Refusal: refused.kind.Enum(), Fault: faultProto(refused.fault)}.Build(), places
	}
	return pl.proto(), places
}

func faultProto(f *parseError) *dbselectv1.PipelineFault {
	if f == nil {
		return nil
	}
	return dbselectv1.PipelineFault_builder{Message: proto.String(f.msg), Offset: proto.Uint32(uint32(f.at))}.Build()
}

func (pl *pipeline) proto() *dbselectv1.Pipeline {
	number := func(n int) *uint32 { return proto.Uint32(uint32(n)) }
	stages := make([]*dbselectv1.PipelineStage, len(pl.entries))
	for i, e := range pl.entries {
		into, writes := writesInto(e.value)
		if i == len(pl.entries)-1 {
			e.end = max(e.end, pl.after)
		}
		stages[i] = dbselectv1.PipelineStage_builder{
			Offset:       number(e.start),
			Length:       number(e.end - e.start),
			BracesOffset: number(e.from),
			BracesLength: number(e.to - e.from),
			Operator:     proto.String(e.operator),
			Off:          proto.Bool(e.off),
			Fault:        faultProto(e.fault),
			Writes:       proto.Bool(writes),
			WritesInto:   proto.String(into),
			Reads:        readsOf(e.value),
		}.Build()
	}
	return dbselectv1.Pipeline_builder{
		Offset:       number(pl.statement.Offset),
		Length:       number(pl.statement.Length),
		Database:     proto.String(pl.database),
		Collection:   proto.String(pl.collection),
		StagesOffset: number(pl.open),
		StagesLength: number(pl.shut - pl.open),
		Stages:       stages,
		Rest:         pl.rest,
	}.Build()
}

// writesInto reports a value that holds a stage that writes, at any depth: a key of writingStages, read as the server
// reads it, whatever quotes or escapes it is written with. It names the collection where the stage does.
func writesInto(v bson.RawValue) (string, bool) {
	var elems []bson.RawElement
	switch v.Type {
	case bson.TypeEmbeddedDocument:
		elems, _ = v.Document().Elements()
	case bson.TypeArray:
		values, _ := v.Array().Values()
		for _, item := range values {
			if into, writes := writesInto(item); writes {
				return into, true
			}
		}
	}
	for _, e := range elems {
		if slices.Contains(writingStages, e.Key()) {
			return collectionIn(e.Value(), "into", "coll"), true
		}
		if into, writes := writesInto(e.Value()); writes {
			return into, true
		}
	}
	return "", false
}

// collectionIn is the collection a stage's value names: the value itself, or under one of keys, each a name or a
// document of db and coll.
func collectionIn(v bson.RawValue, keys ...string) string {
	if s, ok := v.StringValueOK(); ok {
		return s
	}
	doc, ok := v.DocumentOK()
	if !ok {
		return ""
	}
	for _, key := range keys {
		if inner, err := doc.LookupErr(key); err == nil {
			return collectionIn(inner, "coll")
		}
	}
	return ""
}

// readsOf are the collections a value's stages read beside the pipeline's own.
func readsOf(v bson.RawValue) []string {
	var out []string
	add := func(name string) {
		if name != "" && !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	switch v.Type {
	case bson.TypeArray:
		items, _ := v.Array().Values()
		for _, item := range items {
			for _, name := range readsOf(item) {
				add(name)
			}
		}
	case bson.TypeEmbeddedDocument:
		elems, _ := v.Document().Elements()
		for _, e := range elems {
			switch e.Key() {
			case "$lookup", "$graphLookup":
				add(collectionIn(e.Value(), "from"))
			case "$unionWith":
				add(collectionIn(e.Value(), "coll"))
			}
			for _, name := range readsOf(e.Value()) {
				add(name)
			}
		}
	}
	return out
}
