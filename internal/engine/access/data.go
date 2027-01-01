package access

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/accessfile"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlite/filedb"
)

var _ engine.DataComparer = (*DB)(nil)

const onlyRead = "an Access database is only read"

// diagramTables is far past what a file of 2 GB holds of use in one drawing.
const diagramTables = 2000

func (d *DB) SchemaDiagram(ctx context.Context, schema string) (*dbselectv1.SchemaDiagram, error) {
	return engine.DiagramByRelation(ctx, d, schema, diagramTables)
}

func (d *DB) DataTable(ctx context.Context, schema, name string) (engine.DataTable, error) {
	r, err := d.Relation(ctx, schema, name)
	if err != nil {
		return engine.DataTable{}, err
	}
	t, err := d.table(schema, name)
	if err != nil {
		return engine.DataTable{}, err
	}
	at := -1
	out := engine.DataTableOf(r, func(*dbselectv1.ColumnDetails) engine.DataColumn {
		at++
		return t.dataColumn(at)
	})
	out.Key, out.NoSync, out.Sorted = r.GetPrimaryKey(), onlyRead, t.sorted(sortedWhole)
	return out, nil
}

// sortedWhole is the size of a file whose tables are sorted with their long values, which SQLite does in memory.
const sortedWhole = 64 << 20

// sorted reads a table by its keys, sorted alone, where its long values may be most of a file larger than whole.
func (t *table) sorted(whole int64) func(selected, from, where, order string) string {
	const row = "dbselect row"
	id := ""
	for _, name := range []string{"rowid", "_rowid_", "oid"} {
		if id == "" && !t.has(name) {
			id = name
		}
	}
	long := slices.ContainsFunc(t.Table.Columns, func(c accessfile.Column) bool {
		return c.Type == accessfile.LongText || c.Type == accessfile.OLE
	})
	if !long || id == "" || t.has(row) || t.source.file.Size() < whole {
		return nil
	}
	return func(selected, from, where, order string) string {
		// The limit keeps SQLite from sorting the whole of the join instead.
		return "SELECT " + selected + " FROM (SELECT " + id + ` AS "` + row + `" FROM ` + from + where + " ORDER BY " + order + " LIMIT -1) k CROSS JOIN " +
			from + " t ON t." + id + ` = k."` + row + `"`
	}
}

func (t *table) has(name string) bool {
	return slices.ContainsFunc(t.columns, func(c filedb.Column) bool { return strings.EqualFold(c.Name, name) })
}

func (t *table) dataColumn(i int) engine.DataColumn {
	c := &t.Table.Columns[i]
	kind, _ := held(c.Type, c.Precision, c.Scale, c.Size, t.Times(i))
	return dataOf(kind)
}

// held is a type in terms no engine owns, false for one that is not read.
func held(t accessfile.Type, precision, scale, size int, times bool) (engine.ColumnType, bool) {
	whole := func(bits int) engine.ColumnType { return engine.ColumnType{Kind: engine.KindNumber, Bits: bits} }
	switch t {
	case accessfile.Boolean:
		return engine.ColumnType{Kind: engine.KindBool}, true
	case accessfile.Byte:
		return engine.ColumnType{Kind: engine.KindNumber, Bits: 8, Unsigned: true}, true
	case accessfile.Integer:
		return whole(16), true
	case accessfile.Long, accessfile.Complex:
		return whole(32), true
	case accessfile.BigInteger:
		return whole(64), true
	case accessfile.Currency:
		return engine.ColumnType{Kind: engine.KindNumber, Digits: 19, Scale: 4}, true
	case accessfile.Decimal:
		return engine.ColumnType{Kind: engine.KindNumber, Digits: precision, Scale: scale}, true
	case accessfile.Single:
		return engine.ColumnType{Kind: engine.KindFloat, Bits: 32, NaN: true, Infinite: true}, true
	case accessfile.Double:
		return engine.ColumnType{Kind: engine.KindFloat, Bits: 64, NaN: true, Infinite: true}, true
	case accessfile.DateTime:
		if times {
			return engine.ColumnType{Kind: engine.KindTime, Fraction: 3}, true
		}
		return engine.ColumnType{Kind: engine.KindTimestamp, Fraction: 3, First: "0100-01-01 00:00:00", Last: "9999-12-31 23:59:59.999"}, true
	case accessfile.DateTimeExtended:
		return engine.ColumnType{Kind: engine.KindTimestamp, Fraction: 7, First: "0001-01-01 00:00:00", Last: "9999-12-31 23:59:59.9999999"}, true
	case accessfile.ShortText:
		return engine.ColumnType{Kind: engine.KindText, Length: size, Unit: engine.UnitUTF16}, true
	case accessfile.LongText:
		return engine.ColumnType{Kind: engine.KindText}, true
	case accessfile.GUID:
		return engine.ColumnType{Kind: engine.KindUUID}, true
	case accessfile.Binary:
		return engine.ColumnType{Kind: engine.KindBytes, Length: size}, true
	case accessfile.BigBinary, accessfile.OLE:
		return engine.ColumnType{Kind: engine.KindBytes}, true
	}
	return engine.ColumnType{}, false
}

// dataOf is how the column's values are read through SQL.
func dataOf(t engine.ColumnType) engine.DataColumn {
	out := engine.DataColumn{Type: engine.DataType{Kind: t.Kind, Scale: t.Scale, Fraction: t.Fraction}}
	switch t.Kind {
	case engine.KindNone:
		out.Type.Why = "dbSelect does not know its type"
	case engine.KindFloat:
		out.Type.Bits = t.Bits
		out.Read = func(expr string) string {
			// SQLite's own text of a number stops at its 15th digit. A number that is none is kept as text.
			return "CASE typeof(" + expr + ") WHEN 'real' THEN printf('%!.17g', " + expr + ") ELSE " + expr + " END"
		}
	case engine.KindNumber:
		if t.Digits > 0 {
			out.Order = inOrder
		}
	case engine.KindText:
		out.Order = func(expr string) string { return expr + " COLLATE BINARY" }
	case engine.KindBytes:
		out.Type.Length = t.Length
	}
	return out
}

// inOrder sorts numbers kept as text, each of up to 28 digits and as many of them after the point as the next: by the
// first and the last half of its digits, each of them a whole number of SQLite's.
func inOrder(expr string) string {
	sign := "CASE WHEN " + expr + " LIKE '-%' THEN -1 ELSE 1 END"
	digits := "substr('" + strings.Repeat("0", 32) + "' || replace(ltrim(" + expr + ", '-'), '.', ''), -32)"
	return sign + " * CAST(substr(" + digits + ", 1, 16) AS INTEGER), " + sign + " * CAST(substr(" + digits + ", 17) AS INTEGER)"
}

// Referencing are the relationships that point at a table, those that Access holds rows to.
func (d *DB) Referencing(ctx context.Context, schema, name string) ([]engine.ForeignKey, error) {
	if schema != mainSchema {
		return nil, nil
	}
	var out []engine.ForeignKey
	for _, t := range d.source.tables {
		for _, c := range d.source.constraints(t) {
			if c.GetKind() == dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY && c.GetReferencedTable() == name {
				out = append(out, engine.ForeignKey{Name: c.GetName(), Schema: mainSchema, Table: t.name, Columns: c.GetColumns(), Referenced: c.GetReferencedColumns()})
			}
		}
	}
	slices.SortFunc(out, func(a, b engine.ForeignKey) int { return strings.Compare(a.Table+"\x00"+a.Name, b.Table+"\x00"+b.Name) })
	return out, ctx.Err()
}

func (*DB) DataWriter(context.Context) (engine.DataWriter, error) { return nil, errors.New(onlyRead) }

// typeNamed reads a type as declared writes it.
func typeNamed(name string) (t engine.ColumnType, ok bool) {
	if name == timeAlone {
		return held(accessfile.DateTime, 0, 0, 0, true)
	}
	word, inside, _ := strings.Cut(name, "(")
	var first, second int
	if _, err := fmt.Sscanf(inside, "%d,%d)", &first, &second); err != nil {
		_, _ = fmt.Sscanf(inside, "%d)", &first)
	}
	for kind := range kinds {
		if kind.String() == word {
			return held(kind, first, second, first, false)
		}
	}
	return engine.ColumnType{}, false
}
