package files

import (
	"cmp"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/bakfile"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlserver"
)

var (
	_ engine.ConvertedDump = (*backupDB)(nil)
	_ engine.ConvertSource = (*backupConvert)(nil)
	_ engine.DoubtedSource = (*backupConvert)(nil)
	_ engine.RowsOnly      = (*backupRowReader)(nil)
)

// backupConvert is a schema of a backup as a conversion reads it: a SQL Server database whose rows are the file's.
type backupConvert struct {
	*backupDB
	engine.ConvertTypes
	schema string
}

var errStillJudging = errors.New("dbSelect is still reading the backup's log, which says whether its tables are whole: try again in a moment")

func (d *backupDB) ConvertSource(ctx context.Context, schema string) (engine.ConvertSource, error) {
	s, release := d.open()
	defer release()
	soon, cancel := context.WithTimeout(ctx, listWait)
	defer cancel()
	select {
	case <-s.settled:
	case <-soon.Done():
		return nil, cmp.Or(ctx.Err(), errStillJudging)
	}
	return d.typesOf(schema), nil
}

// typesOf is a schema of the backup by SQL Server's types.
func (d *backupDB) typesOf(schema string) *backupConvert {
	return &backupConvert{backupDB: d, ConvertTypes: sqlserver.Types(), schema: schema}
}

func (d *backupConvert) Info() engine.Info {
	info := d.backupDB.Info()
	info.Engine, info.DefaultSchema = dbselectv1.Engine_ENGINE_SQLSERVER, d.schema
	return info
}

// tables are the schema's whose rows are all there, and the rest each with why.
func (d *backupConvert) tables(s *backupSource) (whole, rest []*backupTable, why []string) {
	for _, t := range s.tables {
		t := t.(*backupTable)
		if t.schema != d.schema {
			continue
		}
		_, cut := s.cut(t)
		switch {
		case t.Unread != "":
			rest, why = append(rest, t), append(why, t.Unread)
		case cut:
			rest, why = append(rest, t), append(why, "the backup is cut short, and not all of its rows are in it")
		default:
			whole = append(whole, t)
		}
	}
	return whole, rest, why
}

func (d *backupConvert) Catalog(context.Context, bool) ([]*dbselectv1.Schema, error) {
	s, release := d.open()
	defer release()
	out := dbselectv1.Schema_builder{Name: &d.schema}
	whole, _, _ := d.tables(s)
	for _, t := range whole {
		out.Relations = append(out.Relations, dbselectv1.Relation_builder{Name: &t.Table.Name, Kind: dbselectv1.RelationKind_RELATION_KIND_TABLE.Enum()}.Build())
	}
	return []*dbselectv1.Schema{out.Build()}, nil
}

func (d *backupConvert) SchemaDiagram(context.Context, string) (*dbselectv1.SchemaDiagram, error) {
	s, release := d.open()
	defer release()
	out := dbselectv1.SchemaDiagram_builder{}
	whole, _, _ := d.tables(s)
	for _, t := range whole {
		out.Tables = append(out.Tables, dbselectv1.DiagramTable_builder{Name: &t.Table.Name}.Build())
	}
	return out.Build(), nil
}

func (*backupConvert) Referencing(context.Context, string, string) ([]engine.ForeignKey, error) {
	return nil, nil
}

func (*backupConvert) DataWriter(context.Context) (engine.DataWriter, error) {
	return nil, errors.New("a backup is never written")
}

func (d *backupConvert) Relation(_ context.Context, schema, name string) (*dbselectv1.RelationDetails, error) {
	s, release := d.open()
	defer release()
	t := s.written(schema, name)
	if t == nil {
		return nil, fmt.Errorf("%w: %s.%s", engine.ErrRelationNotFound, schema, name)
	}
	return d.relation(s, t), nil
}

func (d *backupConvert) relation(s *backupSource, t *backupTable) *dbselectv1.RelationDetails {
	shape := t.Shape
	out := dbselectv1.RelationDetails_builder{
		Schema: &d.schema, Name: &t.Table.Name, Kind: dbselectv1.RelationKind_RELATION_KIND_TABLE.Enum(), Comment: &shape.Comment,
		EstimatedRows: proto.Float64(float64(t.Count())), RowKey: rowKeyOf(shape),
	}
	if t.Key != nil {
		out.PrimaryKey = t.Key.Columns
	}
	for i, c := range shape.Columns {
		column := dbselectv1.ColumnDetails_builder{
			Name: &c.Name, Ordinal: proto.Uint32(uint32(i + 1)), DataType: proto.String(cmp.Or(c.Alias, c.Type, "varbinary(max)")), Nullable: &c.Nullable,
			PrimaryKey: proto.Bool(slices.Contains(out.PrimaryKey, c.Name)), Comment: &c.Comment, Beyond: proto.String(c.Clauses(true)),
		}
		if c.Collation != "" && c.Collation != s.backup.Collation() && c.Alias == "" && c.Type != "sysname" {
			column.Collation = proto.String("COLLATE " + c.Collation)
		}
		switch {
		case c.Computed != "":
			column.Generated = &c.Computed
		case c.Default != "":
			column.DefaultValue, column.DefaultName = &c.Default, &c.DefaultName
		}
		if c.Identity {
			column.Identity = proto.String("identity")
		}
		out.Columns = append(out.Columns, column.Build())
	}
	parts := &sqlserver.IndexParts{Filters: map[string]string{}, Options: map[string]string{}, Descending: map[string][]string{}, Ordered: map[string][]string{}}
	var hidden []string
	for _, i := range shape.Indexes {
		index := dbselectv1.Index_builder{Name: &i.Name, Unique: &i.Unique, Primary: &i.Primary, Method: &i.Kind, Include: i.Include}
		for _, c := range i.Columns {
			index.Columns = append(index.Columns, c.Name)
			if c.Descending {
				parts.Descending[i.Name] = append(parts.Descending[i.Name], c.Name)
			}
		}
		if i.Filtered && i.Filter == "" {
			hidden = append(hidden, "the condition of the index "+i.Name+" is not in the backup")
			continue
		}
		parts.Filters[i.Name], parts.Ordered[i.Name] = i.Filter, i.Order
		if i.Ignores {
			parts.Options[i.Name] = sqlserver.IgnoresDuplicates
		}
		out.Indexes = append(out.Indexes, index.Build())
		if i.Primary || i.Key {
			kind := dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE
			if i.Primary {
				kind = dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY
			}
			out.Constraints = append(out.Constraints, dbselectv1.Constraint_builder{Name: &i.Name, Kind: kind.Enum(), Columns: index.Columns}.Build())
		}
	}
	for _, c := range shape.Checks {
		if c.Condition == "" {
			hidden = append(hidden, "the condition of the check "+c.Name+" is not in the backup")
			continue
		}
		out.Constraints = append(out.Constraints, dbselectv1.Constraint_builder{
			Name: &c.Name, Kind: dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK.Enum(), Check: &c.Condition, Definition: &c.Condition,
			Beyond: proto.String(c.Clauses()),
		}.Build())
	}
	for _, c := range shape.ForeignKeys {
		out.Constraints = append(out.Constraints, dbselectv1.Constraint_builder{
			Name: &c.Name, Kind: dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY.Enum(), Columns: c.Columns, ReferencedColumns: c.To,
			ReferencedSchema: proto.String(s.schemas[c.Schema]), ReferencedTable: &c.Table, OnDelete: &c.OnDelete, OnUpdate: &c.OnUpdate,
			Beyond: proto.String(c.Clauses()),
		}.Build())
	}
	for _, m := range s.backup.Modules {
		if m.Kind == bakfile.Trigger && m.Schema == t.Table.Schema && m.On == t.Table.Name {
			out.Triggers = append(out.Triggers, dbselectv1.Trigger_builder{
				Name: &m.Name, Definition: proto.String(strings.TrimSpace(m.Shown())), Enabled: proto.Bool(!m.Disabled),
			}.Build())
		}
	}
	slices.SortStableFunc(out.Constraints, func(a, b *dbselectv1.Constraint) int { return strings.Compare(a.GetName(), b.GetName()) })
	out.Unreadable = proto.String(strings.Join(hidden, "; "))
	r := out.Build()
	sqlserver.Describe(r, parts)
	if h := shape.History; h != nil {
		sqlserver.SetHistory(r, s.schemas[h.Schema], h.Name, "", "")
	} else if h := shape.HistoryOf; h != nil {
		sqlserver.SetHistory(r, "", "", s.schemas[h.Schema], h.Name)
	}
	r.SetDefinition("")
	return r
}

func (d *backupConvert) DataTable(_ context.Context, schema, name string) (engine.DataTable, error) {
	s, release := d.open()
	defer release()
	t := s.written(schema, name)
	if t == nil {
		return engine.DataTable{}, fmt.Errorf("%w: %s.%s", engine.ErrRelationNotFound, schema, name)
	}
	at := 0
	out := engine.DataTableOf(d.relation(s, t), func(c *dbselectv1.ColumnDetails) engine.DataColumn {
		own := t.Shape.Columns[at]
		at++
		if i := slices.IndexFunc(t.Left, func(l bakfile.LeftColumn) bool { return l.Name == own.Name }); i >= 0 {
			return engine.DataColumn{Type: engine.DataType{Why: t.Left[i].Why}}
		}
		declared := cmp.Or(own.Type, "varbinary(max)")
		_, column, _ := d.ColumnType(declared)
		if own.Alias != "" {
			column.Base = declared
		}
		if column.Identity = own.Identity; own.Period {
			column.Computed = "SQL Server writes it"
		}
		return column
	})
	out.NoSync = "a backup is never written"
	return out, nil
}

// rowKeyOf is the columns a row is found by, as SQL Server's is: the primary key's, or those of the unique index of the
// fewest columns, none of which takes NULL.
func rowKeyOf(shape *bakfile.Shape) []string {
	var out []string
	for _, i := range shape.Indexes {
		takesNull := func(c bakfile.IndexColumn) bool {
			return slices.ContainsFunc(shape.Columns, func(own bakfile.Declaration) bool { return own.Name == c.Name && own.Nullable })
		}
		if !i.Primary && !i.Key && !i.Unique || i.Filtered || i.Kind != bakfile.Clustered && i.Kind != bakfile.Nonclustered || slices.ContainsFunc(i.Columns, takesNull) {
			continue
		}
		if !i.Primary && out != nil && len(i.Columns) >= len(out) {
			continue
		}
		out = nil
		for _, c := range i.Columns {
			out = append(out, c.Name)
		}
		if i.Primary {
			return out
		}
	}
	return out
}

// Carry gives a path of a hierarchy and a shape as the text that SQL Server's own reader carries them as.
func (d *backupConvert) Carry(c engine.DataColumn) (engine.ColumnType, engine.DataColumn, string, bool) {
	if c.Type.Kind == engine.KindNone {
		// A column whose values are not read says another reason than its type's.
		if _, own, _ := d.ColumnType(c.Declared); own.Type.Why != c.Type.Why {
			return engine.ColumnType{}, c, "", false
		}
	}
	return d.ConvertTypes.Carry(c)
}

func (d *backupConvert) Folded(context.Context, string) (map[[2]string]bool, error) {
	s, release := d.open()
	defer release()
	out := map[[2]string]bool{}
	whole, _, _ := d.tables(s)
	for _, t := range whole {
		for _, c := range t.Shape.Columns {
			if strings.Contains(c.Collation, "_CI_") {
				out[[2]string{t.Table.Name, c.Name}] = true
			}
		}
	}
	return out, nil
}

var remainderKinds = map[string]string{
	bakfile.View: "view", bakfile.Procedure: "procedure", bakfile.Function: "function", bakfile.Trigger: "trigger",
	bakfile.Sequence: "sequence", bakfile.Synonym: "synonym",
}

func (d *backupConvert) Remains(context.Context, string) ([]engine.Remainder, error) {
	s, release := d.open()
	defer release()
	var out []engine.Remainder
	for _, m := range slices.Concat(s.backup.Modules, s.backup.Others) {
		if s.schemas[m.Schema] == d.schema {
			out = append(out, engine.Remainder{Kind: remainderKinds[m.Kind], Name: m.Name, Table: m.On, Source: m.Text})
		}
	}
	_, rest, why := d.tables(s)
	for i, t := range rest {
		out = append(out, engine.Remainder{Kind: "table", Name: t.Table.Name, Source: t.Definition(), Why: why[i]})
	}
	slices.SortStableFunc(out, func(a, b engine.Remainder) int {
		return cmp.Or(strings.Compare(a.Kind, b.Kind), strings.Compare(a.Table, b.Table), strings.Compare(a.Name, b.Name))
	})
	return out, nil
}

// Doubt says of the tables that a restore of the backup may give other rows.
func (d *backupConvert) Doubt(tables []string) string {
	s, release := d.open()
	defer release()
	return s.doubtOf(d.schema, func(t *backupTable) bool { return slices.Contains(tables, t.Table.Name) })
}

func (d *backupConvert) DataReader(context.Context, bool) (engine.DataReader, error) {
	h, release := d.inner.hold()
	return &backupRowReader{held: h, schema: d.schema, release: release}, nil
}

// backupRowReader reads a backup's rows as a server's own reader gives them, each value as its kind's text.
type backupRowReader struct {
	*held
	schema  string
	release func()
}

func (r *backupRowReader) Close() { r.release() }

// Moves is empty: the plan says which of its tables are in doubt.
func (*backupRowReader) Moves() string { return "" }

func (*backupRowReader) ReadsRowsOnly() {}

func (r *backupRowReader) ReadData(ctx context.Context, st engine.DataStatement, columns []engine.DataColumn, row func([][]byte) error) error {
	if st.Rows == nil {
		return errors.New("a backup's rows are read by no SQL")
	}
	t := r.backup.written(r.schema, st.Rows.Table)
	if t == nil {
		return fmt.Errorf("%w: %s.%s", engine.ErrRelationNotFound, r.schema, st.Rows.Table)
	}
	if err := t.whole(ctx); err != nil {
		return err
	}
	places := make([]int, len(st.Rows.Columns))
	for i, name := range st.Rows.Columns {
		if places[i] = slices.IndexFunc(t.Table.Columns, func(c bakfile.Column) bool { return c.Name == name }); places[i] < 0 {
			return fmt.Errorf("%s has no column %s that is read", st.Rows.Table, name)
		}
	}
	var keep func(number int64) bool
	if strings.TrimSpace(st.Rows.Where) != "" {
		set, err := r.db.MatchingOf(ctx, r.schema, t.name, st.Rows.Where)
		if err != nil {
			return err
		}
		keep = set.Has
	}
	values := t.valuesOf(places, func(out []byte, at, i int, v bakfile.Value) ([]byte, error) {
		return t.appendGiven(out, at, v, columns[i].Type.Kind)
	})
	if st.Rows.Key != nil {
		var key []byte
		return t.failed(ctx, t.inOrder(ctx, keep, func(from *bakfile.Rows) ([]byte, [][]byte, error) {
			made, err := values(from)
			if err != nil {
				return nil, nil, err
			}
			key = st.Rows.Key(key[:0], made)
			return key, made, nil
		}, func(kept [][]byte, _ int64) error { return row(kept) }))
	}
	rows, err := t.Table.Scan(ctx, 0)
	if err != nil {
		return t.failed(ctx, err)
	}
	defer rows.Close()
	for number := int64(0); rows.Next(ctx); number++ {
		if keep != nil && !keep(number) {
			continue
		}
		made, err := values(rows)
		if err != nil {
			return t.failed(ctx, err)
		}
		if err := row(made); err != nil {
			return err
		}
	}
	return t.failed(ctx, cmp.Or(rows.Err(), t.source.backup.Changed()))
}

// whole refuses a table that is not all in the backup.
func (t *backupTable) whole(ctx context.Context) error {
	if err := t.Ready(ctx); err != nil {
		return &backupError{err}
	}
	if lost, err := t.Lost(ctx); err != nil {
		return t.failed(ctx, err)
	} else if lost > 0 {
		return &backupError{&bakfile.CutError{What: "the backup is cut short, and " + t.name + " is not all in it"}}
	}
	return nil
}

// appendGiven is a value as SQL Server's own reader gives it to a copy. as is the kind of the column it is read as.
func (t *backupTable) appendGiven(out []byte, at int, v bakfile.Value, as engine.DataKind) ([]byte, error) {
	switch t.Table.Columns[at].Kind {
	case bakfile.KindBoolean:
		return strconv.AppendBool(out, v.Integer != 0), nil
	case bakfile.KindInteger:
		return strconv.AppendInt(out, v.Integer, 10), nil
	case bakfile.KindReal:
		return strconv.AppendFloat(out, v.Real, 'g', -1, t.bits(at)), nil
	case bakfile.KindBytes:
		switch {
		case as == engine.KindBytes:
		case as == engine.KindText && bakfile.Own(t.Table.Columns[at].Base):
			return t.appendOwnGiven(out, at, v.Bytes)
		default:
			// What the engine writes a type of its own from.
			return append(out, strings.ToUpper(hex.EncodeToString(v.Bytes))...), nil
		}
	}
	return append(out, v.Bytes...), nil
}
