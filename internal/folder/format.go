// Package folder keeps saved queries, charts, and dashboards as files in a folder the customer picks, usually a Git
// repository. It reads and writes the files and runs no Git. Every later version reads what this one writes: the
// formats are docs/saved-files.mdx's, and testdata holds a file of each.
package folder

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/engine"
)

// Format is the number in each file's first property. It goes up only when an earlier version would misread the
// file: a new key does not raise it, since a key a version does not know is kept and written back.
const Format = 1

const (
	keyFormat = "dbselect"
	keyName   = "name"
	keyEngine = "engine"
	keyKind   = "kind"
)

// State is how a file could be read.
type State int

const (
	// Read is a file read whole.
	Read State = iota
	// Conflict is a file with Git's conflict marks.
	Conflict
	// Broken is a file whose head or JSON cannot be read.
	Broken
	// Newer is a file in a later version's format, which this one never writes.
	Newer
	// Unread is a file that was not opened: a link, or one past the size limit.
	Unread
)

// Problem is why a file could not be read whole. Its text begins with the line, where one is to blame.
type Problem struct {
	State State
	Line  int
	Text  string
}

func (p *Problem) Error() string {
	if p.Line > 0 {
		return fmt.Sprintf("Line %d: %s", p.Line, p.Text)
	}
	return p.Text
}

func broken(line int, format string, args ...any) *Problem {
	return &Problem{State: Broken, Line: line, Text: fmt.Sprintf(format, args...)}
}

// property is one key of a file this version does not know, kept to be written back.
type property struct{ key, value string }

// queryText is a query's file: its head and its SQL.
type queryText struct {
	name, engine, kind string
	sql                string
	// more are the head's keys this version does not know, in the file's order.
	more []property
}

// normal is a file's text without a byte order mark and with LF line ends, however an editor or Git checked it out.
func normal(data []byte) (string, *Problem) {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return "", broken(0, "The file is not UTF-8 text.")
	}
	text := withLF(string(data))
	for i, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "<<<<<<< ") || strings.HasPrefix(line, ">>>>>>> ") {
			return text, &Problem{State: Conflict, Line: i + 1, Text: "Git's conflict marks"}
		}
	}
	return text, nil
}

// withLF is a text with each of its line ends, CRLF or a lone CR, as LF.
func withLF(text string) string {
	return strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
}

// headLine splits a head's line, "-- key: value".
func headLine(line string) (key, value string, ok bool) {
	rest, ok := strings.CutPrefix(line, "--")
	if !ok {
		return "", "", false
	}
	key, value, ok = strings.Cut(strings.TrimSpace(rest), ":")
	if !ok || key == "" || strings.ContainsFunc(key, func(r rune) bool {
		return r != '-' && r != '_' && (r > unicode.MaxASCII || !unicode.IsLetter(r) && !unicode.IsDigit(r))
	}) {
		return "", "", false
	}
	return key, strings.TrimSpace(value), true
}

// parseQuery reads a query's file, stem being the file's name without its extension. A file with no head is a query
// of that name. With a problem the query holds the whole file's text as its SQL, for the customer to mend.
func parseQuery(stem string, data []byte) (queryText, *Problem) {
	text, problem := normal(data)
	whole := queryText{name: stem, sql: strings.TrimSuffix(text, "\n")}
	if problem != nil {
		return whole, problem
	}
	lines := strings.Split(text, "\n")
	key, value, ok := headLine(lines[0])
	if !ok || key != keyFormat {
		return whole, nil
	}
	number, err := strconv.Atoi(value)
	if err != nil || number < 1 {
		return whole, broken(1, "%q is not the number of a format.", value)
	}
	q := queryText{name: stem}
	seen := map[string]bool{keyFormat: true}
	at := 1
	for ; at < len(lines) && strings.HasPrefix(lines[at], "--"); at++ {
		key, value, ok := headLine(lines[at])
		switch {
		case !ok:
			problem = broken(at+1, "The head takes a line such as \"-- name: Monthly revenue\", and a blank line ends it.")
		case seen[key]:
			problem = broken(at+1, "The head has %q twice.", key)
		}
		if problem != nil {
			break
		}
		seen[key] = true
		switch key {
		case keyName:
			if value != "" {
				q.name = value
			}
		case keyEngine:
			q.engine = value
		case keyKind:
			q.kind = value
		default:
			q.more = append(q.more, property{key, value})
		}
		if problem = badHead(at+1, key, value); problem != nil {
			break
		}
	}
	if number > Format {
		newer := &Problem{State: Newer, Text: "A newer dbSelect wrote this file."}
		if problem != nil {
			return whole, newer
		}
		problem = newer
	}
	if problem != nil && problem.State != Newer {
		return whole, problem
	}
	if at < len(lines) && lines[at] == "" {
		at++
	}
	q.sql = strings.TrimSuffix(strings.Join(lines[min(at, len(lines)):], "\n"), "\n")
	if strings.TrimSpace(q.sql) == "" && problem == nil {
		return whole, broken(0, "The file holds no statement.")
	}
	return q, problem
}

// badHead is what is wrong with a known key's value.
func badHead(line int, key, value string) *Problem {
	switch key {
	case keyName:
		if strings.ContainsFunc(value, unicode.IsControl) {
			return broken(line, "The name holds a control character.")
		}
	case keyEngine:
		if _, known := engine.ByName(value); value != "" && !known {
			return broken(line, "This dbSelect knows no engine %q.", value)
		}
	case keyKind:
		if value != "" && !config.ValidKind(value) {
			return broken(line, "%q is not a kind: %s.", value, config.KindRule)
		}
	}
	return nil
}

// bytes is the query as its file holds it: a head, a blank line, the SQL, and a final newline. A query that its
// file's name says everything about has no head, so a file written by hand stays as it was written.
func (q queryText) bytes(stem string) []byte {
	sql := withLF(q.sql)
	if q.name == stem && q.engine == "" && q.kind == "" && len(q.more) == 0 {
		bare := []byte(sql + "\n")
		if again, problem := parseQuery(stem, bare); problem == nil && again.name == stem && again.sql == sql {
			return bare
		}
	}
	var out strings.Builder
	write := func(key, value string) {
		out.WriteString(strings.TrimRight("-- "+key+": "+value, " ") + "\n")
	}
	write(keyFormat, strconv.Itoa(Format))
	write(keyName, q.name)
	if q.engine != "" {
		write(keyEngine, q.engine)
	}
	if q.kind != "" {
		write(keyKind, q.kind)
	}
	for _, p := range q.more {
		write(p.key, p.value)
	}
	out.WriteString("\n" + sql + "\n")
	return []byte(out.String())
}

// lines is a chart's SQL as its file holds it, a line of text each, so a change to one line reads as one. A single
// string is read too.
type lines string

func (l lines) MarshalJSON() ([]byte, error) {
	return marshal(strings.Split(strings.ReplaceAll(string(l), "\r\n", "\n"), "\n"))
}

func (l *lines) UnmarshalJSON(data []byte) error {
	var one string
	if json.Unmarshal(data, &one) == nil {
		*l = lines(one)
		return nil
	}
	var many []string
	if err := json.Unmarshal(data, &many); err != nil {
		return errors.New(`"sql" takes the statement's lines, a string each`)
	}
	*l = lines(strings.Join(many, "\n"))
	return nil
}

// The order of a file's keys is the order of these fields, config.ChartSpec's among them. It is forever: a key added
// later goes after every other, where an earlier version writes back what it does not know.
type (
	chartText struct {
		Format int    `json:"dbselect"`
		Title  string `json:"title"`
		Engine string `json:"engine,omitempty"`
		Kind   string `json:"kind,omitempty"`
		SQL    lines  `json:"sql"`
		config.ChartSpec
		ByAI bool `json:"byAI,omitempty"`
		// Unknown is a chart of an earlier dbSelect's config file. A file without either key is a person's.
		Unknown bool `json:"authorUnknown,omitempty"`
	}
	dashboardText struct {
		Format  int    `json:"dbselect"`
		Title   string `json:"title"`
		Engine  string `json:"engine,omitempty"`
		Kind    string `json:"kind,omitempty"`
		Refresh string `json:"refresh,omitempty"`
		// Tiles name each chart as chartName does.
		Tiles []config.Tile `json:"tiles,omitempty"`
	}
)

func (c chartText) check() error {
	switch {
	case strings.TrimSpace(c.Title) == "":
		return errors.New("title is required")
	case strings.TrimSpace(string(c.SQL)) == "":
		return errors.New("sql is required")
	}
	return errors.Join(checkPlace(c.Engine, c.Kind), c.Validate())
}

func (c chartText) author() config.Author {
	switch {
	case c.ByAI:
		return config.AuthorAI
	case c.Unknown:
		return config.AuthorUnknown
	}
	return config.AuthorPerson
}

func (d dashboardText) check() error {
	if strings.TrimSpace(d.Title) == "" {
		return errors.New("title is required")
	}
	return errors.Join(checkPlace(d.Engine, d.Kind), config.Dashboard{Refresh: d.Refresh, Tiles: d.Tiles}.ValidateLayout())
}

func checkPlace(engineName, kind string) error {
	if _, known := engine.ByName(engineName); engineName != "" && !known {
		return fmt.Errorf("this dbSelect knows no engine %q", engineName)
	}
	if kind != "" && !config.ValidKind(kind) {
		return fmt.Errorf("%q is not a kind: %s", kind, config.KindRule)
	}
	return nil
}

// parseJSON reads a chart's or a dashboard's file into T.
func parseJSON[T interface{ check() error }](data []byte) (T, *Problem) {
	var zero, out T
	text, problem := normal(data)
	if problem != nil {
		return zero, problem
	}
	known, err := pruned(reflect.TypeFor[T](), []byte(text))
	if err != nil {
		return zero, jsonProblem(text, err)
	}
	var head struct {
		Format *json.Number `json:"dbselect"`
	}
	if err := json.Unmarshal(known, &head); err != nil || head.Format == nil {
		return zero, broken(0, `The file has no "dbselect" key with the number of its format, such as "dbselect": %d.`, Format)
	}
	number, err := strconv.Atoi(head.Format.String())
	switch {
	case err != nil || number < 1:
		return zero, broken(0, `"dbselect": %s is not the number of a format.`, head.Format)
	case number > Format:
		problem = &Problem{State: Newer, Text: "A newer dbSelect wrote this file."}
	}
	if err = json.Unmarshal(known, &out); err == nil {
		err = out.check()
	}
	switch {
	case err != nil && problem != nil:
		return zero, problem
	case err != nil:
		return zero, jsonProblem(text, err)
	}
	return out, problem
}

// jsonProblem says what is wrong with a JSON file, and on which line where the parser knows.
func jsonProblem(text string, err error) *Problem {
	var syntax *json.SyntaxError
	var twice *twiceError
	var kind *json.UnmarshalTypeError
	line := func(offset int64) int {
		return 1 + strings.Count(text[:min(max(int(offset), 0), len(text))], "\n")
	}
	switch {
	case errors.As(err, &syntax):
		return broken(line(syntax.Offset), "The JSON cannot be read: %v.", err)
	case errors.As(err, &twice):
		return broken(0, "The file has the key %q twice.", twice.key)
	case errors.As(err, &kind):
		return broken(0, "%q cannot hold a JSON %s.", kind.Field, kind.Value)
	}
	return broken(0, "%s.", strings.TrimSuffix(strings.ReplaceAll(err.Error(), "\n", "; "), "."))
}

// formatJSON writes a chart's or a dashboard's file: its keys in their order, one a line, then the keys of the file as
// it was that this version does not know.
func formatJSON(now any, was []byte) ([]byte, error) {
	compact, err := marshal(now)
	if err != nil {
		return nil, err
	}
	if was != nil {
		text, problem := normal(was)
		if problem != nil {
			return nil, problem
		}
		if compact, err = overlay(reflect.TypeOf(now), []byte(text), compact); err != nil {
			return nil, err
		}
	}
	var out bytes.Buffer
	if err := json.Indent(&out, compact, "", "  "); err != nil {
		return nil, err
	}
	out.WriteByte('\n')
	return out.Bytes(), nil
}

// marshal is json.Marshal with <, >, and & as they are: a person reads the file.
func marshal(v any) ([]byte, error) {
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(out.Bytes(), []byte("\n")), nil
}

type member struct {
	key   string
	value json.RawMessage
}

type twiceError struct{ key string }

func (e *twiceError) Error() string { return fmt.Sprintf("the key %q is there twice", e.key) }

// membersOf is a JSON object's members in its own order. A key there twice, which a merge can leave, is an error: a
// parser would drop one of the two unsaid.
func membersOf(raw []byte) ([]member, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	open, err := decoder.Token()
	if err != nil {
		return nil, err
	}
	if open != json.Delim('{') {
		return nil, errors.New("the file is not a JSON object")
	}
	var out []member
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return nil, err
		}
		key, _ := token.(string)
		if slices.ContainsFunc(out, func(m member) bool { return m.key == key }) {
			return nil, &twiceError{key}
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return nil, err
		}
		out = append(out, member{key, value})
	}
	return out, nil
}

func object(members []member) (json.RawMessage, error) {
	out := []byte{'{'}
	for i, m := range members {
		if i > 0 {
			out = append(out, ',')
		}
		key, err := marshal(m.key)
		if err != nil {
			return nil, err
		}
		out = append(append(append(out, key...), ':'), m.value...)
	}
	return append(out, '}'), nil
}

// fieldsOf are a struct's keys and their types, those of an embedded struct among them.
func fieldsOf(t reflect.Type) map[string]reflect.Type {
	out := map[string]reflect.Type{}
	for _, f := range reflect.VisibleFields(t) {
		if key, _, _ := strings.Cut(f.Tag.Get("json"), ","); key != "" && key != "-" {
			out[key] = f.Type
		}
	}
	return out
}

// structOf is the struct a JSON object is read into, through a pointer, and whether t is a list of them.
func structOf(t reflect.Type) (of reflect.Type, list, ok bool) {
	if t.Kind() == reflect.Slice {
		t, list = t.Elem(), true
	}
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	return t, list, t.Kind() == reflect.Struct
}

// pruned is a JSON object with only the keys t has, matched exactly where encoding/json would take "Title" for title.
func pruned(t reflect.Type, raw []byte) (json.RawMessage, error) {
	if !json.Valid(raw) {
		var any json.RawMessage
		return nil, json.Unmarshal(raw, &any)
	}
	members, err := membersOf(raw)
	if err != nil {
		return nil, err
	}
	fields := fieldsOf(t)
	kept := members[:0]
	for _, m := range members {
		field, known := fields[m.key]
		if !known {
			continue
		}
		of, list, nested := structOf(field)
		switch {
		case !nested:
		case !list && m.value[0] == '{':
			if m.value, err = pruned(of, m.value); err != nil {
				return nil, err
			}
		case list && m.value[0] == '[':
			var items []json.RawMessage
			if err := json.Unmarshal(m.value, &items); err != nil {
				return nil, err
			}
			for i, item := range items {
				if item[0] != '{' {
					continue
				}
				if items[i], err = pruned(of, item); err != nil {
					return nil, err
				}
			}
			if m.value, err = marshal(items); err != nil {
				return nil, err
			}
		}
		kept = append(kept, m)
	}
	return object(kept)
}

// overlay is the object now with the keys of was that t does not have after its own, at every depth. An object that is
// gone from now takes what it held along.
func overlay(t reflect.Type, was, now json.RawMessage) (json.RawMessage, error) {
	before, err := membersOf(was)
	if err != nil {
		return nil, err
	}
	members, err := membersOf(now)
	if err != nil {
		return nil, err
	}
	fields := fieldsOf(t)
	for i, m := range members {
		at := slices.IndexFunc(before, func(b member) bool { return b.key == m.key })
		of, list, nested := structOf(fields[m.key])
		if at < 0 || !nested {
			continue
		}
		if list {
			members[i].value, err = overlayList(of, before[at].value, m.value)
		} else if before[at].value[0] == '{' {
			members[i].value, err = overlay(of, before[at].value, m.value)
		}
		if err != nil {
			return nil, err
		}
	}
	for _, b := range before {
		if _, known := fields[b.key]; !known {
			members = append(members, b)
		}
	}
	return object(members)
}

// overlayList lays each item of now over the one of was that is the same column, chart, or reference.
func overlayList(of reflect.Type, was, now json.RawMessage) (json.RawMessage, error) {
	var before, items []json.RawMessage
	if json.Unmarshal(was, &before) != nil {
		return now, nil
	}
	if err := json.Unmarshal(now, &items); err != nil {
		return nil, err
	}
	for i, item := range items {
		at := slices.IndexFunc(before, func(b json.RawMessage) bool { return identity(b) == identity(item) })
		if at < 0 || before[at][0] != '{' {
			continue
		}
		merged, err := overlay(of, before[at], item)
		if err != nil {
			return nil, err
		}
		items[i] = merged
		before = slices.Delete(before, at, at+1)
	}
	return marshal(items)
}

// identity is what names an item of a list: a column's name, a tile's chart, or a reference's label and value.
func identity(raw json.RawMessage) string {
	var item struct {
		Column, Chart, Label string
		Value                json.Number
	}
	_ = json.Unmarshal(raw, &item)
	return strings.Join([]string{item.Column, item.Chart, item.Label, item.Value.String()}, "\x00")
}

// canonical is a JSON text's bytes with its keys in order and no layout: a sentence of what it says.
func canonical(data []byte) ([]byte, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var v map[string]any
	if err := decoder.Decode(&v); err != nil {
		return nil, err
	}
	// A statement is one text, whether its file holds its lines or a single string.
	if many, ok := v["sql"].([]any); ok {
		var text []string
		for _, line := range many {
			if s, ok := line.(string); ok {
				text = append(text, s)
			}
		}
		v["sql"] = strings.Join(text, "\n")
	}
	return marshal(v)
}
