package files

import (
	"bytes"
	"cmp"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/bakfile"
	"github.com/MicahParks/dbselect/internal/dumpfile"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlite"
	"github.com/MicahParks/dbselect/internal/engine/sqlite/filedb"
)

var _ engine.DumpFinder = Driver{}

// listWait is how long an opening waits for a dump's first rows, by which its tables are known.
const listWait = 2 * time.Second

func (Driver) IsDump(path string) bool {
	return dumpfile.Is(absolute(path)) || bakfile.Is(absolute(path))
}

// openDump opens a dump where it is the one file asked for, and is false where that is something else.
func openDump(ctx context.Context, files []*dbselectv1.DataFile) (engine.DB, bool, error) {
	if len(files) != 1 {
		return nil, false, nil
	}
	if _, given := layoutKind(files[0]); given || !dumpfile.Is(absolute(files[0].GetPath())) {
		return nil, false, nil
	}
	h, err := holdDump(ctx, files[0].GetPath())
	if err != nil {
		return nil, true, err
	}
	db := &DB{current: h, live: []*held{h}, consoles: map[*console]struct{}{}}
	return &dumpDB{DB: db, inner: db}, true, nil
}

func holdDump(ctx context.Context, path string) (*held, error) {
	refused := func(err error) error {
		return &openError{files: []*dbselectv1.UnopenedFile{dbselectv1.UnopenedFile_builder{Path: &path, Reason: proto.String(reason(err))}.Build()}}
	}
	dump, err := dumpfile.Open(absolute(path))
	if err != nil {
		return nil, refused(err)
	}
	soon, cancel := context.WithTimeout(ctx, listWait)
	defer cancel()
	if err := dump.Listed(soon); err != nil && ctx.Err() != nil {
		dump.Close()
		return nil, ctx.Err()
	}
	s := &dumpSource{dump: dump, opening: new(struct{ _ int }), names: map[string]bool{}, schemas: map[string]string{}, taken: map[string]bool{"temp": true}}
	for i, t := range s.Tables() {
		if name := t.(*dumpTable).schema; i == 0 || name == "public" {
			s.schema = name
		}
	}
	if s.schema == "" {
		s.schema = sqlite.Schema
	}
	db, err := filedb.Open(ctx, s)
	if err != nil {
		dump.Close()
		return nil, refused(err)
	}
	return &held{db: db, source: &source{}, dump: s}, nil
}

// dumpSource is a dump's tables as they are found.
type dumpSource struct {
	dump *dumpfile.Dump
	// opening tells this opening of the file from the one after it.
	opening *struct{ _ int }
	// schema is where a name alone is looked for first.
	schema string

	mu     sync.Mutex
	tables []filedb.Table
	// names are those taken, in lower case, and schemas what each of the dump's own is called here.
	names, taken map[string]bool
	schemas      map[string]string
}

var _ filedb.Growing = (*dumpSource)(nil)

func (s *dumpSource) Close() { s.dump.Close() }

func (s *dumpSource) Info() engine.Info {
	return engine.Info{Engine: dbselectv1.Engine_ENGINE_FILES, File: s.dump.Path(), Database: filepath.Base(s.dump.Path()), DefaultSchema: s.schema}
}

func (s *dumpSource) Grown(ctx context.Context, n int) (bool, error) { return s.dump.Grown(ctx, n) }

// single reports a declared type that is a float of 32 bits: REAL is one of 64 to MySQL.
func (s *dumpSource) single(declared string) bool {
	name, _, _ := strings.Cut(strings.ToLower(declared), "(")
	if name, _, _ = strings.Cut(name, " "); s.dump.Postgres() {
		return name == "real" || name == "float4"
	}
	return name == "float"
}

func (s *dumpSource) Tables() []filedb.Table {
	found := s.dump.Tables()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range found[len(s.tables):] {
		out := &dumpTable{Table: t, source: s, schema: s.schemaOf(t.Database, t.Schema)}
		out.name = unique(tableWord(t.Name), func(name string) bool { return s.names[out.schema+"\x00"+strings.ToLower(name)] })
		s.names[out.schema+"\x00"+strings.ToLower(out.name)] = true
		taken := map[string]bool{}
		for _, c := range t.Columns {
			name := unique(cmp.Or(c.Name, "column"), func(name string) bool { return taken[strings.ToLower(name)] })
			taken[strings.ToLower(name)] = true
			out.columns = append(out.columns, filedb.Column{Name: name, Type: dumpTypes[c.Kind], Declared: cmp.Or(c.Type, "text"), Category: dumpCategories[c.Kind], Single: s.single(c.Type)})
		}
		if len(out.columns) > sqliteColumns {
			out.columns = out.columns[:sqliteColumns]
		}
		s.tables = append(s.tables, out)
	}
	return s.tables[:len(s.tables):len(s.tables)]
}

// sqliteColumns is the most columns a table has in SQLite.
const sqliteColumns = 2000

// tableWord is a table's name, but one SQLite keeps for itself.
func tableWord(name string) string {
	if strings.HasPrefix(strings.ToLower(name), "sqlite_") {
		return "table_" + name
	}
	return cmp.Or(name, "table")
}

func unique(name string, taken func(string) bool) string {
	out := name
	for n := 2; taken(out); n++ {
		out = fmt.Sprintf("%s_%d", name, n)
	}
	return out
}

// schemaOf is what a schema of the dump's is called: its database stands before it where the dump holds several. It is
// called under the lock.
func (s *dumpSource) schemaOf(database, schema string) string {
	name := schema
	if !s.dump.Postgres() {
		name = cmp.Or(database, s.dump.Facts().Database, sqlite.Schema)
	} else if s.dump.Cluster() {
		name = cmp.Or(database, "postgres") + "." + schema
	}
	if out, ok := s.schemas[name]; ok {
		return out
	}
	out := unique(name, func(name string) bool { return s.taken[strings.ToLower(name)] })
	s.taken[strings.ToLower(out)] = true
	s.schemas[name] = out
	return out
}

func (s *dumpSource) schemaFor(database, schema string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.schemaOf(database, schema)
}

var dumpTypes = map[dumpfile.Kind]filedb.Type{
	dumpfile.KindInteger: filedb.Integer, dumpfile.KindReal: filedb.Real, dumpfile.KindDecimal: filedb.Decimal, dumpfile.KindBoolean: filedb.Boolean,
	dumpfile.KindDate: filedb.Date, dumpfile.KindTimestamp: filedb.Timestamp, dumpfile.KindBytes: filedb.Blob,
}

var dumpCategories = map[dumpfile.Kind]dbselectv1.TypeCategory{
	dumpfile.KindText: dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT, dumpfile.KindInteger: dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER,
	dumpfile.KindReal: dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER, dumpfile.KindDecimal: dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER,
	dumpfile.KindBoolean: dbselectv1.TypeCategory_TYPE_CATEGORY_BOOL, dumpfile.KindDate: dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME,
	dumpfile.KindTimestamp: dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME, dumpfile.KindTime: dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME,
	dumpfile.KindBytes: dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY, dumpfile.KindJSON: dbselectv1.TypeCategory_TYPE_CATEGORY_JSON,
	dumpfile.KindArray: dbselectv1.TypeCategory_TYPE_CATEGORY_ARRAY, dumpfile.KindUUID: dbselectv1.TypeCategory_TYPE_CATEGORY_UUID,
	dumpfile.KindEnum: dbselectv1.TypeCategory_TYPE_CATEGORY_ENUM, dumpfile.KindOther: dbselectv1.TypeCategory_TYPE_CATEGORY_OTHER,
	dumpfile.KindUnknown: dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT,
}

// dumpTable is a table of a dump. Its name and its columns' are its own but where SQLite takes two of them for one.
type dumpTable struct {
	*dumpfile.Table
	source       *dumpSource
	schema, name string
	columns      []filedb.Column

	mu sync.Mutex
	// found are the rows of the queries asked for last.
	found []foundRows
}

var (
	_ filedb.Streamer = (*dumpTable)(nil)
	_ filedb.Placed   = (*dumpTable)(nil)
)

func (t *dumpTable) Name() string             { return t.name }
func (t *dumpTable) Schema() string           { return t.schema }
func (t *dumpTable) Columns() []filedb.Column { return t.columns }
func (t *dumpTable) Count() int64             { return t.Status().Rows }
func (t *dumpTable) kind(i int) dumpfile.Kind { return t.Table.Columns[i].Kind }

func (t *dumpTable) Scan(ctx context.Context, from int64) (filedb.Rows, error) {
	rows, err := t.Rows(ctx, from)
	if err != nil {
		return nil, err
	}
	return &dumpRows{Rows: rows, table: t}, nil
}

type dumpRows struct {
	*dumpfile.Rows
	table *dumpTable
}

// Value is a row's value as SQL has it. One a dump does not hold is NULL there.
func (r *dumpRows) Value(i int) filedb.Value {
	v := r.Values()[i]
	switch v.Kind {
	case dumpfile.Null, dumpfile.Absent:
		return filedb.Value{}
	case dumpfile.Concealed:
		return filedb.TextValue(v.Data)
	}
	switch r.table.kind(i) {
	case dumpfile.KindInteger:
		if n, err := strconv.ParseInt(string(v.Data), 10, 64); err == nil {
			return filedb.IntegerValue(n)
		}
	case dumpfile.KindReal:
		if f, err := strconv.ParseFloat(string(v.Data), 64); err == nil && !math.IsInf(f, 0) && !math.IsNaN(f) {
			return filedb.RealValue(f)
		}
	case dumpfile.KindBoolean:
		switch string(truth(v.Data)) {
		case "t":
			return filedb.IntegerValue(1)
		case "f":
			return filedb.IntegerValue(0)
		}
	case dumpfile.KindBytes:
		return filedb.BlobValue(r.table.bytes(v))
	}
	if v.Kind == dumpfile.Bytes {
		return filedb.BlobValue(v.Data)
	}
	return filedb.TextValue(validText(v.Data))
}

func validText(b []byte) []byte {
	if utf8.Valid(b) {
		return b
	}
	return bytes.ToValidUTF8(b, []byte("�"))
}

// truth is a boolean as COPY writes it, from any word that PostgreSQL reads as one: an INSERT may have '1' or 'yes'. It
// is nil for text that is none.
func truth(b []byte) []byte {
	word, _, _ := strings.Cut(string(b), "::")
	word = strings.ToLower(strings.TrimSpace(word))
	switch {
	case word == "":
	case strings.HasPrefix("true", word), strings.HasPrefix("yes", word), word == "on", word == "1":
		return []byte("t")
	case strings.HasPrefix("false", word), strings.HasPrefix("no", word), word == "off", word == "of", word == "0":
		return []byte("f")
	}
	return nil
}

// bytes is a binary value's own: PostgreSQL writes it as text, in hexadecimal or, where the database is set so, with
// its escapes.
func (t *dumpTable) bytes(v dumpfile.Value) []byte {
	if v.Kind == dumpfile.Bytes || !t.source.dump.Postgres() {
		return v.Data
	}
	if digits, ok := bytes.CutPrefix(v.Data, []byte(`\x`)); ok {
		if out, err := hex.DecodeString(string(digits)); err == nil {
			return out
		}
		return v.Data
	}
	out := make([]byte, 0, len(v.Data))
	for i := 0; i < len(v.Data); i++ {
		c := v.Data[i]
		if c == '\\' && i+1 < len(v.Data) && v.Data[i+1] == '\\' {
			i++
		} else if c == '\\' && i+3 < len(v.Data) {
			if n, err := strconv.ParseUint(string(v.Data[i+1:i+4]), 8, 8); err == nil {
				c = byte(n)
				i += 3
			}
		}
		out = append(out, c)
	}
	return out
}

// shown is a value's text in the grid, as the server it is from would have it there: nil for NULL and for one the dump
// does not hold.
func (t *dumpTable) shown(i int, v dumpfile.Value) []byte {
	switch v.Kind {
	case dumpfile.Null, dumpfile.Absent:
		return nil
	case dumpfile.Concealed:
		return v.Data
	}
	switch kind := t.kind(i); {
	case kind == dumpfile.KindBoolean && truth(v.Data) != nil:
		return truth(v.Data)
	case kind == dumpfile.KindBytes && t.source.dump.Postgres() && bytes.HasPrefix(v.Data, []byte(`\x`)):
		return v.Data
	case kind == dumpfile.KindBytes || v.Kind == dumpfile.Bytes:
		b := t.bytes(v)
		if v.Kind == dumpfile.Bytes {
			b = v.Data
		}
		return hex.AppendEncode([]byte(`\x`), b)
	}
	if v.Data == nil {
		return []byte{}
	}
	return validText(v.Data)
}

func (t *dumpTable) row(r *dumpfile.Rows) *dbselectv1.Row {
	values := r.Values()[:len(t.columns)]
	cells := make([]*dbselectv1.Cell, len(values), len(values)+len(r.Extra()))
	for i, v := range values {
		switch v.Kind {
		case dumpfile.Null:
			cells[i] = dbselectv1.Cell_builder{IsNull: proto.Bool(true)}.Build()
		case dumpfile.Absent:
			cells[i] = dbselectv1.Cell_builder{Absent: proto.Bool(true)}.Build()
		default:
			cells[i] = dbselectv1.Cell_builder{Text: new(string(t.shown(i, v)))}.Build()
		}
	}
	row := dbselectv1.Row_builder{Number: proto.Uint64(uint64(r.Number()))}
	switch {
	case len(r.Extra()) > 0:
		row.Problem = dbselectv1.RowProblem_ROW_PROBLEM_LONG.Enum()
		for _, v := range r.Extra() {
			cell := dbselectv1.Cell_builder{Text: new(string(validText(v.Data)))}
			if v.Kind == dumpfile.Null {
				cell = dbselectv1.Cell_builder{IsNull: proto.Bool(true)}
			}
			cells = append(cells, cell.Build())
		}
	case r.Short():
		row.Problem = dbselectv1.RowProblem_ROW_PROBLEM_SHORT.Enum()
	}
	row.Cells = cells
	return row.Build()
}

// dumpDB is a dump open as a connection. It names no plan of a statement, which would be SQLite's of a file.
type dumpDB struct {
	engine.DB
	inner *DB
}

var (
	_ engine.DumpFile         = (*dumpDB)(nil)
	_ engine.DataFiles        = (*dumpDB)(nil)
	_ engine.RowExporter      = (*dumpDB)(nil)
	_ engine.RowsProgresser   = (*dumpDB)(nil)
	_ engine.ReadOnlyQuerier  = (*dumpDB)(nil)
	_ engine.ReadOnlySessions = (*dumpDB)(nil)
	_ filedb.Holder           = (*dumpDB)(nil)
)

// open is the dump as it is open now, until release.
func (d *dumpDB) open() (*dumpSource, func()) {
	h, release := d.inner.hold()
	return h.dump, release
}

// Hold is its tables, for a query that reads them beside another connection's.
func (d *dumpDB) Hold() (filedb.Source, func()) { return d.inner.Hold() }

func (*dumpDB) QueriesReadOnly() {}
func (*dumpDB) OpensReadOnly()   {}

func (d *dumpDB) Describe(err error) *dbselectv1.QueryError {
	if view, ok := errors.AsType[*noRowsError](err); ok {
		return dbselectv1.QueryError_builder{Message: proto.String(view.Error())}.Build()
	}
	return describe(err)
}

func (d *dumpDB) ExportRows(ctx context.Context, queryID string, p engine.RowsParams, send func(columns []*dbselectv1.ResultColumn, rows []*dbselectv1.Row) error) error {
	return d.inner.ExportRows(ctx, queryID, p, send)
}

var errAlone = errors.New("a dump is a connection of its own, which takes no other file")

func (d *dumpDB) OpenFiles() ([]*dbselectv1.DataFile, []*dbselectv1.UnopenedFile) {
	s, release := d.open()
	defer release()
	return []*dbselectv1.DataFile{dbselectv1.DataFile_builder{Path: proto.String(s.dump.Path()), Dump: proto.Bool(true)}.Build()}, nil
}

func (d *dumpDB) OpenFile(string) (*dbselectv1.OpenFile, error) { return nil, errAlone }

func (d *dumpDB) RowsProgress(schema, name string) (float64, bool) {
	return d.inner.RowsProgress(schema, name)
}

func (d *dumpDB) FileProblems(context.Context, string) ([]*dbselectv1.FileProblem, error) {
	return nil, nil
}

func (d *dumpDB) SummarizeColumn(context.Context, string, string) (*dbselectv1.ColumnSummary, error) {
	return nil, errAlone
}

func (*dumpDB) FindRow(context.Context, string, uint64) (uint64, bool, error) {
	return 0, false, errAlone
}

// SetFiles reads the same dump again from its start.
func (d *dumpDB) SetFiles(ctx context.Context, files []*dbselectv1.DataFile, _ map[string]string) error {
	before, release := d.inner.hold()
	defer release()
	path := before.dump.dump.Path()
	if len(files) != 1 || absolute(files[0].GetPath()) != path {
		return &openError{files: []*dbselectv1.UnopenedFile{dbselectv1.UnopenedFile_builder{Path: &path, Reason: proto.String(errAlone.Error())}.Build()}}
	}
	next, err := holdDump(ctx, path)
	if err != nil {
		return err
	}
	return d.inner.replace(before, next, nil)
}

func (d *dumpDB) SetReading(reading bool) {
	s, release := d.open()
	defer release()
	s.dump.SetReading(reading)
}

func (d *dumpDB) Catalog(context.Context, bool) ([]*dbselectv1.Schema, error) {
	s, release := d.open()
	defer release()
	return s.catalog(), nil
}

func (s *dumpSource) catalog() []*dbselectv1.Schema {
	var out []*dbselectv1.Schema
	named := map[string]*dbselectv1.Schema{}
	schema := func(name string) *dbselectv1.Schema {
		if named[name] == nil {
			named[name] = dbselectv1.Schema_builder{Name: proto.String(name)}.Build()
			out = append(out, named[name])
		}
		return named[name]
	}
	for _, t := range s.Tables() {
		t := t.(*dumpTable)
		relation := dbselectv1.Relation_builder{Name: &t.name, Kind: t.relation().Enum(), EstimatedRows: proto.Float64(-1), Comment: proto.String(t.Comment())}
		if status := t.Status(); status.State == dumpfile.TableWhole {
			relation.EstimatedRows = proto.Float64(float64(status.Rows))
		}
		for _, c := range t.columns {
			relation.Columns = append(relation.Columns, c.Name)
		}
		in := schema(t.schema)
		in.SetRelations(append(in.GetRelations(), relation.Build()))
	}
	for _, o := range s.dump.Objects() {
		in := schema(s.schemaFor(o.Database, o.Schema))
		switch o.Kind {
		case dumpfile.View, dumpfile.MaterializedView:
			in.SetRelations(append(in.GetRelations(), dbselectv1.Relation_builder{Name: &o.Name, Kind: viewKind(o).Enum(), EstimatedRows: proto.Float64(-1)}.Build()))
		case dumpfile.Routine:
			kind := dbselectv1.RoutineKind_ROUTINE_KIND_FUNCTION
			switch {
			case o.Procedure:
				kind = dbselectv1.RoutineKind_ROUTINE_KIND_PROCEDURE
			case o.Aggregate:
				kind = dbselectv1.RoutineKind_ROUTINE_KIND_AGGREGATE
			}
			in.SetRoutines(append(in.GetRoutines(), dbselectv1.Routine_builder{
				Name: &o.Name, Kind: kind.Enum(), Arguments: &o.Arguments, ReturnType: &o.Returns, Language: &o.Language, Id: proto.String(routineID(o)),
			}.Build()))
		case dumpfile.Sequence:
			in.SetSequences(append(in.GetSequences(), dbselectv1.Sequence_builder{Name: &o.Name}.Build()))
		case dumpfile.Enum:
			in.SetEnumTypes(append(in.GetEnumTypes(), dbselectv1.EnumType_builder{Name: &o.Name, Labels: o.Labels}.Build()))
		}
	}
	slices.SortStableFunc(out, func(a, b *dbselectv1.Schema) int { return strings.Compare(a.GetName(), b.GetName()) })
	if len(out) == 0 {
		schema(s.schema)
	}
	return out
}

func routineID(o dumpfile.Object) string { return o.Name + "(" + o.Arguments + ")" }

func viewKind(o dumpfile.Object) dbselectv1.RelationKind {
	if o.Kind == dumpfile.MaterializedView {
		return dbselectv1.RelationKind_RELATION_KIND_MATERIALIZED_VIEW
	}
	return dbselectv1.RelationKind_RELATION_KIND_VIEW
}

func (t *dumpTable) relation() dbselectv1.RelationKind {
	switch {
	case t.Partitioned:
		return dbselectv1.RelationKind_RELATION_KIND_PARTITIONED_TABLE
	case t.Foreign():
		return dbselectv1.RelationKind_RELATION_KIND_FOREIGN_TABLE
	}
	return dbselectv1.RelationKind_RELATION_KIND_TABLE
}

func (s *dumpSource) table(schema, name string) *dumpTable {
	for _, t := range s.Tables() {
		if t := t.(*dumpTable); t.name == name && t.schema == schema {
			return t
		}
	}
	return nil
}

// object is one of a schema's that is no table.
func (s *dumpSource) object(schema, name string, kinds ...dumpfile.ObjectKind) (dumpfile.Object, error) {
	for _, o := range s.dump.Objects() {
		own := o.Name
		if o.Kind == dumpfile.Routine {
			own = routineID(o)
		}
		if own == name && slices.Contains(kinds, o.Kind) && s.schemaFor(o.Database, o.Schema) == schema {
			return o, nil
		}
	}
	return dumpfile.Object{}, fmt.Errorf("%w: %s.%s", engine.ErrRelationNotFound, schema, name)
}

func (d *dumpDB) Relation(_ context.Context, schema, name string) (*dbselectv1.RelationDetails, error) {
	s, release := d.open()
	defer release()
	t := s.table(schema, name)
	if t == nil {
		view, err := s.object(schema, name, dumpfile.View, dumpfile.MaterializedView)
		if err != nil {
			return nil, err
		}
		return dbselectv1.RelationDetails_builder{
			Schema: &schema, Name: &name, Kind: viewKind(view).Enum(), EstimatedRows: proto.Float64(-1), Definition: proto.String(view.Definition()),
			RowEdits: dbselectv1.RowEdits_ROW_EDITS_NONE.Enum(),
		}.Build(), nil
	}
	key := t.Key()
	out := dbselectv1.RelationDetails_builder{
		Schema: &schema, Name: &name, Kind: t.relation().Enum(), Comment: proto.String(t.Comment()), EstimatedRows: proto.Float64(-1),
		Definition: proto.String(t.Definition()), RowEdits: dbselectv1.RowEdits_ROW_EDITS_NONE.Enum(),
	}
	own := t.ColumnsNow()
	for i, c := range t.columns {
		column := dbselectv1.ColumnDetails_builder{
			Name: &c.Name, Ordinal: proto.Uint32(uint32(i + 1)), DataType: &c.Declared, Category: c.Category.Enum(), Nullable: proto.Bool(!own[i].NotNull),
			DefaultValue: &own[i].Default, Comment: &own[i].Comment, PrimaryKey: proto.Bool(slices.Contains(key, own[i].Name)),
		}
		if own[i].Generated {
			column.Generated = proto.String("generated")
		}
		out.Columns = append(out.Columns, column.Build())
	}
	for _, name := range key {
		if i := slices.IndexFunc(own, func(c dumpfile.Column) bool { return c.Name == name }); i >= 0 && i < len(t.columns) {
			out.PrimaryKey = append(out.PrimaryKey, t.columns[i].Name)
		}
	}
	return out.Build(), nil
}

// noRowsError is a view, whose rows only a server works out.
type noRowsError struct{ name string }

func (e *noRowsError) Error() string {
	return e.name + " is a view: a dump holds its definition and none of its rows, which a server works out"
}

// Missing says that a name is a view's.
func (s *dumpSource) Missing(name string) error {
	for _, o := range s.dump.Objects() {
		if (o.Kind == dumpfile.View || o.Kind == dumpfile.MaterializedView) && (strings.EqualFold(name, o.Name) || strings.EqualFold(name, s.schemaFor(o.Database, o.Schema)+"."+o.Name)) {
			return &noRowsError{o.Name}
		}
	}
	return nil
}

func (s *dumpSource) rowsOf(schema, name string) error {
	if s.table(schema, name) != nil {
		return nil
	}
	if _, err := s.object(schema, name, dumpfile.View, dumpfile.MaterializedView); err == nil {
		return &noRowsError{name}
	}
	return nil
}

func (d *dumpDB) Rows(ctx context.Context, p engine.RowsParams) (*dbselectv1.ResultSet, *dbselectv1.RowCount, error) {
	s, release := d.open()
	defer release()
	if err := s.rowsOf(p.Schema, p.Name); err != nil {
		return nil, nil, err
	}
	return d.inner.Rows(ctx, p)
}

func (d *dumpDB) DumpDefinition(schema string, kind engine.DumpObject, name string) (string, uint64, error) {
	s, release := d.open()
	defer release()
	kinds := []dumpfile.ObjectKind{dumpfile.View, dumpfile.MaterializedView}
	switch kind {
	case engine.DumpSequence:
		kinds = []dumpfile.ObjectKind{dumpfile.Sequence}
	case engine.DumpRoutine:
		kinds = []dumpfile.ObjectKind{dumpfile.Routine}
	default:
		if t := s.table(schema, name); t != nil {
			return t.Definition(), uint64(t.Line), nil
		}
	}
	o, err := s.object(schema, name, kinds...)
	if err != nil {
		return "", 0, err
	}
	return o.Definition(), uint64(o.Line), nil
}

var dumpStates = map[dumpfile.State]dbselectv1.DumpState{
	dumpfile.Reading: dbselectv1.DumpState_DUMP_STATE_READING, dumpfile.Stopped: dbselectv1.DumpState_DUMP_STATE_STOPPED, dumpfile.Whole: dbselectv1.DumpState_DUMP_STATE_WHOLE,
	dumpfile.Cut: dbselectv1.DumpState_DUMP_STATE_CUT, dumpfile.Damaged: dbselectv1.DumpState_DUMP_STATE_DAMAGED, dumpfile.Unmarked: dbselectv1.DumpState_DUMP_STATE_UNMARKED,
}

var dumpTableStates = map[dumpfile.TableState]dbselectv1.DumpTableState{
	dumpfile.TableWhole: dbselectv1.DumpTableState_DUMP_TABLE_STATE_WHOLE, dumpfile.TableReading: dbselectv1.DumpTableState_DUMP_TABLE_STATE_READING,
	dumpfile.TableNotReached: dbselectv1.DumpTableState_DUMP_TABLE_STATE_NOT_REACHED, dumpfile.TableListed: dbselectv1.DumpTableState_DUMP_TABLE_STATE_LISTED,
	dumpfile.TableCut: dbselectv1.DumpTableState_DUMP_TABLE_STATE_CUT, dumpfile.TableMissing: dbselectv1.DumpTableState_DUMP_TABLE_STATE_MISSING,
	dumpfile.TableNoRows: dbselectv1.DumpTableState_DUMP_TABLE_STATE_NO_ROWS,
}

// dumpItems are the kinds of what is no table's row: those passed over, then those not understood.
var dumpItems = []struct {
	kind   dumpfile.ItemKind
	proto  dbselectv1.DumpItemKind
	missed bool
}{
	{dumpfile.ClientCommand, dbselectv1.DumpItemKind_DUMP_ITEM_KIND_CLIENT_COMMAND, false},
	{dumpfile.Setting, dbselectv1.DumpItemKind_DUMP_ITEM_KIND_SETTING, false},
	{dumpfile.Grant, dbselectv1.DumpItemKind_DUMP_ITEM_KIND_GRANT, false},
	{dumpfile.Comment, dbselectv1.DumpItemKind_DUMP_ITEM_KIND_COMMENT, false},
	{dumpfile.NoRows, dbselectv1.DumpItemKind_DUMP_ITEM_KIND_NO_ROWS, false},
	{dumpfile.Generated, dbselectv1.DumpItemKind_DUMP_ITEM_KIND_GENERATED, false},
	{dumpfile.LargeObject, dbselectv1.DumpItemKind_DUMP_ITEM_KIND_LARGE_OBJECT, false},
	{dumpfile.Definition, dbselectv1.DumpItemKind_DUMP_ITEM_KIND_DEFINITION, false},
	{dumpfile.Secret, dbselectv1.DumpItemKind_DUMP_ITEM_KIND_SECRET, false},
	{dumpfile.Statement, dbselectv1.DumpItemKind_DUMP_ITEM_KIND_STATEMENT, true},
	{dumpfile.UnknownType, dbselectv1.DumpItemKind_DUMP_ITEM_KIND_TYPE, true},
	{dumpfile.UnknownBlock, dbselectv1.DumpItemKind_DUMP_ITEM_KIND_BLOCK, true},
	{dumpfile.OddRow, dbselectv1.DumpItemKind_DUMP_ITEM_KIND_ROW, true},
}

// renamed are the tables whose names SQLite would take for another's.
func (s *dumpSource) renamed() []*dbselectv1.DumpItem {
	var out []*dbselectv1.DumpItem
	for _, t := range s.Tables() {
		if t := t.(*dumpTable); t.name != t.Table.Name {
			title := fmt.Sprintf("%s.%s is named %q in SQL here: SQLite takes names that differ by the case of their letters for one", t.schema, t.Table.Name, t.name)
			if strings.HasPrefix(t.name, "table_") {
				title = fmt.Sprintf("%s.%s is named %q in SQL here: SQLite keeps names like it for itself", t.schema, t.Table.Name, t.name)
			}
			out = append(out, dbselectv1.DumpItem_builder{Line: proto.Uint64(uint64(t.Line)), Title: &title}.Build())
		}
	}
	return out
}

func (d *dumpDB) DumpItems(kind dbselectv1.DumpItemKind) []*dbselectv1.DumpItem {
	s, release := d.open()
	defer release()
	if kind == dbselectv1.DumpItemKind_DUMP_ITEM_KIND_NAME {
		out := s.renamed()
		return out[:min(len(out), 500)]
	}
	var out []*dbselectv1.DumpItem
	for _, k := range dumpItems {
		if k.proto != kind {
			continue
		}
		for _, i := range s.dump.Items(k.kind) {
			out = append(out, dbselectv1.DumpItem_builder{Line: proto.Uint64(uint64(i.Line)), Title: &i.Title, Text: &i.Text, Truncated: &i.Truncated}.Build())
		}
	}
	return out
}

func (d *dumpDB) Dump() *dbselectv1.Dump {
	source, release := d.open()
	defer release()
	s, path := source.dump.Status(), source.dump.Path()
	dialect := "PostgreSQL"
	switch {
	case source.dump.Postgres():
	case s.MariaDB:
		dialect = "MariaSQL"
	default:
		dialect = "MySQL"
	}
	out := dbselectv1.Dump_builder{
		Path: &path, MadeBy: &s.MadeBy, Server: &s.Server, Database: &s.Database, MadeAt: &s.MadeAt, Format: &s.Format, Compression: &s.Compression, Encoding: &s.Encoding,
		Dialect: &dialect, Size: proto.Uint64(uint64(s.Size)), ReadBytes: proto.Uint64(uint64(s.Read)), State: dumpStates[s.State].Enum(), ListsTables: &s.Lists,
		StructureOnly: &s.StructureOnly, DataOnly: &s.DataOnly, EndLine: proto.Uint64(uint64(s.EndLine)), Statements: proto.Uint64(uint64(s.Statements)),
		Indexes: proto.Uint32(uint32(s.Indexes)),
	}
	if s.Err != nil {
		out.Error = proto.String(s.Err.Error())
	}
	if s.Changed != nil {
		out.Changed = proto.String(s.Changed.Error())
		if changed, ok := errors.AsType[*dumpfile.ChangedError](s.Changed); ok {
			out.Changed, out.Gone = &changed.How, proto.Bool(changed.How == "was deleted")
		}
	}
	var rows int64
	tables := source.Tables()
	for i, t := range s.Tables {
		if i >= len(tables) {
			break
		}
		own := tables[i].(*dumpTable)
		if !t.Partitioned || t.Own() {
			rows += t.Rows
		}
		table := dbselectv1.DumpTable_builder{Schema: &own.schema, Name: &own.name, State: dumpTableStates[t.State].Enum(), Rows: proto.Uint64(uint64(t.Rows))}
		if own.name != own.Table.Name {
			table.WrittenName = &own.Table.Name
		}
		if t.Err != nil {
			table.Error = proto.String(t.Err.Error())
		} else if t.File != "" && t.State == dumpfile.TableMissing {
			table.Error = proto.String("its file " + t.File + " is not in the dump")
		} else if t.File != "" && t.State == dumpfile.TableCut {
			table.Error = proto.String("its file " + t.File + " ends early")
		}
		for j, c := range own.columns {
			if own.Table.Columns[j].Generated {
				table.GeneratedColumns = append(table.GeneratedColumns, c.Name)
			}
		}
		if s.In == own.Table {
			out.Reading = proto.String(own.schema + "." + own.name)
		}
		out.Tables = append(out.Tables, table.Build())
	}
	out.Rows = proto.Uint64(uint64(rows))
	var views, routines, sequences uint32
	for _, o := range source.dump.Objects() {
		switch o.Kind {
		case dumpfile.View, dumpfile.MaterializedView:
			views++
		case dumpfile.Routine:
			routines++
		case dumpfile.Sequence:
			sequences++
		}
	}
	out.Views, out.Routines, out.Sequences = &views, &routines, &sequences
	for _, k := range dumpItems {
		if n := s.Counts[k.kind]; n > 0 {
			count := dbselectv1.DumpItemCount_builder{Kind: k.proto.Enum(), Count: proto.Uint64(uint64(n))}.Build()
			if k.missed {
				out.NotUnderstood = append(out.NotUnderstood, count)
			} else {
				out.PassedOver = append(out.PassedOver, count)
			}
		}
	}
	if n := len(source.renamed()); n > 0 {
		out.NotUnderstood = append(out.NotUnderstood, dbselectv1.DumpItemCount_builder{Kind: dbselectv1.DumpItemKind_DUMP_ITEM_KIND_NAME.Enum(), Count: proto.Uint64(uint64(n))}.Build())
	}
	return out.Build()
}
