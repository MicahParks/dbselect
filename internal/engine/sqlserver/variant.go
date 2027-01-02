package sqlserver

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

// A sql_variant keeps the type of each value, and text sent for one is kept as text.
const sqlVariant = "sql_variant"

const (
	// variantChars and variantBytes are the most characters of an nvarchar and the most bytes that a sql_variant holds.
	variantChars = 4000
	variantBytes = 8000
	// ownTypeSQL is the type a sql_variant's value has, and the digits of its fraction.
	ownTypeSQL = `COALESCE(CONVERT(NVARCHAR(128), SQL_VARIANT_PROPERTY(%[1]s, 'BaseType')), ''), COALESCE(CONVERT(INT, SQL_VARIANT_PROPERTY(%[1]s, 'Scale')), 0)`
	// ownSizeSQL is what else a cast to that type names.
	ownSizeSQL = `COALESCE(CONVERT(INT, SQL_VARIANT_PROPERTY(%[1]s, 'Precision')), 0), COALESCE(CONVERT(INT, SQL_VARIANT_PROPERTY(%[1]s, 'MaxLength')), 0),
       COALESCE(CONVERT(NVARCHAR(128), SQL_VARIANT_PROPERTY(%[1]s, 'Collation')), ''),
       COALESCE(CONVERT(INT, COLLATIONPROPERTY(CONVERT(NVARCHAR(128), SQL_VARIANT_PROPERTY(%[1]s, 'Collation')), 'CodePage')), 0)`
)

// variantParam keeps text whole in a sql_variant, which takes no nvarchar(max): the driver sends an empty text as one.
func variantParam(param string) string {
	return fmt.Sprintf("CONVERT(NVARCHAR(%d), %s)", variantChars, param)
}

func sentVariant(text string) (string, error) {
	if n := utf16Length(text); n > variantChars {
		return "", fmt.Errorf("it has %d characters, and a sql_variant holds %d", n, variantChars)
	}
	return text, nil
}

// readRows reads a page of a relation, whose query selects everything, with beside after it, and ends in rest. The values
// of its sql_variant columns are written as their own types' are, which the driver does not tell.
func (d *DB) readRows(ctx context.Context, types map[string]columnType, beside, rest string, args []any) (*dbselectv1.ResultSet, error) {
	var variants []string
	for name, t := range types {
		if t.name == sqlVariant {
			variants = append(variants, name)
		}
	}
	if len(variants) == 0 {
		return d.ReadAll(ctx, d.db, "SELECT *"+beside+rest, args...)
	}
	own := ""
	for _, name := range variants {
		own += ", " + fmt.Sprintf(ownTypeSQL, quote(name))
	}
	result, err := d.ReadTyped(ctx, d.db, func(columns []*dbselectv1.ResultColumn, row []any) {
		first := len(row) - 2*len(variants)
		for n, name := range variants {
			for i, c := range columns[:first] {
				if c.GetName() != name || row[i] == nil {
					continue
				}
				base, _ := row[first+2*n].(string)
				scale, _ := row[first+2*n+1].(int64)
				row[i] = variantShown(row[i], base, int(scale))
			}
		}
	}, "SELECT *"+beside+own+rest, args...)
	if err != nil {
		return nil, err
	}
	shown := len(result.GetColumns()) - 2*len(variants)
	result.SetColumns(result.GetColumns()[:shown])
	for _, row := range result.GetRows() {
		row.SetCells(row.GetCells()[:shown])
	}
	return result, nil
}

// variantShown writes a sql_variant's value as a column of its own type shows it.
func variantShown(v any, base string, scale int) any {
	switch v := v.(type) {
	case []byte:
		switch base {
		case "binary", "varbinary":
			return `\x` + hex.EncodeToString(v)
		case "uniqueidentifier":
			return uuidText(v)
		}
	case float64:
		if base == "real" {
			return floatText(v, 32)
		}
	case time.Time:
		return timeText(v, base, scale)
	}
	return v
}

// eachOwn is the dialect each update is written in, where it changes a sql_variant: the text sent is made the type the
// value there has. Nil is a table with none changed.
func (d *DB) eachOwn(ctx context.Context, schema, name string, key []string, updates []*dbselectv1.RowUpdate) ([]engine.Dialect, error) {
	rel := quote(schema, name)
	types, err := d.columnTypes(ctx, rel)
	if err != nil {
		return nil, err
	}
	var out []engine.Dialect
	for i, u := range updates {
		if engine.CheckKey(key, u.GetKey()) != nil || len(key) != len(u.GetKey().GetCells()) {
			continue
		}
		own, writes := map[string]columnType{}, map[string]func(param string) string{}
		for _, c := range u.GetChanges() {
			column, text := c.GetColumn(), c.GetValue().GetText()
			if types[column].name != sqlVariant || !c.GetValue().HasText() || c.GetValue().GetIsNull() {
				continue
			}
			checked, write, err := d.variant(ctx, rel, types, key, u.GetKey(), column, text)
			if err != nil {
				return nil, err
			}
			if write != nil {
				own[column], writes[column] = columnType{name: checked}, write
			}
		}
		if len(writes) == 0 {
			continue
		}
		if out == nil {
			out = make([]engine.Dialect, len(updates))
			for j := range out {
				out[j] = typedFor(types)
			}
		}
		for column, t := range types {
			if _, ok := own[column]; !ok {
				own[column] = t
			}
		}
		out[i] = typedFor(own)
		whole := out[i].Value
		out[i].Value = func(column, param string) string {
			if write, ok := writes[column]; ok {
				return write(param)
			}
			return whole(column, param)
		}
	}
	return out, nil
}

// variant is how a parameter is written as the type of the value column holds in key's row, in a cast that keeps all of
// text, and the type whose text it is checked as. write is nil where text is kept as an nvarchar: for a NULL, an
// nvarchar, and a row that is gone.
func (d *DB) variant(ctx context.Context, rel string, types map[string]columnType, pk []string, key *dbselectv1.RowKey, column, text string) (checked string, write func(param string) string, err error) {
	filters := make([]*dbselectv1.ColumnFilter, len(pk))
	for i, name := range pk {
		value := key.GetCells()[i].GetText()
		filters[i] = dbselectv1.ColumnFilter_builder{Column: &name, Equals: &value}.Build()
	}
	where, params, err := typedFor(types).Predicate(filters, "")
	if err != nil {
		return "", nil, err
	}
	var k keeper
	var precision, length, codePage int
	var collation string
	query := "SELECT " + fmt.Sprintf(ownTypeSQL+",\n       "+ownSizeSQL, quote(column)) + " FROM " + rel + where
	err = d.row(ctx, query, sqldb.TextArgs(params)...).Scan(&k.name, &k.scale, &precision, &length, &collation, &codePage)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return "", nil, nil
	case err != nil:
		return "", nil, fmt.Errorf("failed to read the type of the value in %s: %w", column, err)
	}
	refuse := func(err error) (string, func(string) string, error) {
		return "", nil, &engine.ValueError{Column: column, Err: err}
	}
	cast := func(declared, style string) func(string) string {
		return func(param string) string { return "CONVERT(" + declared + ", " + param + style + ")" }
	}
	switch k.name {
	case "", "nchar", "nvarchar":
		return "", nil, nil
	case "char", "varchar":
		t := columnType{name: "varchar", codePage: codePage}
		size := t.size(text)
		// Text its code page may not hold is kept whole as an nvarchar.
		if in := within(codePage); size > variantBytes || codePage != utf8Page && (in == nil || in([]byte(text)) != nil) {
			return "", nil, nil
		}
		return k.name, func(param string) string {
			return fmt.Sprintf("CONVERT(%s(%d), %s COLLATE %s)", k.name, max(size, length, 1), param, collation)
		}, nil
	case "binary", "varbinary":
		value, err := hex.DecodeString(strings.TrimPrefix(text, `\x`))
		if err != nil {
			return refuse(fmt.Errorf("its value is %s: %w", k.name, engine.ErrNotHex))
		}
		if len(value) > variantBytes {
			return refuse(fmt.Errorf("it has %d bytes, and a sql_variant holds %d", len(value), variantBytes))
		}
		write := cast(fmt.Sprintf("%s(%d)", k.name, max(len(value), length, 1)), ", 2")
		return "", func(param string) string { return write(`REPLACE(` + param + `, '\x', '')`) }, nil
	case "decimal", "numeric":
		// The value's own precision and scale go with it, so those a longer one needs are its.
		if digits, point, ok := engine.NumberParts(strings.TrimSpace(text)); ok {
			whole := max(precision-k.scale, point)
			k.scale = max(k.scale, len(digits)-point)
			precision = min(whole+k.scale, 38)
		}
	case "time", "datetime2", "datetimeoffset":
		k.scale = max(k.scale, min(len(engine.ClockOf(text).Fraction), 7))
	case "float":
		precision = 53
	}
	k.declared = typeName(k.name, 0, precision, k.scale)
	if keep := k.keep(); keep != nil {
		if loss, err := keep(text); err != nil || loss.Why != "" {
			return refuse(fmt.Errorf("its value is %s: %s", k.declared, loss.Why))
		}
	}
	return k.name, cast(k.declared, ""), nil
}
