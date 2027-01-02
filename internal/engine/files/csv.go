package files

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/csvfile"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlite/filedb"
)

// csvTable is a CSV file as a table, or rows of another format that the same reader pages, filters, and sorts.
type csvTable struct {
	name string
	file *csvfile.File
	// format is what the rows are in, nil for CSV.
	format format
	// named says that a row of the format names its own columns, and so may lack one.
	named bool
	// exact are the columns whose numbers may have more digits than a 64-bit float or integer keeps, nil for none.
	exact []bool
	// added is the name it was added to its file by, empty for the file's own.
	added string
}

// format is what a table's file is where it is not CSV.
type format interface {
	// describe adds what the format knows of the file.
	describe(t *csvTable, out *dbselectv1.OpenFile_builder)
	// issue names a kind of problem as describe does, empty where it is none.
	issue(kind csvfile.ProblemKind) string
	// malformed says why a row was not read as it was written, empty where it was.
	malformed(r *csvfile.Row) string
	// failure says why the file could not be read to its end.
	failure(t *csvTable, err error) string
}

var _ filedb.Streamer = (*csvTable)(nil)

func openCSV(path, name string, layout *dbselectv1.CsvLayout) (*csvTable, error) {
	given, err := givenOf(layout)
	if err != nil {
		return nil, err
	}
	file, err := csvfile.Open(path, csvfile.Options{Given: given})
	if err != nil {
		return nil, err
	}
	return &csvTable{name: name, file: file}, nil
}

// character is the one byte a layout's delimiter or quote is.
func character(what, text string) (*byte, error) {
	if len(text) != 1 {
		return nil, fmt.Errorf("the %s %q is not one ASCII character", what, text)
	}
	return new(text[0]), nil
}

func givenOf(l *dbselectv1.CsvLayout) (csvfile.Given, error) {
	var given csvfile.Given
	var err error
	if l.HasDelimiter() {
		if given.Delimiter, err = character("delimiter", l.GetDelimiter()); err != nil {
			return given, err
		}
	}
	if l.HasQuote() {
		given.Quote = new(byte(0))
		if l.GetQuote() != "" {
			if given.Quote, err = character("quote", l.GetQuote()); err != nil {
				return given, err
			}
		}
	}
	if l.HasHeader() {
		given.Header = new(l.GetHeader())
	}
	if l.HasEncoding() {
		given.Encoding = new(csvfile.Encoding(l.GetEncoding()))
	}
	return given, nil
}

func layoutProto(l csvfile.Layout) *dbselectv1.CsvLayout {
	quote := ""
	if l.Quote != 0 {
		quote = string(rune(l.Quote))
	}
	return dbselectv1.CsvLayout_builder{
		Delimiter: new(string(rune(l.Delimiter))), Quote: &quote, Header: new(l.Header), Encoding: new(string(l.Encoding)),
	}.Build()
}

func (t *csvTable) close()              { _ = t.file.Close() }
func (t *csvTable) tables() []fileTable { return []fileTable{t} }
func (t *csvTable) changed() error      { return t.file.Changed() }

func (t *csvTable) place(ctx context.Context, number uint64) (uint64, bool, error) {
	at, err := t.file.Labelled(ctx, int64(min(number, 1<<62)))
	if err != nil || at == t.file.Stats().Rows {
		return uint64(at), false, err
	}
	label, err := t.file.Label(ctx, at)
	return uint64(at), err == nil && label == int64(number), err
}

func (t *csvTable) Name() string    { return t.name }
func (t *csvTable) Comment() string { return t.file.Path() }
func (t *csvTable) Count() int64    { return t.file.Stats().Rows }

func (t *csvTable) Ready(ctx context.Context) error { return t.file.Wait(ctx) }

var columnTypes = map[csvfile.Kind]filedb.Type{
	csvfile.Text: filedb.Text, csvfile.Integer: filedb.Integer, csvfile.Number: filedb.Real, csvfile.Date: filedb.Date, csvfile.Timestamp: filedb.Timestamp,
	csvfile.Boolean: filedb.Boolean, csvfile.JSON: filedb.JSON,
}

func (t *csvTable) Columns() []filedb.Column {
	columns := t.file.Columns()
	out := make([]filedb.Column, len(columns))
	for i, c := range columns {
		out[i] = filedb.Column{Name: c.Name, Type: columnTypes[c.Kind]}
		if i < len(t.exact) && t.exact[i] {
			out[i].Type = filedb.Decimal
		}
	}
	return out
}

func (t *csvTable) Scan(ctx context.Context, from int64) (filedb.Rows, error) {
	rows, err := t.file.Rows(ctx, from)
	if err != nil {
		return nil, err
	}
	return &csvRows{Rows: rows, columns: t.file.Columns(), exact: t.exact}, nil
}

type csvRows struct {
	*csvfile.Rows
	columns []csvfile.Column
	exact   []bool
}

// Value is a number where every value of the column is one: SQL sorts, sums, and compares it so.
func (r *csvRows) Value(column int) filedb.Value {
	v := r.Row().Value(column)
	if v == nil {
		return filedb.Value{}
	}
	if column < len(r.exact) && r.exact[column] {
		return filedb.TextValue(v)
	}
	switch r.columns[column].Kind {
	case csvfile.Integer:
		if n, err := strconv.ParseInt(string(v), 10, 64); err == nil {
			return filedb.IntegerValue(n)
		}
	case csvfile.Number:
		if n, err := strconv.ParseFloat(string(v), 64); err == nil {
			return filedb.RealValue(n)
		}
	case csvfile.Boolean:
		if v[0] == 't' {
			return filedb.IntegerValue(1)
		}
		return filedb.IntegerValue(0)
	}
	return filedb.TextValue(v)
}

func (t *csvTable) column(column string) (int, error) {
	i := slices.IndexFunc(t.file.Columns(), func(c csvfile.Column) bool { return c.Name == column })
	if i < 0 {
		return 0, fmt.Errorf("the file has no column %q", column)
	}
	return i, nil
}

func (t *csvTable) summarize(ctx context.Context, column string) (*dbselectv1.ColumnSummary, error) {
	at, err := t.column(column)
	if err != nil {
		return nil, err
	}
	s, err := t.file.Summarize(ctx, at)
	if err != nil {
		return nil, err
	}
	return dbselectv1.ColumnSummary_builder{
		NullRows: new(uint64(s.Null)), EmptyRows: new(uint64(s.Empty)), Distinct: new(uint64(s.Distinct)),
		Least: s.Least, Greatest: s.Greatest, Sum: s.Sum, SumRounded: &s.Rounded,
	}.Build(), nil
}

// query is the grid's query as the reader takes it.
func (t *csvTable) query(q filedb.Query) (csvfile.Query, error) {
	out := csvfile.Query{Key: q.Condition}
	place := t.column
	for _, f := range q.Filters {
		filter := csvfile.Filter{Column: csvfile.AnyColumn}
		var err error
		if f.GetColumn() != "" {
			if filter.Column, err = place(f.GetColumn()); err != nil {
				return out, err
			}
		}
		switch f.WhichMatch() {
		case dbselectv1.ColumnFilter_Contains_case:
			if f.GetContains() == "" {
				continue
			}
			filter.Contains = f.GetContains()
		case dbselectv1.ColumnFilter_Equals_case:
			filter.In = []string{f.GetEquals()}
		case dbselectv1.ColumnFilter_NumberRange_case:
			filter.Min, filter.Max = f.GetNumberRange().GetMin(), f.GetNumberRange().GetMax()
			if filter.Min == "" && filter.Max == "" {
				continue
			}
		case dbselectv1.ColumnFilter_DateRange_case:
			filter.From, filter.To = f.GetDateRange().GetFrom(), f.GetDateRange().GetTo()
			if filter.From == "" && filter.To == "" {
				continue
			}
		case dbselectv1.ColumnFilter_In_case:
			filter.In, filter.Null = f.GetIn().GetValues(), f.GetIn().GetIncludeNull()
		default:
			continue
		}
		if filter.Column == csvfile.AnyColumn && filter.Contains == "" {
			return out, errors.New("every column is searched for text alone")
		}
		out.Filters = append(out.Filters, filter)
		out.Key += "\x00" + f.GetColumn() + "\x00" + fmt.Sprintf("%#v", filter)
	}
	if q.Where != nil {
		rows := q.Where
		out.Filters = append(out.Filters, csvfile.Filter{Test: func(r *csvfile.Row) bool { return rows.Has(r.Number) }})
	}
	for _, s := range q.Sort {
		column, err := place(s.GetColumn())
		if err != nil {
			return out, err
		}
		out.Order = append(out.Order, csvfile.Order{Column: column, Descending: s.GetDescending()})
		out.Key += fmt.Sprintf("\x01%d %v", column, s.GetDescending())
	}
	return out, nil
}

func (t *csvTable) Page(ctx context.Context, q filedb.Query, offset uint64, limit uint32) ([]*dbselectv1.Row, *dbselectv1.RowCount, error) {
	query, err := t.query(q)
	if err != nil {
		return nil, nil, err
	}
	fields := t.file.Stats().Fields
	var rows []*dbselectv1.Row
	widest := 0
	total, err := t.file.Select(ctx, query, int64(offset), int(limit), func(r *csvfile.Row) error {
		rows = append(rows, t.rowProto(r, fields))
		widest = max(widest, r.Len())
		return nil
	})
	// A quote that never closes takes in the rest of the file: in the file's own order, the rows before it are read.
	if row, ok := errors.AsType[*csvfile.RowError](err); ok && errors.Is(err, csvfile.ErrUnclosed) && len(query.Filters)+len(query.Order) == 0 {
		total, err = row.Row-1, nil
	}
	if err != nil {
		return nil, nil, err
	}
	width := max(len(t.file.Columns()), widest)
	for _, row := range rows {
		t.pad(row, width)
	}
	if s := t.file.Stats(); total < 0 && t.format != nil && s.Err != nil {
		// What was read before the row that can't be is all there is.
		total = s.Rows
	}
	if total < 0 {
		return rows, dbselectv1.RowCount_builder{Value: proto.Uint64(uint64(max(t.file.Stats().Rows, int64(offset)+int64(len(rows))))), Counting: proto.Bool(true)}.Build(), nil
	}
	return rows, dbselectv1.RowCount_builder{Value: proto.Uint64(uint64(total)), Exact: proto.Bool(true)}.Build(), nil
}

// eachBatch is how many rows Each hands over at a time, fewer where their values take exportBytes.
const eachBatch = 2000

func (t *csvTable) Each(ctx context.Context, q filedb.Query, send func(rows []*dbselectv1.Row) error) error {
	query, err := t.query(q)
	if err != nil {
		return err
	}
	fields, width := t.file.Stats().Fields, len(t.file.Columns())
	rows, size := make([]*dbselectv1.Row, 0, eachBatch), 0
	err = t.file.Each(ctx, query, func(r *csvfile.Row) error {
		row := t.rowProto(r, fields)
		t.pad(row, width)
		rows = append(rows, row)
		if size += engine.SizeOf(row); len(rows) < eachBatch && size < exportBytes {
			return nil
		}
		err := send(rows)
		clear(rows)
		rows, size = rows[:0], 0
		return err
	})
	if err != nil {
		return err
	}
	return send(rows)
}

// rowProto is a row's values as the file has them: no number is rendered again.
func (t *csvTable) rowProto(r *csvfile.Row, fields int) *dbselectv1.Row {
	if t.format != nil {
		return t.foreignRow(r)
	}
	cells := make([]*dbselectv1.Cell, r.Len())
	for i := range cells {
		if v := r.Value(i); v != nil {
			cells[i] = dbselectv1.Cell_builder{Text: new(string(v))}.Build()
		} else {
			cells[i] = dbselectv1.Cell_builder{IsNull: proto.Bool(true)}.Build()
		}
	}
	row := dbselectv1.Row_builder{Cells: cells, Number: proto.Uint64(uint64(r.Number + 1))}
	switch {
	case r.Len() > fields:
		row.Problem = dbselectv1.RowProblem_ROW_PROBLEM_LONG.Enum()
	case r.Len() < fields:
		row.Problem = dbselectv1.RowProblem_ROW_PROBLEM_SHORT.Enum()
	case !r.Readable():
		row.Problem = dbselectv1.RowProblem_ROW_PROBLEM_UNREADABLE.Enum()
	}
	return row.Build()
}

// pad gives a row a cell for each column past its last field: one with no field, which is not one with no value.
func (t *csvTable) pad(row *dbselectv1.Row, width int) {
	lacks := dbselectv1.Cell_builder{Absent: proto.Bool(true)}
	switch {
	case row.GetProblem() == dbselectv1.RowProblem_ROW_PROBLEM_NOT_JSON:
		lacks.Note = proto.String("not JSON")
	case t.format != nil && !t.named:
		lacks = dbselectv1.Cell_builder{IsNull: proto.Bool(true)}
	}
	for len(row.GetCells()) < width {
		row.SetCells(append(row.GetCells(), lacks.Build()))
	}
}

func (t *csvTable) CountRows(ctx context.Context, q filedb.Query) (uint64, error) {
	query, err := t.query(q)
	if err != nil {
		return 0, err
	}
	n, err := t.file.Count(ctx, query)
	return uint64(max(n, 0)), err
}

func (t *csvTable) Distinct(ctx context.Context, column string, limit uint32) ([]*dbselectv1.DistinctValue, bool, error) {
	i := slices.IndexFunc(t.file.Columns(), func(c csvfile.Column) bool { return c.Name == column })
	if i < 0 {
		return nil, false, fmt.Errorf("the file has no column %q", column)
	}
	values, n, err := t.file.Distinct(ctx, i, int(limit))
	if err != nil {
		return nil, false, err
	}
	var out []*dbselectv1.DistinctValue
	for _, v := range values {
		cell := dbselectv1.Cell_builder{Text: &v.Text}
		if v.Null {
			cell = dbselectv1.Cell_builder{IsNull: proto.Bool(true)}
		}
		out = append(out, dbselectv1.DistinctValue_builder{Value: cell.Build(), Count: proto.Uint64(uint64(v.Rows))}.Build())
	}
	return out, n > int64(limit), nil
}

func (t *csvTable) status() dbselectv1.OpenFile_builder {
	s := t.file.Stats()
	out := dbselectv1.OpenFile_builder{
		File:           dbselectv1.DataFile_builder{Path: new(t.file.Path()), Csv: layoutProto(t.file.Layout())}.Build(),
		Detected:       layoutProto(t.file.Detected()),
		Size:           proto.Uint64(uint64(s.Size)),
		ModifyTime:     timestamppb.New(t.file.Modified()),
		ReadBytes:      proto.Uint64(uint64(s.Read)),
		Rows:           proto.Uint64(uint64(s.Rows)),
		Done:           proto.Bool(s.Done),
		Fields:         proto.Uint32(uint32(s.Fields)),
		ShortRows:      proto.Uint64(uint64(s.Short)),
		LongRows:       proto.Uint64(uint64(s.Long)),
		UnreadableRows: proto.Uint64(uint64(s.Unreadable)),
	}
	if t.format != nil {
		out.File, out.Detected = nil, nil
		t.format.describe(t, &out)
		if t.added != "" {
			out.File, out.Added = asAdded(out.File, t.added), &t.added
		}
	} else if other := namedOtherwise(t.file.Path(), kindCSV); other != "" {
		out.NamedOtherwise = &other
	}
	if s.Err != nil && t.format != nil {
		out.Error = proto.String(t.format.failure(t, s.Err))
	} else if s.Err != nil {
		out.Error = proto.String(s.Err.Error())
		if row, ok := errors.AsType[*csvfile.RowError](s.Err); ok && errors.Is(row.Err, csvfile.ErrUnclosed) {
			out.UnclosedRow = proto.Uint64(uint64(row.Row))
		}
	}
	if err := t.file.Changed(); err != nil {
		out.Changed = proto.String(err.Error())
		if changed, ok := errors.AsType[*csvfile.ChangedError](err); ok {
			out.Changed = &changed.How
		}
		now, err := os.Stat(t.file.Path())
		if err != nil {
			out.Gone = proto.Bool(true)
		} else {
			out.CurrentSize, out.CurrentModifyTime = proto.Uint64(uint64(now.Size())), timestamppb.New(now.ModTime())
		}
	}
	return out
}

// shownRow is about how much of a problem's row is shown.
const shownRow = 2000

var problemKinds = map[csvfile.ProblemKind]dbselectv1.RowProblem{
	csvfile.Long: dbselectv1.RowProblem_ROW_PROBLEM_LONG, csvfile.Short: dbselectv1.RowProblem_ROW_PROBLEM_SHORT, csvfile.Unreadable: dbselectv1.RowProblem_ROW_PROBLEM_UNREADABLE,
}

func (t *csvTable) problems(ctx context.Context) ([]*dbselectv1.FileProblem, error) {
	var out []*dbselectv1.FileProblem
	if t.format != nil {
		return t.issues(ctx)
	}
	lines := t.lines()
	for _, p := range t.file.Stats().Problems {
		problem := dbselectv1.FileProblem_builder{Kind: problemKinds[p.Kind].Enum(), Row: proto.Uint64(uint64(p.Row + 1)), Fields: proto.Uint32(uint32(p.Fields))}
		err := t.file.Page(ctx, p.Row, 1, func(r *csvfile.Row) error {
			text, all := r.Text(shownRow)
			problem.Text, problem.Truncated = &text, proto.Bool(!all)
			lines.at(r.Offset)
			return nil
		})
		if err != nil {
			return nil, err
		}
		out = append(out, problem.Build())
	}
	return out, lines.name(ctx, out)
}

// rowLines are the lines of a file that rows begin on.
type rowLines struct {
	file    *csvfile.File
	offsets []int64
}

// lines are of a file that is text. A workbook and a dBASE file have none.
func (t *csvTable) lines() *rowLines {
	if _, text := t.format.(*jsonFile); t.format != nil && !text {
		return &rowLines{}
	}
	return &rowLines{file: t.file}
}

func (l *rowLines) at(offset int64) { l.offsets = append(l.offsets, offset) }

// name gives each problem the line of the offset it was read at.
func (l *rowLines) name(ctx context.Context, problems []*dbselectv1.FileProblem) error {
	if l.file == nil || len(l.offsets) != len(problems) {
		return nil
	}
	lines, err := l.file.Lines(ctx, l.offsets)
	if err != nil {
		return err
	}
	for i, p := range problems {
		p.SetLine(uint64(lines[i]))
	}
	return nil
}

func previewCSV(ctx context.Context, path string, layout *dbselectv1.CsvLayout, limit int) (*dbselectv1.FilePreview, error) {
	t, err := openCSV(path, "preview", layout)
	if err != nil {
		return nil, err
	}
	defer t.close()
	fields, widest := t.file.Stats().Fields, 0
	var rows []*dbselectv1.Row
	err = t.file.Page(ctx, 0, limit, func(r *csvfile.Row) error {
		rows = append(rows, t.rowProto(r, fields))
		widest = max(widest, r.Len())
		return nil
	})
	if err != nil {
		return nil, err
	}
	columns := t.Columns()
	columns = columns[:min(len(columns), max(widest, fields))]
	for _, row := range rows {
		t.pad(row, len(columns))
	}
	return dbselectv1.FilePreview_builder{
		Layout: layoutProto(t.file.Layout()), Detected: layoutProto(t.file.Detected()),
		Result: dbselectv1.ResultSet_builder{Columns: filedb.ResultColumns(columns), Rows: rows}.Build(),
	}.Build(), nil
}
