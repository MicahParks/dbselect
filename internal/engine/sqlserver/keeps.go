package sqlserver

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

const keepsSQL = `
SELECT name, COALESCE(TYPE_NAME(system_type_id), TYPE_NAME(user_type_id)), max_length, precision, scale
FROM sys.columns WHERE object_id = OBJECT_ID(@p1)`

// keeps are what a table's columns lose of a value that SQL Server takes without a word: decimals, digits of a second,
// a date's time of day, and a time's offset.
func (d *DB) keeps(ctx context.Context, schema, name string) (map[string]sqldb.Column, error) {
	return again(func() (map[string]sqldb.Column, error) { return d.readKeeps(ctx, schema, name) })
}

func (d *DB) readKeeps(ctx context.Context, schema, name string) (map[string]sqldb.Column, error) {
	out := map[string]sqldb.Column{}
	err := d.each(ctx, keepsSQL, []any{quote(schema, name)}, func(rows *sql.Rows) error {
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
