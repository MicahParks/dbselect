package postgres

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"

	"github.com/jackc/pgx/v5"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// keepsSQL is a relation's columns and their types, a domain's by its base type, and which of them are numbers.
const keepsSQL = `
SELECT a.attname, t.typcategory = 'N',
       CASE WHEN t.typtype = 'd' THEN pg_catalog.format_type(t.typbasetype, t.typtypmod) ELSE pg_catalog.format_type(a.atttypid, a.atttypmod) END
FROM pg_catalog.pg_attribute a
JOIN pg_catalog.pg_class c ON c.oid = a.attrelid
JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
JOIN pg_catalog.pg_type t ON t.oid = a.atttypid
WHERE n.nspname = $1 AND c.relname = $2 AND a.attnum > 0 AND NOT a.attisdropped`

// heldColumn is a column by what it keeps of a value.
type heldColumn struct {
	name, declared string
	number         bool
}

func (d *DB) heldColumns(ctx context.Context, schema, name string) (map[string]heldColumn, error) {
	rows, err := d.pool.Query(ctx, keepsSQL, schema, name)
	if err != nil {
		return nil, fmt.Errorf("failed to read the table's columns: %w", err)
	}
	out := map[string]heldColumn{}
	var c heldColumn
	_, err = pgx.ForEachRow(rows, []any{&c.name, &c.number, &c.declared}, func() error {
		out[c.name] = c
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to read the table's columns: %w", err)
	}
	return out, nil
}

// numericScale is a numeric's decimals, below zero where it rounds to tens.
var numericScale = regexp.MustCompile(`^numeric\(\d+,(-?\d+)\)$`)

// loses tells a value of which the column stores less, as PostgreSQL does without a word: cut says so, and why says it of
// a value typed by hand, which is refused. It is empty for a number a float rounds, as it does most. Nil is a column that
// keeps every value whole or refuses it.
func (c heldColumn) loses() func(text string) (cut bool, why string) {
	lost := func(text, what string) (bool, string) {
		return true, fmt.Sprintf("%s has %s than the column's type, %s, keeps", engine.Clip(text), what, c.declared)
	}
	dropped := func(text, what string) (bool, string) {
		return true, fmt.Sprintf("%s has %s, which the column's type, %s, does not keep", engine.Clip(text), what, c.declared)
	}
	if m := numericScale.FindStringSubmatch(c.declared); m != nil {
		scale, _ := strconv.Atoi(m[1])
		return func(text string) (bool, string) {
			if engine.PastScale(text, scale) {
				return lost(text, "more decimals")
			}
			return false, ""
		}
	}
	t := dataColumn(c.declared, false).Type
	switch t.Kind {
	case engine.KindFloat:
		return func(text string) (bool, string) {
			rounded, _ := engine.Float(text, t.Bits)
			return rounded, ""
		}
	case engine.KindDate:
		return func(text string) (bool, string) {
			switch clock := engine.ClockOf(text); {
			case !clock.Midnight():
				return dropped(text, "a time of day")
			case clock.Shifted():
				return dropped(text, "a time zone")
			}
			return false, ""
		}
	case engine.KindTime, engine.KindTimestamp, engine.KindInstant:
		return func(text string) (bool, string) {
			switch clock := engine.ClockOf(text); {
			case len(clock.Fraction) > t.Fraction:
				return lost(text, "more digits of a second")
			case clock.Zone != "" && t.Kind != engine.KindInstant:
				return dropped(text, "a time zone")
			case clock.Before != "" && t.Kind == engine.KindTime && clock != (engine.Clock{Before: text}):
				return dropped(text, "a date")
			}
			return false, ""
		}
	}
	return nil
}

// keepsWhole refuses a typed value that its column would store less of.
func keepsWhole(columns map[string]heldColumn, c engine.Changes) error {
	check := func(values []*dbselectv1.CellChange) error {
		for _, v := range values {
			loses := columns[v.GetColumn()].loses()
			if loses == nil || !v.GetValue().HasText() || v.GetValue().GetIsNull() {
				continue
			}
			if _, why := loses(v.GetValue().GetText()); why != "" {
				return &engine.ValueError{Column: v.GetColumn(), Err: errors.New(why)}
			}
		}
		return nil
	}
	for _, u := range c.Updates {
		if err := check(u.GetChanges()); err != nil {
			return err
		}
	}
	for _, row := range c.Inserts {
		if err := check(row.GetValues()); err != nil {
			return err
		}
	}
	return nil
}
