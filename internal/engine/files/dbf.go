package files

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/csvfile"
	"github.com/MicahParks/dbselect/internal/dbffile"
	"github.com/MicahParks/dbselect/internal/infile"
)

// The kinds of problem a dBASE file's cells have.
const (
	dbfOverflow = csvfile.FormatProblem + iota
	dbfDate
	dbfMemo
	dbfUnreadable
)

// tallyDeleted is a row marked deleted, in the column that says so.
const tallyDeleted csvfile.Tally = 1

// unstatedEncoding is what a file that states no encoding is read in.
const unstatedEncoding = "windows-1252"

// dbfTable is an open dBASE file, with its memo file.
type dbfTable struct {
	*csvTable
	format *dbfFile
}

func (d *dbfTable) tables() []fileTable { return []fileTable{d.csvTable} }

func (d *dbfTable) close() {
	d.csvTable.close()
	if d.format.memoFile != nil {
		_ = d.format.memoFile.Close()
	}
}

// dbfFile is the format of a dBASE file's rows.
type dbfFile struct {
	path             string
	table            *dbffile.Table
	layout, detected *dbselectv1.DbfLayout
	// stated is what states the encoding, and unknown what it states where that is not read.
	stated, unknown string
	shapes          bool
	memos           *dbffile.Memos
	memoFile        *os.File
	missing         string
	promised, extra int64
}

func openDBF(path, name string, given *dbselectv1.DbfLayout) (*dbfTable, error) {
	d := &dbfFile{path: path}
	file, err := csvfile.OpenContent(path, func(file *os.File, stat os.FileInfo) (csvfile.Content, error) {
		return d.content(file, stat.Size(), given)
	}, csvfile.Options{})
	if err != nil {
		if d.memoFile != nil {
			_ = d.memoFile.Close()
		}
		return nil, err
	}
	return &dbfTable{csvTable: &csvTable{name: name, file: file, format: d, exact: d.exact()}, format: d}, nil
}

// beside is the path of a regular file with the same name as another but for its extension, in any case of its
// letters, empty where there is none. A link is none: what came with a table from someone else may lead to any file.
func beside(path string, exts ...string) string {
	folder, base := filepath.Split(path)
	stem := strings.TrimSuffix(base, filepath.Ext(base))
	is := func(name string) bool {
		stat, err := os.Lstat(folder + name)
		// A file that the cloud holds is irregular on Windows.
		return err == nil && stat.Mode().Type()&^fs.ModeIrregular == 0
	}
	for _, ext := range exts {
		for _, name := range []string{stem + ext, stem + strings.ToUpper(ext)} {
			if is(name) {
				return folder + name
			}
		}
	}
	entries, _ := os.ReadDir(filepath.Clean(folder + "."))
	for _, ext := range exts {
		for _, e := range entries {
			if strings.EqualFold(e.Name(), stem+ext) && is(e.Name()) {
				return folder + e.Name()
			}
		}
	}
	return ""
}

// codePage is what a .cpg file beside a table states, and that file's name.
func codePage(path string) (text, from string) {
	at := beside(path, ".cpg")
	if at == "" {
		return "", ""
	}
	f, _, err := infile.Open(at)
	if err != nil {
		return "", ""
	}
	defer func() { _ = f.Close() }()
	b, _ := io.ReadAll(io.LimitReader(f, 64))
	if !utf8.Valid(b) {
		return "", ""
	}
	return strings.TrimSpace(strings.TrimPrefix(string(b), "\ufeff")), filepath.Base(at)
}

func (d *dbfFile) content(file *os.File, size int64, given *dbselectv1.DbfLayout) (csvfile.Content, error) {
	none := csvfile.Content{}
	table, err := dbffile.Read(file, size)
	if err != nil {
		return none, err
	}
	if len(table.Fields) >= csvfile.MaxColumns {
		return none, fmt.Errorf("it has %d columns, more than the %d a table is read with", len(table.Fields), csvfile.MaxColumns-1)
	}
	d.table = table
	encoding := unstatedEncoding
	if text, from := codePage(d.path); text != "" {
		if name := dbffile.Named(text); name != "" {
			encoding, d.stated = name, from
		} else {
			d.unknown = fmt.Sprintf("%s names %s", from, text)
		}
	}
	if d.stated == "" && table.Encoding != "" {
		encoding, d.stated, d.unknown = table.Encoding, "the file", ""
	} else if d.stated == "" && d.unknown == "" && table.Driver != 0 {
		d.unknown = fmt.Sprintf("the file names the one that dBASE numbers %d", table.Driver)
	}
	d.detected = dbselectv1.DbfLayout_builder{Encoding: proto.String(encoding), Deleted: dbselectv1.DbfDeleted_DBF_DELETED_LEAVE_OUT.Enum()}.Build()
	d.layout = proto.CloneOf(d.detected)
	if given.HasEncoding() {
		encoding = strings.ToLower(given.GetEncoding())
		if _, ok := dbffile.EncodingOf(encoding); !ok {
			return none, fmt.Errorf("%q is not an encoding a dBASE file is read in", given.GetEncoding())
		}
		d.layout.SetEncoding(encoding)
	}
	if given.GetDeleted() != dbselectv1.DbfDeleted_DBF_DELETED_UNSPECIFIED {
		d.layout.SetDeleted(given.GetDeleted())
	}
	if table.Memos() {
		if err := d.openMemos(); err != nil {
			return none, err
		}
	}
	d.shapes = beside(d.path, ".shp") != ""
	rows := table.Whole(size)
	d.promised, d.extra = table.Records, table.Extra(file, size)
	out := csvfile.Content{Bytes: file, Start: table.Start, End: table.Start + rows*int64(table.Width), Names: []string{}}
	if d.marks() {
		name := "deleted"
		for slices.ContainsFunc(table.Fields, func(f dbffile.Field) bool { return strings.EqualFold(string(f.Name), name) }) {
			name += "_row"
		}
		out.Names, out.Kinds = append(out.Names, name), append(out.Kinds, csvfile.Boolean)
	}
	text, _ := dbffile.EncodingOf(encoding)
	for _, f := range table.Fields {
		out.Names, out.Kinds = append(out.Names, string(text.Append(nil, f.Name))), append(out.Kinds, dbfKinds[f.Kind])
	}
	width := int64(table.Width)
	out.Begin = func(raw []byte, from int, off int64) int {
		if past := (off - table.Start) % width; past > 0 {
			from += int(width - past)
		}
		if from >= len(raw) {
			return -1
		}
		return from
	}
	out.Reader = func() csvfile.RowReader {
		text, _ := dbffile.EncodingOf(encoding)
		return &dbfRows{dbfFile: d, encoding: text}
	}
	return out, nil
}

var dbfKinds = map[dbffile.Kind]csvfile.Kind{
	dbffile.Number: csvfile.Number, dbffile.Integer: csvfile.Integer, dbffile.Currency: csvfile.Number, dbffile.Double: csvfile.Number,
	dbffile.Date: csvfile.Date, dbffile.Moment: csvfile.Timestamp, dbffile.Bool: csvfile.Boolean,
}

// exact are the columns SQL reads as text that sorts as a number: one with more digits than a 64-bit float keeps, or a
// 64-bit integer, and money, which has four decimals of such an integer.
func (d *dbfFile) exact() []bool {
	out := make([]bool, btoi(d.marks()), len(d.table.Fields)+1)
	for _, f := range d.table.Fields {
		wide := f.Kind == dbffile.Currency
		switch {
		case f.Type != 'N' && f.Type != 'F':
		case f.Kind == dbffile.Integer:
			wide = f.Width > 18
		default:
			wide = f.Width-btoi(f.Decimals > 0) > 15
		}
		out = append(out, wide)
	}
	return out
}

// marks says that the rows marked deleted are shown, and so a column that tells them.
func (d *dbfFile) marks() bool {
	return d.layout.GetDeleted() != dbselectv1.DbfDeleted_DBF_DELETED_LEAVE_OUT
}

// openMemos opens the memo file beside the table, or keeps the name of the one that is not there.
func (d *dbfFile) openMemos() error {
	exts := []string{".dbt", ".fpt"}
	if strings.Contains(d.table.Version, "FoxPro") {
		slices.Reverse(exts)
	}
	at := beside(d.path, exts...)
	if at == "" {
		base := filepath.Base(d.path)
		d.missing = strings.TrimSuffix(base, filepath.Ext(base)) + exts[0]
		return nil
	}
	file, stat, err := infile.Open(at)
	if err != nil {
		return err
	}
	d.memoFile = file
	if d.memos, err = dbffile.OpenMemos(file, stat.Size(), strings.EqualFold(filepath.Ext(at), ".fpt")); err != nil {
		return fmt.Errorf("its memo file %s can't be read: %w", filepath.Base(at), err)
	}
	return nil
}

// dbfRows reads a dBASE file's records.
type dbfRows struct {
	*dbfFile
	encoding *dbffile.Encoding
	// raw and past are what was read last, and budget what is left of the memos for it.
	raw    *byte
	past   int
	budget int64
}

func (r *dbfRows) Read(raw []byte, at int, _ bool, row *csvfile.Cells) (int, bool, error) {
	next := at + r.table.Width
	if next > len(raw) {
		return at, false, nil
	}
	if r.raw != &raw[0] || at < r.past {
		r.raw, r.budget = &raw[0], r.memos.Budget()
	}
	r.past = at
	record := raw[at:next]
	if record[0] == 0x1A {
		return at, false, dbffile.ErrEndMark
	}
	deleted, column := dbffile.Deleted(record), 0
	switch r.layout.GetDeleted() {
	case dbselectv1.DbfDeleted_DBF_DELETED_LEAVE_OUT:
		row.LeftOut = deleted
	case dbselectv1.DbfDeleted_DBF_DELETED_ONLY:
		row.LeftOut = !deleted
	}
	if row.LeftOut {
		return next, true, nil
	}
	if r.marks() {
		mark := csvfile.Cell{Text: []byte("false"), May: csvfile.OfKinds(csvfile.Boolean)}
		if deleted {
			mark.Text, mark.Tally = []byte("true"), tallyDeleted
		}
		row.Set(0, mark)
		column = 1
	}
	for i := range r.table.Fields {
		f := &r.table.Fields[i]
		from := len(row.Buf)
		buf, state, size := r.table.Value(row.Buf, record, f, r.encoding, r.memos, &r.budget)
		row.Buf = buf
		cell := csvfile.Cell{May: csvfile.OfKinds(dbfKinds[f.Kind])}
		problem := func(kind csvfile.ProblemKind) {
			row.Problems = append(row.Problems, csvfile.CellProblem{Kind: kind, Column: column + i})
		}
		switch state {
		case dbffile.Given:
			cell.Text = text(buf[from:])
			if (f.Kind == dbffile.Text || f.Kind == dbffile.Memo) && lost(cell.Text) {
				problem(dbfUnreadable)
			}
		case dbffile.Overflow:
			cell.Note = "overflow"
			problem(dbfOverflow)
		case dbffile.NoDate:
			cell.Note = string(buf[from:])
			problem(dbfDate)
		case dbffile.NoMemo:
			cell.Note = "no memo file"
		case dbffile.BadMemo:
			cell.Note = "not in the memo file"
			problem(dbfMemo)
		case dbffile.Bytes:
			cell.Note = "binary, " + countOf(size, "byte")
		case dbffile.NotRead:
			cell.Note = "not read"
		}
		row.Set(column+i, cell)
	}
	return next, true, nil
}

// lost reports text with what an encoding gives for a byte it has no character for: U+FFFD, or a control that no
// program writes.
func lost(text []byte) bool {
	return bytes.ContainsFunc(text, func(r rune) bool { return r == utf8.RuneError || r >= 0x80 && r < 0xA0 })
}

func (d *dbfFile) describe(t *csvTable, out *dbselectv1.OpenFile_builder) {
	out.File = dbselectv1.DataFile_builder{Path: &d.path, Dbf: d.layout}.Build()
	out.DetectedDbf = d.detected
	if other := namedOtherwise(d.path, kindDBF); other != "" {
		out.NamedOtherwise = &other
	}
	stats := t.file.Stats()
	facts := dbselectv1.DbfFacts_builder{Version: &d.table.Version, EncodingFrom: &d.stated, Shapefile: &d.shapes}
	switch d.layout.GetDeleted() {
	case dbselectv1.DbfDeleted_DBF_DELETED_LEAVE_OUT:
		facts.DeletedRows = proto.Uint64(uint64(stats.LeftOut))
	case dbselectv1.DbfDeleted_DBF_DELETED_ONLY:
		facts.DeletedRows = proto.Uint64(uint64(stats.Rows))
	default:
		facts.DeletedRows = proto.Uint64(uint64(t.file.Tallies()[0][tallyDeleted]))
	}
	columns := t.file.Columns()[btoi(d.marks()):]
	if d.missing != "" {
		facts.MissingMemo = &d.missing
		for i, f := range d.table.Fields {
			if f.Kind == dbffile.Memo {
				facts.MemoColumns = append(facts.MemoColumns, columns[i].Name)
			}
		}
	}
	if whole := d.table.Whole(stats.Size); whole < d.promised {
		facts.Promised = proto.Uint64(uint64(d.promised))
	}
	out.DbfFacts = facts.Build()
	add := func(id, title, detail string, count int64) {
		if count > 0 {
			out.Issues = append(out.Issues, dbselectv1.FileIssue_builder{Id: &id, Title: &title, Detail: &detail, Count: proto.Uint64(uint64(count))}.Build())
		}
	}
	add(d.issue(dbfOverflow), "Numbers too wide for their field", "The file holds asterisks where a number did not fit. They are NULL to SQL.", stats.Found[dbfOverflow])
	add(d.issue(dbfDate), "Dates that are no date", "What the file holds in their place is shown. They are NULL to SQL.", stats.Found[dbfDate])
	add(d.issue(dbfMemo), "Memos that point outside the memo file", "The memo file does not hold what these rows name. They are NULL to SQL.", stats.Found[dbfMemo])
	add(d.issue(dbfUnreadable), "Text the encoding can't read", fmt.Sprintf("It holds bytes that are no character in %s. Choose another encoding if its letters look wrong.", d.layout.GetEncoding()), stats.Found[dbfUnreadable])
	add("extra", "Rows past the header's count", fmt.Sprintf("The header counts %s, and more follow. They are left out, as dBASE leaves them out.", countOf(d.promised, "row")), d.extra)
	if d.unknown != "" {
		add("encoding", "An encoding that is not read", fmt.Sprintf("Of this file's encoding, %s. It is read as %s.", d.unknown, d.layout.GetEncoding()), 1)
	}
}

func (*dbfFile) issue(kind csvfile.ProblemKind) string {
	return map[csvfile.ProblemKind]string{dbfOverflow: "overflow", dbfDate: "bad-date", dbfMemo: "bad-memo", dbfUnreadable: "unreadable"}[kind]
}

func (*dbfFile) malformed(*csvfile.Row) string { return "" }

func (*dbfFile) failure(t *csvTable, err error) string {
	row, ok := errors.AsType[*csvfile.RowError](err)
	if !ok {
		return err.Error()
	}
	return fmt.Sprintf("It can't be read past its first %s: %v.", countOf(row.Row-1, "row"), row.Err)
}

// previewDBF is the first rows that hold a letter outside ASCII, which alone tell one encoding from another, or the
// first rows where none does.
func previewDBF(ctx context.Context, path string, layout *dbselectv1.DbfLayout, limit int) (*dbselectv1.FilePreview, error) {
	d, err := openDBF(path, "preview", layout)
	if err != nil {
		return nil, err
	}
	defer d.close()
	telling := csvfile.Query{Key: "letters", Filters: []csvfile.Filter{{Test: func(r *csvfile.Row) bool {
		for i := range r.Len() {
			if c, _ := r.Cell(i); slices.ContainsFunc(c.Text, func(b byte) bool { return b >= utf8.RuneSelf }) {
				return true
			}
		}
		return false
	}}}}
	out, err := d.preview(ctx, 0)
	if err != nil {
		return nil, err
	}
	var rows []*dbselectv1.Row
	if _, err := d.file.Select(ctx, telling, 0, limit, func(r *csvfile.Row) error {
		rows = append(rows, d.rowProto(r, 0))
		return nil
	}); err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return d.preview(ctx, limit)
	}
	for _, row := range rows {
		d.pad(row, len(d.Columns()))
	}
	out.GetResult().SetRows(rows)
	return out, nil
}
