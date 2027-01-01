package sqlserver

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

const keepsSQL = `
SELECT name, COALESCE(TYPE_NAME(system_type_id), TYPE_NAME(user_type_id)), max_length, precision, scale
FROM sys.columns WHERE object_id = OBJECT_ID(@p1)`

// keeps are what a table's columns lose of a value that SQL Server takes without a word: decimals, digits of a second,
// a date's time of day, and a time's offset.
func (d *DB) keeps(ctx context.Context, schema, name string) (map[string]sqldb.Column, error) {
	out := map[string]sqldb.Column{}
	err := sqldb.Each(ctx, d.db, keepsSQL, []any{quote(schema, name)}, func(rows *sql.Rows) error {
		var column string
		var k keeper
		var length, precision int
		if err := rows.Scan(&column, &k.name, &length, &precision, &k.scale); err != nil {
			return err
		}
		k.declared = typeName(k.name, length, precision, k.scale)
		out[column] = sqldb.Column{Type: k.declared, Keep: k.keep()}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to read the table's columns: %w", err)
	}
	return out, nil
}

// keeper is a type by what it keeps: scale is its decimals, or the digits of its seconds.
type keeper struct {
	name, declared string
	scale          int
}

func (k keeper) keep() sqldb.Keep {
	switch k.name {
	case "decimal", "numeric":
		return k.decimal
	case "money", "smallmoney":
		return k.money
	case "float", "real":
		return k.float
	case "date", "datetime", "smalldatetime", "datetime2", "datetimeoffset", "time":
		return k.moment
	}
	return nil
}

func lost(format string, args ...any) (sqldb.Loss, error) {
	return sqldb.Loss{Cut: true, Why: fmt.Sprintf(format, args...)}, nil
}

func (k keeper) decimal(text string) (sqldb.Loss, error) {
	return k.decimals(text, text, k.scale)
}

// money keeps four decimals. Its text may hold a currency's sign and commas.
func (k keeper) money(text string) (sqldb.Loss, error) {
	return k.decimals(text, strings.Map(func(r rune) rune {
		if strings.ContainsRune("0123456789.+-", r) {
			return r
		}
		return -1
	}, text), 4)
}

func (k keeper) decimals(text, number string, scale int) (sqldb.Loss, error) {
	if engine.PastScale(number, scale) {
		return lost("%s has more decimals than the column's type, %s, keeps", engine.Clip(text), k.declared)
	}
	return sqldb.Loss{}, nil
}

func (k keeper) float(text string) (sqldb.Loss, error) {
	bits := 64
	if k.name == "real" {
		bits = 32
	}
	rounded, _ := engine.Float(strings.TrimSpace(text), bits)
	return sqldb.Loss{Cut: rounded}, nil
}

// moment tells what a type of dates and times leaves out of a text, or rounds.
func (k keeper) moment(text string) (sqldb.Loss, error) {
	leaves := func(what string) (sqldb.Loss, error) {
		return lost("%s has %s, which the column's type, %s, does not keep", engine.Clip(text), what, k.declared)
	}
	c := engine.ClockOf(text)
	digits := k.scale
	switch k.name {
	case "date":
		switch {
		case !c.Midnight():
			return leaves("a time of day")
		case c.Shifted():
			return leaves("an offset")
		}
		return sqldb.Loss{}, nil
	case "time":
		if c.Before != "" {
			return leaves("a date")
		}
	case "smalldatetime":
		if c.Seconds || c.Fraction != "" {
			return lost("%s has seconds, and the column's type, %s, keeps whole minutes", engine.Clip(text), k.declared)
		}
	case "datetime":
		digits = 3
		// It counts in three hundredths of a second, so its last digit is 0, 3, or 7.
		if len(c.Fraction) == digits && !strings.ContainsAny(c.Fraction[2:], "37") {
			return lost("%s is a time that the column's type, %s, rounds to a three hundredth of a second", engine.Clip(text), k.declared)
		}
	}
	if len(c.Fraction) > digits {
		return lost("%s has more digits of a second than the column's type, %s, keeps", engine.Clip(text), k.declared)
	}
	if c.Zone != "" && k.name != "datetimeoffset" {
		return leaves("an offset")
	}
	return sqldb.Loss{}, nil
}

// variantSQL is the type a sql_variant's value has of its own.
const variantSQL = `SELECT CONVERT(NVARCHAR(128), SQL_VARIANT_PROPERTY(%[1]s, 'BaseType')), COALESCE(CONVERT(INT, SQL_VARIANT_PROPERTY(%[1]s, 'Precision')), 0),
       COALESCE(CONVERT(INT, SQL_VARIANT_PROPERTY(%[1]s, 'Scale')), 0) FROM `

// eachOwn is the dialect each update is written in, where it changes a sql_variant: text sent for one is kept as text,
// so it is made the type the value there has. Nil is a table with none changed.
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
		own, casts := map[string]columnType{}, map[string]string{}
		for _, c := range u.GetChanges() {
			column, text := c.GetColumn(), c.GetValue().GetText()
			if types[column].name != "sql_variant" || !c.GetValue().HasText() || c.GetValue().GetIsNull() {
				continue
			}
			base, cast, err := d.variant(ctx, rel, types, key, u.GetKey(), column, text)
			if err != nil {
				return nil, err
			}
			if cast != "" {
				own[column], casts[column] = columnType{name: base}, cast
			}
		}
		if len(casts) == 0 {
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
		out[i].Value = func(column, param string) string {
			if cast, ok := casts[column]; ok {
				return "CONVERT(" + cast + ", " + param + ")"
			}
			return param
		}
	}
	return out, nil
}

// variant is the type of the value column holds in key's row, and as it is written in a cast that keeps all of text. It
// is empty for a text, a NULL, and a row that is gone.
func (d *DB) variant(ctx context.Context, rel string, types map[string]columnType, pk []string, key *dbselectv1.RowKey, column, text string) (base, cast string, err error) {
	filters := make([]*dbselectv1.ColumnFilter, len(pk))
	for i, name := range pk {
		value := key.GetCells()[i].GetText()
		filters[i] = dbselectv1.ColumnFilter_builder{Column: &name, Equals: &value}.Build()
	}
	where, params, err := typedFor(types).Predicate(filters, "")
	if err != nil {
		return "", "", err
	}
	var own sql.NullString
	var precision, scale int
	err = d.db.QueryRowContext(ctx, fmt.Sprintf(variantSQL, quote(column))+rel+where, sqldb.TextArgs(params)...).Scan(&own, &precision, &scale)
	switch {
	case err == sql.ErrNoRows:
		return "", "", nil
	case err != nil:
		return "", "", fmt.Errorf("failed to read the type of the value in %s: %w", column, err)
	}
	k := keeper{name: own.String, scale: scale}
	switch own.String {
	case "", "char", "varchar", "nchar", "nvarchar":
		return "", "", nil
	case "binary", "varbinary":
		return "", "", &engine.ValueError{Column: column, Err: fmt.Errorf("its value is %s, which the grid cannot write in a sql_variant: use the SQL editor", own.String)}
	case "decimal", "numeric":
		// The value's own precision and scale go with it, so those a longer one needs are its.
		if digits, point, ok := engine.NumberParts(strings.TrimSpace(text)); ok {
			whole := max(precision-scale, point)
			k.scale = max(scale, len(digits)-point)
			precision = min(whole+k.scale, 38)
		}
	case "time", "datetime2", "datetimeoffset":
		k.scale = max(scale, min(len(engine.ClockOf(text).Fraction), 7))
	case "float":
		precision = 53
	}
	k.declared = typeName(own.String, 0, precision, k.scale)
	if keep := k.keep(); keep != nil {
		if loss, err := keep(text); err != nil || loss.Why != "" {
			return "", "", &engine.ValueError{Column: column, Err: fmt.Errorf("its value is %s: %s", k.declared, loss.Why)}
		}
	}
	return own.String, k.declared, nil
}
