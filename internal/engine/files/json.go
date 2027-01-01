package files

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/csvfile"
	"github.com/MicahParks/dbselect/internal/engine/sqlite/filedb"
	"github.com/MicahParks/dbselect/internal/jsonfile"
)

// The kinds of problem a JSON file's rows have.
const (
	jsonBad = csvfile.FormatProblem + iota
	jsonOdd
	jsonTwice
	jsonUnreadable
)

const (
	// longestObject bounds the one object of a file that is a row, or is searched for its arrays while it is opened.
	longestObject = 64 << 20
	// searchedBytes is how far into a file of one object its arrays are looked for.
	searchedBytes = 256 << 20
	// everyLevel is as many levels as nested objects have.
	everyLevel = 100
)

var (
	errWideJSON = errors.New("it is JSON in UTF-16. Save it as UTF-8, and open that")
	errUnended  = errors.New("it ends before its array does")
	errNoArray  = errors.New("it is not an array")
	utf8Mark    = []byte("\xEF\xBB\xBF")
)

// jsonLike reports a file that begins as JSON does. One that is not named as JSON has to hold a whole first value.
func jsonLike(head []byte, whole, named bool) bool {
	if named {
		return true
	}
	at := jsonfile.Space(head, len(utf8Mark)*btoi(bytes.HasPrefix(head, utf8Mark)))
	if at == len(head) || head[at] != '{' && head[at] != '[' {
		return false
	}
	if head[at] == '[' {
		// The first element, or none: a log's line may begin with a bracket too.
		if at = jsonfile.Space(head, at+1); at < len(head) && head[at] == ']' {
			return true
		}
		if at < len(head) && head[at] != '{' && head[at] != '[' {
			return whole && isJSON(head)
		}
	}
	_, _, err := jsonfile.Skip(head, at)
	return err == nil || errors.Is(err, jsonfile.ErrShort) && !whole
}

func isJSON(whole []byte) bool {
	end, _, err := jsonfile.Skip(whole, 0)
	return err == nil && jsonfile.Space(whole, end) == len(whole)
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// jsonFile is the format of a JSON file's rows.
type jsonFile struct {
	path             string
	layout, detected *dbselectv1.JsonLayout
	arrays           []*dbselectv1.JsonArray
	size             int64
	// cut says that the file ends before its one object does.
	cut bool
}

func openJSON(path, name string, given *dbselectv1.JsonLayout) (*csvTable, error) {
	j := &jsonFile{path: path}
	file, err := csvfile.OpenContent(path, func(file *os.File, stat os.FileInfo) (csvfile.Content, error) {
		j.size = stat.Size()
		return j.content(file, given)
	}, csvfile.Options{})
	if err != nil {
		return nil, err
	}
	return &csvTable{name: name, file: file, format: j, named: true}, nil
}

// content finds what the rows are and where they begin.
func (j *jsonFile) content(file io.ReaderAt, given *dbselectv1.JsonLayout) (csvfile.Content, error) {
	none := csvfile.Content{}
	head := make([]byte, min(sniffed, j.size))
	if _, err := io.ReadFull(io.NewSectionReader(file, 0, j.size), head); err != nil {
		return none, err
	}
	start := int64(0)
	switch {
	case bytes.HasPrefix(head, utf8Mark):
		start = int64(len(utf8Mark))
	case bytes.HasPrefix(head, []byte("\xFF\xFE")), bytes.HasPrefix(head, []byte("\xFE\xFF")), len(head) > 1 && (head[0] == 0 || head[1] == 0):
		return none, errWideJSON
	}
	detected, begin, err := j.find(file, start)
	if err != nil {
		return none, err
	}
	j.detected = detected
	j.layout = proto.CloneOf(detected)
	if given.HasRows() && given.GetRows() != detected.GetRows() || given.GetPath() != "" {
		if err := j.asked(given); err != nil {
			return none, err
		}
	}
	if given.HasLevels() {
		j.layout.SetLevels(min(given.GetLevels(), everyLevel))
	}
	out := csvfile.Content{Bytes: file, Start: begin, End: j.size}
	rows, levels := j.layout.GetRows(), int(j.layout.GetLevels())
	switch rows {
	case dbselectv1.JsonRows_JSON_ROWS_LINES:
		out.Start = start
		out.Begin = func(raw []byte, from int, _ int64) int {
			i := bytes.IndexByte(raw[from-1:], '\n')
			if i < 0 || from+i == len(raw) {
				return -1
			}
			return from + i
		}
	case dbselectv1.JsonRows_JSON_ROWS_VALUES, dbselectv1.JsonRows_JSON_ROWS_OBJECT:
		out.Start = start
	case dbselectv1.JsonRows_JSON_ROWS_ARRAY, dbselectv1.JsonRows_JSON_ROWS_INSIDE:
		if rows == dbselectv1.JsonRows_JSON_ROWS_INSIDE {
			at := slices.IndexFunc(j.arrays, func(a *dbselectv1.JsonArray) bool { return a.GetPath() == j.layout.GetPath() })
			if at < 0 {
				return none, fmt.Errorf("it holds no array at %s", j.layout.GetPath())
			}
			out.Start = j.starts(file, start)[at]
		}
		out.Begin, out.Behind = betweenElements(file, out.Start, j.size)
		out.Unended = errUnended
	}
	out.Reader = func() csvfile.RowReader { return &jsonRows{rows: rows, levels: levels} }
	return out, nil
}

// asked takes what a request sets, where the file can be read so.
func (j *jsonFile) asked(given *dbselectv1.JsonLayout) error {
	was, rows := j.detected.GetRows(), given.GetRows()
	array := was == dbselectv1.JsonRows_JSON_ROWS_ARRAY
	inside := was == dbselectv1.JsonRows_JSON_ROWS_INSIDE || was == dbselectv1.JsonRows_JSON_ROWS_OBJECT
	if !given.HasRows() {
		rows = was
	}
	switch rows {
	case dbselectv1.JsonRows_JSON_ROWS_ARRAY:
		if !array {
			return errNoArray
		}
	case dbselectv1.JsonRows_JSON_ROWS_INSIDE:
		if !inside || len(j.arrays) == 0 {
			return errors.New("it holds no array inside an object")
		}
		if given.GetPath() != "" {
			j.layout.SetPath(given.GetPath())
		}
	case dbselectv1.JsonRows_JSON_ROWS_OBJECT:
		if !inside {
			return errors.New("it is not one object")
		}
		if j.size > longestObject {
			return fmt.Errorf("it is one object of more than %d MB, which no row holds", longestObject>>20)
		}
		j.layout.ClearPath()
	}
	j.layout.SetRows(rows)
	return nil
}

func jsonLayout(rows dbselectv1.JsonRows, path string) *dbselectv1.JsonLayout {
	out := dbselectv1.JsonLayout_builder{Rows: &rows, Levels: proto.Uint32(0)}
	if path != "" {
		out.Path = &path
	}
	return out.Build()
}

// find tells what a file's rows are, and where the first begins where that is not the file's own start.
func (j *jsonFile) find(file io.ReaderAt, start int64) (*dbselectv1.JsonLayout, int64, error) {
	var raw []byte
	for length := int64(sniffed); ; length *= 8 {
		raw = make([]byte, min(length, longestObject, j.size-start))
		if _, err := file.ReadAt(raw, start); err != nil && !errors.Is(err, io.EOF) {
			return nil, 0, err
		}
		whole := start+int64(len(raw)) == j.size
		at := jsonfile.Space(raw, 0)
		if at == len(raw) {
			if whole {
				return nil, 0, csvfile.ErrEmpty
			}
			if length >= longestObject {
				return nil, 0, errors.New("it does not read as JSON")
			}
			continue
		}
		if raw[at] == '[' {
			return jsonLayout(dbselectv1.JsonRows_JSON_ROWS_ARRAY, ""), start + int64(at) + 1, nil
		}
		end, _, err := jsonfile.Skip(raw, at)
		if errors.Is(err, jsonfile.ErrShort) && !whole && length < longestObject {
			if line := bytes.IndexByte(raw[at:], '\n'); line < 0 || !lineOf(raw[at:]) {
				continue
			}
		}
		if err != nil {
			if lineOf(raw[at:]) {
				return jsonLayout(dbselectv1.JsonRows_JSON_ROWS_LINES, ""), start, nil
			}
			if raw[at] == '{' && errors.Is(err, jsonfile.ErrShort) {
				// An object too long to be a row, or cut short: its arrays are what can be read.
				return j.inside(file, start)
			}
			return nil, 0, fmt.Errorf("it does not read as JSON: line 1 has %w", err)
		}
		after := jsonfile.Space(raw, end)
		switch {
		case after == len(raw) && !whole && length < longestObject:
			continue
		case after < len(raw) && bytes.IndexByte(raw[at:end], '\n') >= 0:
			return jsonLayout(dbselectv1.JsonRows_JSON_ROWS_VALUES, ""), start, nil
		case after < len(raw), raw[at] != '{':
			return jsonLayout(dbselectv1.JsonRows_JSON_ROWS_LINES, ""), start, nil
		}
		return j.inside(file, start)
	}
}

// lineOf reports text whose first lines are each JSON, one of them at least and not all of them words.
func lineOf(raw []byte) bool {
	good := 0
	for i := 0; i < 20 && len(raw) > 0; i++ {
		line, rest, more := bytes.Cut(raw, []byte("\n"))
		if !more && i > 0 {
			break
		}
		raw = rest
		if end, kind, err := jsonfile.Skip(line, 0); err == nil && jsonfile.Space(line, end) == len(line) && kind == jsonfile.Object {
			good++
		}
	}
	return good > 0
}

// inside looks for the arrays in a file of one object: the one that holds the most objects gives the rows.
func (j *jsonFile) inside(file io.ReaderAt, start int64) (*dbselectv1.JsonLayout, int64, error) {
	found, ended, err := jsonfile.Arrays(io.NewSectionReader(file, start, j.size-start), searchedBytes)
	if err != nil {
		return nil, 0, err
	}
	j.cut = !ended && j.size-start <= searchedBytes
	best := -1
	for i, a := range found {
		j.arrays = append(j.arrays, dbselectv1.JsonArray_builder{Path: &a.Path, Elements: proto.Uint64(uint64(a.Elements)), Objects: proto.Uint64(uint64(a.Objects))}.Build())
		if a.Objects > 0 && (best < 0 || a.Objects > found[best].Objects) {
			best = i
		}
	}
	if best < 0 {
		if j.size > longestObject {
			return nil, 0, fmt.Errorf("it is one object of more than %d MB, and holds no array of objects", longestObject>>20)
		}
		return jsonLayout(dbselectv1.JsonRows_JSON_ROWS_OBJECT, ""), start, nil
	}
	return jsonLayout(dbselectv1.JsonRows_JSON_ROWS_INSIDE, found[best].Path), start + found[best].Start, nil
}

func (j *jsonFile) starts(file io.ReaderAt, start int64) []int64 {
	found, _, _ := jsonfile.Arrays(io.NewSectionReader(file, start, j.size-start), searchedBytes)
	out := make([]int64, len(j.arrays))
	for i := range out {
		if i < len(found) {
			out[i] = start + found[i].Start
		}
	}
	return out
}

// betweenElements guesses where an array's elements begin by what stands between its first two, which most writers
// repeat to the last. It is nil where the first two do not show it.
func betweenElements(file io.ReaderAt, start, size int64) (begin func(raw []byte, from int, off int64) int, behind int64) {
	raw := make([]byte, min(sniffed, size-start))
	if n, err := file.ReadAt(raw, start); err != nil && n < len(raw) {
		return nil, 0
	}
	at := jsonfile.Space(raw, 0)
	end, kind, err := jsonfile.Skip(raw, at)
	if err != nil || kind != jsonfile.Object {
		return nil, 0
	}
	comma := jsonfile.Space(raw, end)
	next := jsonfile.Space(raw, min(comma+1, len(raw)))
	if next >= len(raw) || raw[comma] != ',' || raw[next] != '{' {
		return nil, 0
	}
	between, first := raw[end-1:next+1], comma-end+2
	// The element's first name tells it from an object nested in one.
	name := jsonfile.Space(raw, next+1)
	if name < len(raw) && raw[name] == '"' {
		if stop := bytes.IndexByte(raw[name+1:], '"'); stop >= 0 {
			between = raw[end-1 : name+stop+2]
		}
	}
	return func(raw []byte, from int, _ int64) int {
		back := max(0, from-first)
		i := bytes.Index(raw[back:], between)
		if i < 0 {
			return -1
		}
		return back + i + first
	}, int64(first)
}

// jsonRows reads the rows of a JSON file.
type jsonRows struct {
	rows   dbselectv1.JsonRows
	levels int
	name   []byte
	twice  bool
}

func (r *jsonRows) Read(raw []byte, at int, last bool, row *csvfile.Cells) (int, bool, error) {
	if r.rows == dbselectv1.JsonRows_JSON_ROWS_LINES {
		return r.line(raw, at, last, row)
	}
	start := jsonfile.Space(raw, at)
	if start == len(raw) {
		if !last {
			return at, false, nil
		}
		if r.rows == dbselectv1.JsonRows_JSON_ROWS_ARRAY || r.rows == dbselectv1.JsonRows_JSON_ROWS_INSIDE {
			return at, false, errUnended
		}
		row.None = true
		return start, true, nil
	}
	array := r.rows == dbselectv1.JsonRows_JSON_ROWS_ARRAY || r.rows == dbselectv1.JsonRows_JSON_ROWS_INSIDE
	if array && raw[start] == ']' {
		if r.rows == dbselectv1.JsonRows_JSON_ROWS_ARRAY {
			switch after := jsonfile.Space(raw, start+1); {
			case after < len(raw):
				return at, false, &jsonfile.SyntaxError{Offset: after - at, What: "there is more after the array's end"}
			case !last:
				return at, false, nil
			}
		}
		row.End = true
		return start + 1, true, nil
	}
	end, err := r.value(raw, start, row)
	if err == nil && end == len(raw) && !last {
		// A number may go on.
		return at, false, nil
	}
	if err == nil && array {
		switch end = jsonfile.Space(raw, end); {
		case end == len(raw) && !last:
			return at, false, nil
		case end == len(raw):
		case raw[end] == ',':
			end++
		case raw[end] != ']':
			err = &jsonfile.SyntaxError{Offset: end, What: fmt.Sprintf("%q where a comma or ] belongs", raw[end])}
		}
	}
	if err == nil && r.rows == dbselectv1.JsonRows_JSON_ROWS_OBJECT && jsonfile.Space(raw, end) < len(raw) {
		err = &jsonfile.SyntaxError{Offset: jsonfile.Space(raw, end), What: "there is more after the object's end"}
	}
	if errors.Is(err, jsonfile.ErrShort) && !last {
		return at, false, nil
	}
	if wrong, ok := errors.AsType[*jsonfile.SyntaxError](err); ok {
		return at, false, &jsonfile.SyntaxError{Offset: wrong.Offset - at, What: wrong.What}
	}
	return end, err == nil, err
}

func (r *jsonRows) line(raw []byte, at int, last bool, row *csvfile.Cells) (int, bool, error) {
	end, next := len(raw), len(raw)
	if i := bytes.IndexByte(raw[at:], '\n'); i >= 0 {
		end, next = at+i, at+i+1
	} else if !last {
		return at, false, nil
	}
	start := jsonfile.Space(raw[:end], at)
	if start == end {
		row.None = true
		return next, true, nil
	}
	if after, err := r.value(raw[:end], start, row); err != nil || jsonfile.Space(raw[:end], after) < end {
		row.Clear()
		row.Problems = append(row.Problems, csvfile.CellProblem{Kind: jsonBad, Column: -1})
	}
	return next, true, nil
}

var valueName = []byte("value")

// value reads one row's value into its cells.
func (r *jsonRows) value(raw []byte, at int, row *csvfile.Cells) (int, error) {
	r.name, r.twice = r.name[:0], false
	if raw[at] != '{' {
		end, kind, err := jsonfile.Skip(raw, at)
		if err != nil {
			return end, err
		}
		column := row.Column(valueName)
		r.set(row, column, raw[at:end], kind)
		row.Problems = append(row.Problems, csvfile.CellProblem{Kind: jsonOdd, Column: column})
		return end, nil
	}
	end, err := r.members(raw, at, 0, row)
	if err == nil && r.twice {
		row.Problems = append(row.Problems, csvfile.CellProblem{Kind: jsonTwice, Column: -1})
	}
	return end, err
}

func (r *jsonRows) members(raw []byte, at, level int, row *csvfile.Cells) (int, error) {
	prefix := len(r.name)
	return jsonfile.Members(raw, at, func(m jsonfile.Member) {
		name, _ := jsonfile.AppendText(r.name[:prefix], m.Name)
		r.name = name
		if m.Kind == jsonfile.Object && level < r.levels && jsonfile.Space(m.Value, 1) < len(m.Value)-1 {
			r.name = append(r.name, '.')
			_, _ = r.members(m.Value, 0, level+1, row)
			r.name = r.name[:prefix]
			return
		}
		r.set(row, row.Column(name), m.Value, m.Kind)
	})
}

func (r *jsonRows) set(row *csvfile.Cells, column int, value []byte, kind jsonfile.Kind) {
	cell := csvfile.Cell{Text: value}
	from := len(row.Buf)
	switch kind {
	case jsonfile.Null:
		cell.Text = nil
	case jsonfile.Bool:
		cell.May = csvfile.OfKinds(csvfile.Boolean)
	case jsonfile.Number:
		cell.May = csvfile.NumberKinds(value)
	case jsonfile.String:
		var whole bool
		if row.Buf, whole = jsonfile.AppendText(row.Buf, value); !whole {
			row.Problems = append(row.Problems, csvfile.CellProblem{Kind: jsonUnreadable, Column: column})
		}
		cell.Text = text(row.Buf[from:])
		cell.May = csvfile.MomentKinds(cell.Text)
	default:
		row.Buf = jsonfile.AppendCompact(row.Buf, value)
		cell.Text, cell.May = text(row.Buf[from:]), csvfile.OfKinds(csvfile.JSON)
	}
	if !row.Set(column, cell) {
		r.twice = true
	}
}

// text is a value that is there, though it may be empty.
func text(v []byte) []byte {
	if v == nil {
		return []byte{}
	}
	return v[:len(v):len(v)]
}

func (j *jsonFile) describe(t *csvTable, out *dbselectv1.OpenFile_builder) {
	out.File = dbselectv1.DataFile_builder{Path: &j.path, Json: j.layout}.Build()
	out.DetectedJson, out.Arrays = j.detected, j.arrays
	if other := namedOtherwise(j.path, kindJSON); other != "" {
		out.NamedOtherwise = &other
	}
	s := t.file.Stats()
	add := func(kind csvfile.ProblemKind, title, detail string) {
		if n := s.Found[kind]; n > 0 {
			out.Issues = append(out.Issues, dbselectv1.FileIssue_builder{Id: new(j.issue(kind)), Title: &title, Detail: &detail, Count: proto.Uint64(uint64(n))}.Build())
		}
	}
	add(jsonBad, "Lines that are not JSON", "Each is a row all the same, with no value in it.")
	if s.Found[jsonOdd] < s.Rows {
		add(jsonOdd, "Not an object", "What it holds is in the column value.")
	}
	add(jsonTwice, "A key twice in one object", "The last is used.")
	add(jsonUnreadable, "Text that is not all characters", "What does not read as UTF-8 is shown as \uFFFD.")
	if j.cut && s.Done && s.Err == nil {
		out.Issues = append(out.Issues, dbselectv1.FileIssue_builder{
			Id: new("cut"), Title: new("The file is cut short"), Detail: new("It ends before its object does. This array is whole, and what followed it is not in the file."), Count: proto.Uint64(1),
		}.Build())
	}
}

func (*jsonFile) issue(kind csvfile.ProblemKind) string {
	return map[csvfile.ProblemKind]string{jsonBad: "not-json", jsonOdd: "not-object", jsonTwice: "twice", jsonUnreadable: "unreadable"}[kind]
}

func (*jsonFile) malformed(r *csvfile.Row) string {
	for _, p := range r.Problems() {
		if p.Kind == jsonBad {
			return "it is not JSON"
		}
	}
	return ""
}

func (j *jsonFile) failure(t *csvTable, err error) string {
	row, ok := errors.AsType[*csvfile.RowError](err)
	if !ok {
		return err.Error()
	}
	before := ""
	if rows := t.file.Stats().Rows; rows > 0 {
		before = fmt.Sprintf(" The %s before it are shown.", countOf(rows, "row"))
		if rows == 1 {
			before = " The row before it is shown."
		}
	}
	if errors.Is(err, errUnended) {
		return "It ends before its array does." + before
	}
	if errors.Is(err, jsonfile.ErrShort) {
		return fmt.Sprintf("It ends inside row %s.%s", grouped(row.Row), before)
	}
	wrong, ok := errors.AsType[*jsonfile.SyntaxError](err)
	if !ok {
		return fmt.Sprintf("Row %s can't be read: %v.%s", grouped(row.Row), row.Err, before)
	}
	line, column := place(j.path, t.file.Stopped()+int64(wrong.Offset))
	return fmt.Sprintf("It can't be read past line %s, column %s: %s.%s", grouped(line), grouped(column), wrong.What, before)
}

// place is the line and the column of a byte of a file, each from 1.
func place(path string, offset int64) (line, column int64) {
	f, err := os.Open(path)
	if err != nil {
		return 0, 0
	}
	defer func() { _ = f.Close() }()
	line, column = 1, 1
	left := io.LimitReader(f, offset)
	b := make([]byte, 1<<20)
	for {
		n, err := left.Read(b)
		line += int64(bytes.Count(b[:n], []byte("\n")))
		if i := bytes.LastIndexByte(b[:n], '\n'); i >= 0 {
			column = int64(n - i)
		} else {
			column += int64(n)
		}
		if err != nil {
			return line, column
		}
	}
}

func countOf(n int64, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return grouped(n) + " " + what + "s"
}

// grouped is a count with its thousands apart.
func grouped(n int64) string {
	s := strconv.FormatInt(n, 10)
	var out []string
	for ; len(s) > 3; s = s[:len(s)-3] {
		out = append(out, s[len(s)-3:])
	}
	out = append(out, s)
	slices.Reverse(out)
	return strings.Join(out, ",")
}

// preview is the first rows of a table that is not CSV.
func (t *csvTable) preview(ctx context.Context, limit int) (*dbselectv1.FilePreview, error) {
	var rows []*dbselectv1.Row
	err := t.file.Page(ctx, 0, limit, func(r *csvfile.Row) error {
		rows = append(rows, t.rowProto(r, 0))
		return nil
	})
	if err != nil {
		return nil, err
	}
	columns := t.Columns()
	for _, row := range rows {
		t.pad(row, len(columns))
	}
	return dbselectv1.FilePreview_builder{Result: dbselectv1.ResultSet_builder{Columns: filedb.ResultColumns(columns), Rows: rows}.Build()}.Build(), nil
}
