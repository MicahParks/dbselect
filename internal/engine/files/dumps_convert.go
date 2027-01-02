package files

import (
	"cmp"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/dumpfile"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/mysql"
	"github.com/MicahParks/dbselect/internal/engine/postgres"
	"github.com/MicahParks/dbselect/internal/engine/sqlite/filedb"
)

var (
	_ engine.ConvertedDump = (*dumpDB)(nil)
	_ engine.ConvertSource = (*dumpConvert)(nil)
	_ engine.RowsOnly      = (*dumpRowReader)(nil)
)

// dumpConvert is a schema of a dump as a conversion reads it: a database of the engine that wrote it, whose types are
// that engine's and whose rows are the file's.
type dumpConvert struct {
	*dumpDB
	engine.ConvertTypes
	of     dbselectv1.Engine
	schema string
}

func (d *dumpDB) ConvertSource(ctx context.Context, schema string) (engine.ConvertSource, error) {
	s, release := d.open()
	defer release()
	soon, cancel := context.WithTimeout(ctx, listWait)
	defer cancel()
	if err := s.dump.Read(soon); err != nil {
		if ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded) {
			err = dumpfile.ErrReading
		}
		return nil, err
	}
	return d.typesOf(s, schema), nil
}

// typesOf is a schema of the dump by its engine's types, as far as it is read.
func (d *dumpDB) typesOf(s *dumpSource, schema string) *dumpConvert {
	out := &dumpConvert{dumpDB: d, schema: schema, of: dbselectv1.Engine_ENGINE_POSTGRESQL, ConvertTypes: postgres.Types()}
	if !s.dump.Postgres() {
		if out.of = dbselectv1.Engine_ENGINE_MYSQL; s.dump.Facts().MariaDB {
			out.of = dbselectv1.Engine_ENGINE_MARIADB
		}
		out.ConvertTypes = mysql.Types(out.of)
	}
	return out
}

func (d *dumpConvert) Info() engine.Info {
	info := d.dumpDB.Info()
	info.Engine, info.DefaultSchema = d.of, d.schema
	return info
}

func (d *dumpConvert) postgres() bool { return d.of == dbselectv1.Engine_ENGINE_POSTGRESQL }

// tables are the schema's whose rows are converted: a partition's are its table's.
func (d *dumpConvert) tables(s *dumpSource) []*dumpTable {
	var out []*dumpTable
	for _, t := range s.Tables() {
		if t := t.(*dumpTable); t.schema == d.schema && !t.Partition() && !t.Foreign() {
			out = append(out, t)
		}
	}
	return out
}

func (d *dumpConvert) Catalog(context.Context, bool) ([]*dbselectv1.Schema, error) {
	s, release := d.open()
	defer release()
	out := dbselectv1.Schema_builder{Name: &d.schema}
	for _, t := range d.tables(s) {
		out.Relations = append(out.Relations, dbselectv1.Relation_builder{Name: &t.Table.Name, Kind: t.relation().Enum()}.Build())
	}
	return []*dbselectv1.Schema{out.Build()}, nil
}

func (d *dumpConvert) SchemaDiagram(context.Context, string) (*dbselectv1.SchemaDiagram, error) {
	s, release := d.open()
	defer release()
	out := dbselectv1.SchemaDiagram_builder{}
	for _, t := range d.tables(s) {
		out.Tables = append(out.Tables, dbselectv1.DiagramTable_builder{Name: &t.Table.Name}.Build())
	}
	return out.Build(), nil
}

func (*dumpConvert) Referencing(context.Context, string, string) ([]engine.ForeignKey, error) {
	return nil, nil
}

func (*dumpConvert) DataWriter(context.Context) (engine.DataWriter, error) {
	return nil, errors.New("a dump is never written")
}

// serials are PostgreSQL's names for an integer and the sequence it is numbered by.
var serials = map[string]string{
	"serial": "integer", "serial4": "integer", "bigserial": "bigint", "serial8": "bigint", "smallserial": "smallint", "serial2": "smallint",
}

// declared is a type as the engine's catalog names it, where a dump names every type with its schema.
func (d *dumpConvert) declared(name string) string {
	if !d.postgres() {
		return name
	}
	name = strings.TrimSpace(name)
	if plain := strings.ReplaceAll(name, `"`, ""); plain == strings.ToLower(plain) && plain != "char" && plain != "pg_catalog.char" {
		name = plain
	}
	return strings.TrimPrefix(strings.TrimPrefix(name, "pg_catalog."), "public.")
}

func (d *dumpConvert) Relation(_ context.Context, schema, name string) (*dbselectv1.RelationDetails, error) {
	s, release := d.open()
	defer release()
	t := s.written(schema, name)
	if t == nil {
		return nil, fmt.Errorf("%w: %s.%s", engine.ErrRelationNotFound, schema, name)
	}
	return d.relation(s, t), nil
}

func (d *dumpConvert) relation(s *dumpSource, t *dumpTable) *dbselectv1.RelationDetails {
	shape, key := t.Shape(), t.Key()
	out := dbselectv1.RelationDetails_builder{
		Schema: &d.schema, Name: &t.Table.Name, Kind: t.relation().Enum(), Comment: proto.String(t.Comment()), EstimatedRows: proto.Float64(-1),
		Definition: proto.String(t.Definition()), PrimaryKey: key, RowKey: key,
	}
	if status := t.Status(); status.State == dumpfile.TableWhole || status.State == dumpfile.TableNoRows {
		out.EstimatedRows = proto.Float64(float64(status.Rows))
	}
	for i, c := range t.ColumnsNow()[:len(t.columns)] {
		declared := d.declared(c.Type)
		numbered := shape.Numbered[c.Name]
		if plain, ok := serials[strings.ToLower(declared)]; ok && d.postgres() {
			declared, numbered = plain, "by default"
		}
		column := dbselectv1.ColumnDetails_builder{
			Name: &c.Name, Ordinal: proto.Uint32(uint32(i + 1)), DataType: &declared, Category: t.columns[i].Category.Enum(), Nullable: proto.Bool(!c.NotNull && !slices.Contains(key, c.Name)),
			DefaultValue: proto.String(cmp.Or(shape.Defaults[c.Name], c.Default)), Comment: &c.Comment, PrimaryKey: proto.Bool(slices.Contains(key, c.Name)), Identity: &numbered,
		}
		if c.Generated {
			column.Generated = proto.String(cmp.Or(shape.Computed[c.Name], "generated"))
		}
		if _, labels := s.dump.Declared(c.Type); len(labels) > 0 {
			column.EnumLabels = labels
		}
		out.Columns = append(out.Columns, column.Build())
	}
	kinds := map[dumpfile.ConstraintKind]dbselectv1.ConstraintKind{
		dumpfile.Unique: dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE, dumpfile.ForeignKey: dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY,
		dumpfile.Check: dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK, dumpfile.Exclusion: dbselectv1.ConstraintKind_CONSTRAINT_KIND_EXCLUSION,
	}
	for _, c := range shape.Constraints {
		b := dbselectv1.Constraint_builder{
			Name: &c.Name, Kind: kinds[c.Kind].Enum(), Columns: c.Columns, OnDelete: &c.OnDelete, OnUpdate: &c.OnUpdate, Check: &c.Condition, Definition: &c.Definition,
		}
		if c.Kind == dumpfile.ForeignKey {
			b.ReferencedSchema, b.ReferencedTable, b.ReferencedColumns = proto.String(s.schemaFor(c.References.Database, c.References.Schema)), &c.References.Name, c.To
		}
		out.Constraints = append(out.Constraints, b.Build())
	}
	for _, i := range shape.Indexes {
		out.Indexes = append(out.Indexes, dbselectv1.Index_builder{
			Name: &i.Name, Columns: i.Columns, Include: i.Include, Unique: &i.Unique, Method: &i.Method, Definition: &i.Definition,
		}.Build())
	}
	out.Unreadable = proto.String(strings.Join(d.unread(s, t, shape), "; "))
	return out.Build()
}

// unread is what of a table the dump does not say.
func (d *dumpConvert) unread(s *dumpSource, t *dumpTable, shape *dumpfile.Shape) []string {
	var out []string
	switch status := s.dump.Status(); {
	case status.Lists:
	case status.State == dumpfile.Cut, status.State == dumpfile.Damaged:
		out = append(out, "the dump ends early, and its keys and indexes come after its rows: those it lacks are not made")
	}
	if shape.Lost {
		out = append(out, "the dump's definitions are longer than dbSelect holds, so some of this table's are not made")
	}
	if !d.postgres() && !s.dump.InUTC() && slices.ContainsFunc(t.columns, func(c filedb.Column) bool { return strings.HasPrefix(strings.ToLower(c.Declared), "timestamp") }) {
		out = append(out, "the dump does not say the time zone its timestamps are in: they are taken as UTC")
	}
	return out
}

func (d *dumpConvert) DataTable(_ context.Context, schema, name string) (engine.DataTable, error) {
	s, release := d.open()
	defer release()
	t := s.written(schema, name)
	if t == nil {
		return engine.DataTable{}, fmt.Errorf("%w: %s.%s", engine.ErrRelationNotFound, schema, name)
	}
	own := map[string]dumpfile.Column{}
	for _, c := range t.Table.Columns {
		own[c.Name] = c
	}
	shape := t.Shape()
	out := engine.DataTableOf(d.relation(s, t), func(c *dbselectv1.ColumnDetails) engine.DataColumn {
		o := own[c.GetName()]
		if o.Hidden() {
			return engine.DataColumn{Type: engine.DataType{Why: "dbSelect does not show its secrets"}}
		}
		if o.Generated && !s.dump.Facts().MariaDB {
			return engine.DataColumn{Type: engine.DataType{Why: "the database computes it, and a dump holds none of its values"}}
		}
		base, _ := s.dump.Declared(o.Type)
		base = d.declared(base)
		_, column, _ := d.ColumnType(cmp.Or(base, c.GetDataType()))
		if len(c.GetEnumLabels()) > 0 {
			column = engine.DataColumn{Type: engine.DataType{Kind: engine.KindText}}
		}
		column.Base, column.Identity, column.Always = base, c.GetIdentity() != "", shape.Updated[c.GetName()]
		return column
	})
	out.NoSync = "a dump is never written"
	return out, nil
}

// ColumnType is false for a type the dump does not say.
func (d *dumpConvert) ColumnType(declared string) (engine.ColumnType, engine.DataColumn, bool) {
	if declared == "" {
		return engine.ColumnType{}, engine.DataColumn{Type: engine.DataType{Why: "the dump does not say its type"}}, false
	}
	return d.ConvertTypes.ColumnType(declared)
}

// Carry keeps what only a server turns into another form as the dump writes it: money as its text, and a shape or a
// vector as its bytes.
func (d *dumpConvert) Carry(c engine.DataColumn) (engine.ColumnType, engine.DataColumn, string, bool) {
	if c.Type.Kind != engine.KindOwn {
		return engine.ColumnType{}, c, "", false
	}
	c.Read, c.Write = nil, nil
	if !d.postgres() && !strings.HasPrefix(c.Type.Own, "inet") {
		c.Type = engine.DataType{Kind: engine.KindBytes}
		return engine.ColumnType{Kind: engine.KindBytes}, c, "the bytes the dump holds for it", true
	}
	c.Type = engine.DataType{Kind: engine.KindText}
	return engine.ColumnType{Kind: engine.KindText}, c, "the text the dump holds for it", true
}

func (d *dumpConvert) Folded(context.Context, string) (map[[2]string]bool, error) {
	s, release := d.open()
	defer release()
	out := map[[2]string]bool{}
	for _, t := range d.tables(s) {
		if d.postgres() {
			for _, c := range t.Table.Columns {
				if d.declared(c.Type) == "citext" {
					out[[2]string{t.Table.Name, c.Name}] = true
				}
			}
			continue
		}
		folded := t.Shape().Folded
		for _, c := range t.Table.Columns {
			if folded[c.Name] && (c.Kind == dumpfile.KindText || c.Kind == dumpfile.KindEnum || strings.HasPrefix(strings.ToLower(c.Type), "set")) {
				out[[2]string{t.Table.Name, c.Name}] = true
			}
		}
	}
	return out, nil
}

func (d *dumpConvert) Remains(context.Context, string) ([]engine.Remainder, error) {
	s, release := d.open()
	defer release()
	var out []engine.Remainder
	kinds := map[dumpfile.ObjectKind]string{dumpfile.View: "view", dumpfile.MaterializedView: "materialized view", dumpfile.Routine: "function", dumpfile.Sequence: "sequence"}
	for _, o := range s.dump.Objects() {
		kind := kinds[o.Kind]
		if kind == "" || s.schemaFor(o.Database, o.Schema) != d.schema {
			continue
		}
		r := engine.Remainder{Kind: kind, Name: o.Name, Source: o.Definition()}
		switch {
		case o.Kind == dumpfile.Sequence && strings.Contains(r.Source, " OWNED BY "):
			// It numbers a column, which is numbered in the target too.
			continue
		case o.Kind == dumpfile.Routine:
			if r.Name = routineID(o); o.Language == "event" {
				r.Kind, r.Name = "event", o.Name
			} else if o.Procedure {
				r.Kind = "procedure"
			} else if o.Aggregate {
				r.Kind = "aggregate"
			}
		}
		out = append(out, r)
	}
	for _, t := range s.Tables() {
		t := t.(*dumpTable)
		if t.schema != d.schema || t.Partition() {
			continue
		}
		if t.Foreign() {
			out = append(out, engine.Remainder{Kind: "foreign table", Name: t.Table.Name, Source: t.Definition()})
			continue
		}
		for _, a := range t.Shape().Attached {
			out = append(out, engine.Remainder{Kind: a.Kind, Name: a.Name, Table: t.Table.Name, Source: a.Definition})
		}
	}
	return out, nil
}

func (d *dumpConvert) DataReader(context.Context, bool) (engine.DataReader, error) {
	h, release := d.inner.hold()
	return &dumpRowReader{held: h, convert: d, release: release}, nil
}

// dumpRowReader reads a dump's rows as a database's own reader gives them, each value as its kind's text.
type dumpRowReader struct {
	*held
	convert *dumpConvert
	release func()
}

func (r *dumpRowReader) Close() { r.release() }

func (*dumpRowReader) Moves() string { return "" }

func (*dumpRowReader) ReadsRowsOnly() {}

func (r *dumpRowReader) ReadData(ctx context.Context, st engine.DataStatement, columns []engine.DataColumn, row func([][]byte) error) error {
	if st.Rows == nil {
		return errors.New("a dump's rows are read by no SQL")
	}
	t := r.dump.written(r.convert.schema, st.Rows.Table)
	if t == nil {
		return fmt.Errorf("%w: %s.%s", engine.ErrRelationNotFound, r.convert.schema, st.Rows.Table)
	}
	places := make([]int, len(st.Rows.Columns))
	for i, name := range st.Rows.Columns {
		if places[i] = slices.IndexFunc(t.Table.Columns, func(c dumpfile.Column) bool { return c.Name == name }); places[i] < 0 || places[i] >= len(t.columns) {
			return fmt.Errorf("%s has no column %s", st.Rows.Table, name)
		}
	}
	tests, err := r.tests(ctx, t, r.convert.schema, st.Rows.Where)
	if err != nil {
		return err
	}
	read := func(from *dumpfile.Rows, values [][]byte) error {
		if n := len(from.Extra()); n > 0 {
			return fmt.Errorf("row %d has %d values more than the table has columns", from.Number(), n)
		}
		for i, at := range places {
			v := from.Values()[at]
			if v.Kind == dumpfile.Absent {
				return fmt.Errorf("row %d gives %s no value: a restore would give it its default, which only a server works out", from.Number(), st.Rows.Columns[i])
			}
			values[i] = r.convert.given(t, at, v, columns[i].Type.Kind)
		}
		return nil
	}
	values := make([][]byte, len(places))
	if st.Rows.Key == nil {
		return t.each(ctx, tests, func(from *dumpfile.Rows) error {
			if err := read(from, values); err != nil {
				return err
			}
			return row(values)
		})
	}
	var failed error
	fail := func(err error) {
		if failed == nil {
			failed = err
		}
	}
	err = shares(ctx, t, tests, func(out []byte, from *dumpfile.Rows) []byte {
		if err := read(from, values); err != nil {
			fail(err)
			return out
		}
		return st.Rows.Key(out, values)
	}, func(from *dumpfile.Rows) [][]byte {
		out := make([][]byte, len(values))
		if err := read(from, out); err != nil {
			fail(err)
		}
		return engine.CloneValues(out)
	}, func(kept [][]byte) int {
		n := 24 * len(kept)
		for _, v := range kept {
			n += len(v)
		}
		return n
	}, func(_ []byte, kept [][]byte) error {
		if failed != nil {
			return failed
		}
		return row(kept)
	})
	if failed != nil {
		return failed
	}
	return err
}

// tests are those of a condition in SQL, none where there is none.
func (h *held) tests(ctx context.Context, t *dumpTable, schema, where string) ([]rowTest, error) {
	if strings.TrimSpace(where) == "" {
		return nil, nil
	}
	set, err := h.db.MatchingOf(ctx, schema, t.name, where)
	if err != nil {
		return nil, err
	}
	tests, _, err := t.tests(filedb.Query{Where: set})
	return tests, err
}

// given is a value as the engine's own reader gives it, nil for NULL. as is the kind of the column it is read as.
func (d *dumpConvert) given(t *dumpTable, at int, v dumpfile.Value, as engine.DataKind) []byte {
	if v.Kind == dumpfile.Null {
		return nil
	}
	c := t.Table.Columns[at]
	declared := strings.ToLower(c.Type)
	out := v.Data
	switch {
	case c.Kind == dumpfile.KindBoolean:
		switch string(truth(v.Data)) {
		case "t":
			out = []byte("true")
		case "f":
			out = []byte("false")
		}
	case !d.postgres() && strings.HasPrefix(declared, "bit"):
		if v.Kind == dumpfile.Bytes || !isNumber(v.Data) {
			out = new(big.Int).SetBytes(v.Data).Append(nil, 10)
		}
	case c.Kind == dumpfile.KindBytes:
		if out = t.bytes(v); as != engine.KindBytes && !strings.Contains(declared, "blob") && !strings.Contains(declared, "binary") && !d.postgres() {
			// A shape or a vector, which the engine writes from its hexadecimal.
			out = []byte(strings.ToUpper(hex.EncodeToString(out)))
		}
	}
	if out == nil {
		return []byte{}
	}
	return out
}

func isNumber(b []byte) bool {
	return len(b) > 0 && !slices.ContainsFunc(b, func(c byte) bool { return c < '0' || c > '9' })
}
