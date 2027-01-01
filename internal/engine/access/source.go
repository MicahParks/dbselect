package access

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/accessfile"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlite"
	"github.com/MicahParks/dbselect/internal/engine/sqlite/filedb"
)

// mainSchema is the one schema a file has.
const mainSchema = sqlite.Schema

// source is the file's tables, by the names SQL has for them.
type source struct {
	file   *accessfile.File
	path   string
	tables []*table
	// linked and queries are the names of what has no rows here, in the file's order.
	linked, queries []string
}

func newSource(file *accessfile.File, path string) *source {
	s := &source{file: file, path: path}
	taken := map[string]bool{}
	give := func(name string) string {
		out := unique(name, taken)
		taken[strings.ToLower(out)] = true
		return out
	}
	of := map[*accessfile.Table]*table{}
	for _, t := range file.Tables {
		own := &table{Table: t, source: s, of: of[t.Of]}
		own.name = give(own.title())
		of[t] = own
		columns := map[string]bool{}
		for i := range t.Columns {
			c := &t.Columns[i]
			name := unique(own.word(i), columns)
			columns[strings.ToLower(name)] = true
			kind := kinds[c.Type]
			own.columns = append(own.columns, filedb.Column{Name: name, Type: kind.stored, Declared: declared(c), Category: kind.category, Single: c.Type == accessfile.Single})
		}
		s.tables = append(s.tables, own)
	}
	for _, l := range file.Linked {
		s.linked = append(s.linked, give(l.Name))
	}
	for _, q := range file.Queries {
		s.queries = append(s.queries, give(q.Name))
	}
	return s
}

// tail is what Access ends a name of its own with.
var tail = regexp.MustCompile(`_[0-9A-Fa-f]{8}(-[0-9A-Fa-f]{4}){3}-[0-9A-Fa-f]{12}$`)

// word is a column's name. Access names those that tell whose a value kept apart is for its own use, not to be typed.
func (t *table) word(i int) string {
	name := t.Table.Columns[i].Name
	switch {
	case t.of == nil && t.Table.Columns[i].Type != accessfile.Complex:
		return name
	case t.of == nil:
	case i == t.Link:
		return t.of.columns[t.OfColumn].Name + "_ID"
	case t.Table.Columns[i].Auto:
		return "ID"
	}
	return tail.ReplaceAllString(name, "")
}

// title is the table's name. Access names the values a text had before for a number of its own, and not for the text.
func (t *table) title() string {
	if text := t.before(); text != "" {
		return t.of.name + "_" + text + "_history"
	}
	return t.Table.Name
}

// before is the column whose values before are the table's, empty where they are not.
func (t *table) before() string {
	if t.of != nil && t.Role == accessfile.History {
		for i := range t.Table.Columns {
			if t.Table.Columns[i].Type == accessfile.LongText {
				return t.Table.Columns[i].Name
			}
		}
	}
	return ""
}

// unique is a name no other has but for the case of its letters, and not one that SQLite keeps for itself.
func unique(name string, taken map[string]bool) string {
	name = cmp.Or(name, "unnamed")
	if strings.HasPrefix(strings.ToLower(name), "sqlite_") {
		name = "table_" + name
	}
	out := name
	for n := 2; taken[strings.ToLower(out)]; n++ {
		out = fmt.Sprintf("%s_%d", name, n)
	}
	return out
}

func (s *source) Info() engine.Info {
	return engine.Info{Engine: dbselectv1.Engine_ENGINE_ACCESS, File: s.path, Database: filepath.Base(s.path)}
}

func (s *source) Tables() []filedb.Table {
	out := make([]filedb.Table, len(s.tables))
	for i, t := range s.tables {
		out[i] = t
	}
	return out
}

// Grown is false: every table is known once the file is open. Its rows are counted when they are first asked for.
func (*source) Grown(context.Context, int) (bool, error) { return false, nil }

func (s *source) Close() { _ = s.file.Close() }

var (
	_ filedb.Growing  = (*source)(nil)
	_ filedb.Changing = (*table)(nil)
)

// kinds are what SQL has for each of Access's types, and what the grid shows a value as.
var kinds = map[accessfile.Type]struct {
	stored   filedb.Type
	category dbselectv1.TypeCategory
}{
	accessfile.Boolean:          {filedb.Boolean, dbselectv1.TypeCategory_TYPE_CATEGORY_BOOL},
	accessfile.Byte:             {filedb.Integer, dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER},
	accessfile.Integer:          {filedb.Integer, dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER},
	accessfile.Long:             {filedb.Integer, dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER},
	accessfile.BigInteger:       {filedb.Integer, dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER},
	accessfile.Complex:          {filedb.Integer, dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER},
	accessfile.Single:           {filedb.Real, dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER},
	accessfile.Double:           {filedb.Real, dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER},
	accessfile.Currency:         {filedb.Decimal, dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER},
	accessfile.Decimal:          {filedb.Decimal, dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER},
	accessfile.DateTime:         {filedb.Timestamp, dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME},
	accessfile.DateTimeExtended: {filedb.Timestamp, dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME},
	accessfile.ShortText:        {filedb.Text, dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT},
	accessfile.LongText:         {filedb.Text, dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT},
	accessfile.GUID:             {filedb.Text, dbselectv1.TypeCategory_TYPE_CATEGORY_UUID},
	accessfile.Binary:           {filedb.Blob, dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY},
	accessfile.BigBinary:        {filedb.Blob, dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY},
	accessfile.OLE:              {filedb.Blob, dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY},
}

// declared is a column's type as Access names it, with the size it was given.
func declared(c *accessfile.Column) string {
	name := c.Type.String()
	switch {
	case c.Type == accessfile.Decimal && c.Precision > 0:
		return fmt.Sprintf("%s(%d,%d)", name, c.Precision, c.Scale)
	case (c.Type == accessfile.ShortText || c.Type == accessfile.Binary) && c.Size > 0:
		return fmt.Sprintf("%s(%d)", name, c.Size)
	}
	return name
}

// table is one of the file's.
type table struct {
	*accessfile.Table
	source  *source
	name    string
	columns []filedb.Column
	// of is the table whose column's values these are, nil for one of the customer's own.
	of *table
}

func (t *table) Name() string             { return t.name }
func (t *table) Columns() []filedb.Column { return t.columns }

// Comment is what the customer says of the table, or what its rows are.
func (t *table) Comment() string {
	out := t.Description
	if t.of != nil {
		of := cmp.Or(t.before(), t.of.columns[t.OfColumn].Name) + " in " + t.of.name
		switch t.Role {
		case accessfile.Attachments:
			out = "The files attached in " + of
		case accessfile.Values:
			out = "The values chosen in " + of
		case accessfile.History:
			out = "What was written before in " + of
		default:
			out = "The values of " + of
		}
	}
	if t.Hidden {
		out = strings.TrimPrefix(out+". Hidden in Access", ". ")
	}
	return out
}

// Changed is an error once the file is no longer the one that was opened.
func (t *table) Changed() error { return t.source.file.Changed() }

func (t *table) Scan(ctx context.Context, from int64) (filedb.Rows, error) {
	return t.scan(ctx, from)
}

func (t *table) scan(ctx context.Context, from int64) (*rows, error) {
	read, err := t.Rows(ctx, from)
	if err != nil {
		return nil, err
	}
	return &rows{Rows: read, table: t, row: from}, nil
}

// rows reads each value as it is asked for.
type rows struct {
	*accessfile.Rows
	table *table
	// row is the place of the next, the first being 0.
	row    int64
	failed error
}

var _ filedb.Lazy = (*rows)(nil)

func (r *rows) Next(ctx context.Context) bool {
	r.row++
	return r.Rows.Next(ctx)
}

func (r *rows) Close() {}

func (r *rows) Failed() error { return r.failed }

func (r *rows) Value(i int) filedb.Value {
	v := r.Rows.Value(i)
	r.failed = nil
	switch v.Kind {
	case accessfile.Whole:
		return filedb.IntegerValue(v.Whole)
	case accessfile.Real:
		if math.IsNaN(v.Real) || math.IsInf(v.Real, 0) {
			// SQLite has no such number, and would make NULL of one.
			return filedb.TextValue([]byte(real(r.table.Table.Columns[i].Type, v.Real)))
		}
		return filedb.RealValue(shortest(r.table.Table.Columns[i].Type, v.Real))
	case accessfile.Number, accessfile.Text, accessfile.Moment:
		return filedb.TextValue(v.Bytes)
	case accessfile.Bytes:
		return filedb.BlobValue(v.Bytes)
	case accessfile.Bad:
		r.failed = r.refused(i, v.Err)
	}
	return filedb.Value{}
}

// refused names the value that could not be read.
func (r *rows) refused(i int, err error) error {
	return fmt.Errorf("%s in row %d of %s: %w", r.table.columns[i].Name, r.row, r.table.name, err)
}

// shortest is a Single as the number Access shows for it, 0.1 and not the 0.10000000149011612 it is of twice the size.
func shortest(t accessfile.Type, f float64) float64 {
	if t != accessfile.Single {
		return f
	}
	out, err := strconv.ParseFloat(strconv.FormatFloat(f, 'g', -1, 32), 64)
	if err != nil {
		return f
	}
	return out
}

func real(t accessfile.Type, f float64) string {
	switch {
	case math.IsNaN(f):
		return "NaN"
	case math.IsInf(f, 1):
		return "Infinity"
	case math.IsInf(f, -1):
		return "-Infinity"
	}
	f = shortest(t, f)
	if f != 0 && (math.Abs(f) < 1e-6 || math.Abs(f) >= 1e21) {
		return strconv.FormatFloat(f, 'g', -1, 64)
	}
	return strconv.FormatFloat(f, 'f', -1, 64)
}
