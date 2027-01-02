package postgres

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// keepsSQL is a relation's columns and their types, a domain's by its base type, which of them are numbers, and which
// are made of other types.
const keepsSQL = `
SELECT a.attname, t.typcategory = 'N', t.typtype = 'd' OR t.typcategory IN ('A', 'C', 'R'), a.atttypid::text || ' ' || a.atttypmod::text,
       CASE WHEN t.typtype = 'd' THEN pg_catalog.format_type(t.typbasetype, t.typtypmod) ELSE pg_catalog.format_type(a.atttypid, a.atttypmod) END,
       %s
FROM pg_catalog.pg_attribute a
JOIN pg_catalog.pg_class c ON c.oid = a.attrelid
JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
JOIN pg_catalog.pg_type t ON t.oid = a.atttypid
WHERE n.nspname = $1 AND c.relname = $2 AND a.attnum > 0 AND NOT a.attisdropped`

// heldTypesSQL is every type within those of a relation's columns, each with its modifier and the types it holds: a
// domain's base, an array's elements, a composite's fields, a range's bounds, and a multirange's ranges.
const heldTypesSQL = `
WITH RECURSIVE held (id, mod) AS (
  SELECT a.atttypid, a.atttypmod
  FROM pg_catalog.pg_attribute a
  JOIN pg_catalog.pg_class c ON c.oid = a.attrelid
  JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
  WHERE n.nspname = $1 AND c.relname = $2 AND a.attnum > 0 AND NOT a.attisdropped
  UNION
  SELECT p.id, p.mod FROM held h JOIN pg_catalog.pg_type t ON t.oid = h.id CROSS JOIN LATERAL (%[1]s) p (kind, id, mod, place)
)
SELECT h.id::text || ' ' || h.mod::text, pg_catalog.format_type(h.id, h.mod), t.typdelim::text, COALESCE(p.kind, ''), COALESCE(p.parts, '{}'),
       %[2]s
FROM held h
JOIN pg_catalog.pg_type t ON t.oid = h.id
LEFT JOIN LATERAL (
  SELECT pg_catalog.min(p.kind), pg_catalog.array_agg(p.id::text || ' ' || p.mod::text ORDER BY p.place) FROM (%[1]s) p (kind, id, mod, place)
) p (kind, parts) ON true`

// comparedSQL is engine.Compared of the type t: the schema of its operators, for one that is not PostgreSQL's own and
// that none of PostgreSQL's operators takes, its name, and the function that compares it where a cast its owner made is
// taken without a word, by which = would compare it as a text. Then whether a cast to text of their own runs a function.
const comparedSQL = operatorsSQL + `,
       CASE WHEN t.typarray = 0 AND NOT ` + castSQL + ` THEN '' ELSE (SELECT pg_catalog.format('%I.%I', n.nspname, t.typname) FROM pg_catalog.pg_namespace n WHERE n.oid = t.typnamespace) END,
       CASE WHEN NOT ` + castSQL + ` THEN ''
         WHEN t.typtype = 'e' THEN 'enum_eq' WHEN t.typtype = 'c' THEN 'record_eq' WHEN t.typtype = 'r' THEN 'range_eq' WHEN t.typtype = 'm' THEN 'multirange_eq'
         WHEN t.typcategory = 'A' THEN 'array_eq' ELSE '' END,
       EXISTS (SELECT FROM pg_catalog.pg_cast x WHERE x.castsource = t.oid AND x.castfunc >= 16384 AND x.casttarget = 'pg_catalog.text'::regtype)`

const castSQL = `(t.oid >= 16384 AND EXISTS (SELECT FROM pg_catalog.pg_cast x WHERE x.castsource = t.oid AND x.castcontext = 'i' AND x.oid >= 16384))`

// operatorsSQL is the schema of the type t's operators, empty for PostgreSQL's own: that of its default operator class,
// which a superuser makes, else of the operator its own owner made.
const operatorsSQL = `CASE WHEN t.typtype <> 'b' OR t.typcategory = 'A' OR t.typnamespace = 'pg_catalog'::regnamespace THEN '' ELSE COALESCE(
         (SELECT n.nspname FROM pg_catalog.pg_opclass c
          JOIN pg_catalog.pg_am m ON m.oid = c.opcmethod
          JOIN pg_catalog.pg_amop a ON a.amopfamily = c.opcfamily AND a.amoplefttype = c.opcintype AND a.amoprighttype = c.opcintype
          JOIN pg_catalog.pg_operator o ON o.oid = a.amopopr
          JOIN pg_catalog.pg_namespace n ON n.oid = o.oprnamespace
          WHERE c.opcintype = t.oid AND c.opcdefault AND (m.amname = 'btree' AND a.amopstrategy = 3 OR m.amname = 'hash' AND a.amopstrategy = 1)
          ORDER BY m.amname LIMIT 1),
         (SELECT n.nspname FROM pg_catalog.pg_operator o JOIN pg_catalog.pg_namespace n ON n.oid = o.oprnamespace
          WHERE o.oprname = '=' AND o.oprleft = t.oid AND o.oprright = t.oid AND o.oprowner = t.typowner
          ORDER BY o.oprnamespace <> t.typnamespace LIMIT 1), '') END`

// compared is comparedSQL, which CockroachDB needs none of.
func (d *DB) compared() string {
	if d.cockroach {
		return "'', '', '', false"
	}
	return comparedSQL
}

// The types within the type t of modifier h.mod. An int2vector is no array by its text.
const (
	heldPartsSQL = `
  SELECT 'domain', t.typbasetype, CASE WHEN t.typtypmod >= 0 THEN t.typtypmod ELSE h.mod END, 1 WHERE t.typtype = 'd'
  UNION ALL SELECT 'array', t.typelem, h.mod, 1 WHERE t.typtype <> 'd' AND t.typcategory = 'A' AND t.typelem <> 0 AND t.typname NOT IN ('int2vector', 'oidvector')
  UNION ALL SELECT 'record', a.atttypid, a.atttypmod, a.attnum FROM pg_catalog.pg_attribute a
    WHERE t.typtype = 'c' AND a.attrelid = t.typrelid AND a.attnum > 0 AND NOT a.attisdropped`
	heldRangesSQL = `
  UNION ALL SELECT 'range', r.rngsubtype, -1, 1 FROM pg_catalog.pg_range r WHERE r.rngtypid = t.oid
  UNION ALL SELECT 'ranges', r.rngtypid, -1, 1 FROM pg_catalog.pg_range r WHERE r.rngmultitypid = t.oid`
)

// heldColumn is a column by what it keeps of a value.
type heldColumn struct {
	name   string
	number bool
	held   *heldType
}

// heldType is a type by its parts, whose values stand in its own's text.
type heldType struct {
	declared  string
	kind      string
	delimiter byte
	parts     []*heldType
	// within is a type that another holds.
	within bool
	// by is what its values are compared by.
	by engine.Compared
	// cast is a type whose owner made a function that casts it to text.
	cast bool
	// money is how zero is written, for the type money.
	money string
}

// heldDepth is past any type's own.
const heldDepth = 32

func (d *DB) heldColumns(ctx context.Context, schema, name string) (map[string]heldColumn, error) {
	failed := func(err error) (map[string]heldColumn, error) {
		return nil, fmt.Errorf("failed to read the table's columns: %w", err)
	}
	rows, err := d.pool.Query(ctx, fmt.Sprintf(keepsSQL, d.compared()), schema, name)
	if err != nil {
		return failed(err)
	}
	out, ids := map[string]heldColumn{}, map[string]string{}
	deep, money := false, false
	var c heldColumn
	var holds bool
	var id, declared string
	var by engine.Compared
	var cast bool
	_, err = pgx.ForEachRow(rows, []any{&c.name, &c.number, &holds, &id, &declared, &by.Schema, &by.Type, &by.Equal, &cast}, func() error {
		c.held = &heldType{declared: declared, by: by, cast: cast}
		out[c.name] = c
		deep, money = deep || holds, money || declared == "money"
		if holds {
			ids[c.name] = id
		}
		return nil
	})
	if err != nil {
		return failed(err)
	}
	if deep {
		types, err := d.heldTypes(ctx, schema, name)
		if err != nil {
			return failed(err)
		}
		for column, id := range ids {
			c := out[column]
			c.held = heldTree(types, id, 0)
			out[column] = c
			money = money || c.held.has("money")
		}
	}
	if money {
		var zero string
		if err := d.pool.QueryRow(ctx, "SELECT (0::numeric::money)::text").Scan(&zero); err != nil {
			return failed(err)
		}
		for _, c := range out {
			c.held.spend(zero)
		}
	}
	return out, nil
}

type heldRow struct {
	declared, delimiter, kind string
	parts                     []string
	by                        engine.Compared
	cast                      bool
}

func (d *DB) heldTypes(ctx context.Context, schema, name string) (map[string]heldRow, error) {
	within := heldPartsSQL
	if !d.cockroach {
		within += heldRangesSQL
	}
	rows, err := d.pool.Query(ctx, fmt.Sprintf(heldTypesSQL, within, d.compared()), schema, name)
	if err != nil {
		return nil, err
	}
	out := map[string]heldRow{}
	var id string
	var r heldRow
	_, err = pgx.ForEachRow(rows, []any{&id, &r.declared, &r.delimiter, &r.kind, &r.parts, &r.by.Schema, &r.by.Type, &r.by.Equal, &r.cast}, func() error {
		out[id] = r
		r.parts = nil
		return nil
	})
	return out, err
}

func heldTree(types map[string]heldRow, id string, depth int) *heldType {
	r := types[id]
	if r.kind == "domain" && depth < heldDepth {
		base := heldTree(types, r.parts[0], depth+1)
		base.within = depth > 0
		return base
	}
	t := &heldType{declared: r.declared, kind: r.kind, within: depth > 0, by: r.by, cast: r.cast}
	if r.delimiter != "" {
		t.delimiter = r.delimiter[0]
	}
	if depth == heldDepth {
		t.kind = ""
		return t
	}
	for _, part := range r.parts {
		t.parts = append(t.parts, heldTree(types, part, depth+1))
	}
	if t.kind == "array" {
		// An array's own delimiter is its elements', a semicolon between boxes.
		t.delimiter = ','
		if e := types[r.parts[0]]; e.delimiter != "" {
			t.delimiter = e.delimiter[0]
		}
	}
	return t
}

func (t *heldType) has(declared string) bool {
	found := t.kind == "" && t.declared == declared
	for _, part := range t.parts {
		found = found || part.has(declared)
	}
	return found
}

func (t *heldType) spend(zero string) {
	t.money = zero
	for _, part := range t.parts {
		part.spend(zero)
	}
}

// loss is what a type stores less of: why says it of a value typed by hand, which is refused. It is empty for a number a
// float rounds, as it does most.
type loss struct {
	cut bool
	why string
	// spans are intervals in the value whose type's fields the server alone can tell of.
	spans []span
}

type span struct{ text, declared string }

func (l *loss) add(other loss) {
	l.cut = l.cut || other.cut
	if l.why == "" {
		l.why = other.why
	}
	l.spans = append(l.spans, other.spans...)
}

var (
	// numericScale is a numeric's decimals, below zero where it rounds to tens.
	numericScale = regexp.MustCompile(`^numeric\(\d+,(-?\d+)\)$`)
	varyingSize  = regexp.MustCompile(`^character varying\((\d+)\)$`)
	zonedTime    = regexp.MustCompile(`^time(?:\((\d)\))? with time zone$`)
	// spanDigits are an interval's seconds with more digits than it ever keeps.
	spanDigits = regexp.MustCompile(`(?i)[:\s@+YMWDTH-]\d*[.,]\d{6}(\d+)\s*(?:s|secs?|seconds?)?(?:\s+ago)?\s*$|^\d*[.,]\d{6}(\d+)\s*(?:s|secs?|seconds?)?\s*$`)
	octalChar  = regexp.MustCompile(`^\\[0-3][0-7]{2}$`)
)

// loses tells a value of which the type stores less, as PostgreSQL does without a word. Nil is a type that keeps every
// value whole or refuses it.
func (t *heldType) loses() func(text string) loss {
	if t == nil {
		return nil
	}
	if t.kind != "" {
		return t.partsLose()
	}
	whose := "the column's type, " + t.declared + ","
	if t.within {
		whose = "its type in the column, " + t.declared + ","
	}
	lost := func(text, what string) loss {
		return loss{cut: true, why: fmt.Sprintf("%s has %s than %s keeps", engine.Clip(text), what, whose)}
	}
	dropped := func(text, what string) loss {
		return loss{cut: true, why: fmt.Sprintf("%s has %s, which %s does not keep", engine.Clip(text), what, whose)}
	}
	if m := numericScale.FindStringSubmatch(t.declared); m != nil {
		scale, _ := strconv.Atoi(m[1])
		return func(text string) loss {
			if engine.PastScale(text, scale) {
				return lost(text, "more decimals")
			}
			return loss{}
		}
	}
	if m := varyingSize.FindStringSubmatch(t.declared); m != nil {
		most, _ := strconv.Atoi(m[1])
		return func(text string) loss {
			// Other characters past the length are refused by the server.
			if len(text) > most && utf8.RuneCountInString(text) > most && utf8.RuneCountInString(strings.TrimRight(text, " ")) <= most {
				return lost("the text", "more spaces at its end")
			}
			return loss{}
		}
	}
	if m := zonedTime.FindStringSubmatch(t.declared); m != nil {
		most := 6
		if m[1] != "" {
			most, _ = strconv.Atoi(m[1])
		}
		return func(text string) loss {
			switch clock := engine.ClockOf(text); {
			case len(clock.Fraction) > most:
				return lost(text, "more digits of a second")
			case clock.Before != "" && clock != (engine.Clock{Before: text}):
				return dropped(text, "a date")
			}
			return loss{}
		}
	}
	switch {
	case t.declared == "name":
		return func(text string) loss {
			if len(text) > nameBytes {
				return lost(text, "more bytes")
			}
			return loss{}
		}
	case t.declared == `"char"`:
		return func(text string) loss {
			if len(text) > 1 && !octalChar.MatchString(text) {
				return lost(text, "more bytes")
			}
			return loss{}
		}
	case t.declared == "money":
		return func(text string) loss {
			if moneyPast(text, t.money) {
				return lost(text, "more decimals")
			}
			return loss{}
		}
	case t.declared == "jsonb":
		return func(text string) loss {
			if engine.NameTwice([]byte(text)) {
				return loss{cut: true, why: "an object holds a name twice, of which " + whose + " keeps the last alone"}
			}
			return loss{}
		}
	case strings.HasPrefix(t.declared, "interval"):
		return func(text string) loss {
			if m := spanDigits.FindStringSubmatch(text); m != nil && strings.Trim(m[1]+m[2], "0") != "" {
				return lost(text, "more digits of a second")
			}
			if t.declared == "interval" {
				return loss{}
			}
			return loss{spans: []span{{text, t.declared}}}
		}
	}
	kept := dataColumn(t.declared, false).Type
	switch kept.Kind {
	case engine.KindFloat:
		return func(text string) loss {
			rounded, _ := engine.Float(text, kept.Bits)
			return loss{cut: rounded}
		}
	case engine.KindDate:
		return func(text string) loss {
			switch clock := engine.ClockOf(text); {
			case !clock.Midnight():
				return dropped(text, "a time of day")
			case clock.Shifted():
				return dropped(text, "a time zone")
			}
			return loss{}
		}
	case engine.KindTime, engine.KindTimestamp, engine.KindInstant:
		return func(text string) loss {
			switch clock := engine.ClockOf(text); {
			case len(clock.Fraction) > kept.Fraction:
				return lost(text, "more digits of a second")
			case clock.Zone != "" && kept.Kind != engine.KindInstant:
				return dropped(text, "a time zone")
			case clock.Before != "" && kept.Kind == engine.KindTime && clock != (engine.Clock{Before: text}):
				return dropped(text, "a date")
			}
			return loss{}
		}
	}
	return nil
}

// partsLose is loses of a type whose values hold others'.
func (t *heldType) partsLose() func(text string) loss {
	lose, any := make([]func(string) loss, len(t.parts)), false
	for i, part := range t.parts {
		lose[i] = part.loses()
		any = any || lose[i] != nil
	}
	if !any {
		return nil
	}
	return func(text string) loss {
		var out loss
		for i, part := range t.partsOf(text) {
			if part == nil {
				continue
			}
			if t.kind != "record" {
				i = 0
			}
			if i < len(lose) && lose[i] != nil {
				out.add(lose[i](*part))
			}
		}
		return out
	}
}

// refuse is why the column would keep less of a value read from another one, where dataSession wrote it. Nil is a column
// that keeps every value whole.
func (c heldColumn) refuse() func(value []byte) error {
	loses := c.held.loses()
	if loses == nil {
		return nil
	}
	return func(value []byte) error {
		lost := loses(string(value))
		for _, s := range lost.spans {
			_, fraction, _ := strings.Cut(s.text, ".")
			if m := modifier.FindStringSubmatch(s.declared); m != nil && lost.why == "" && strconv.Itoa(len(fraction)) > m[1] {
				lost.why = fmt.Sprintf("%s has more digits of a second than the type %s keeps", engine.Clip(s.text), s.declared)
			}
		}
		if lost.why == "" {
			return nil
		}
		return errors.New(lost.why)
	}
}

// spanPast reports the first of spans of which its type's fields keep less.
func (d *DB) spanPast(ctx context.Context, spans []span) (string, error) {
	for _, s := range spans {
		var kept bool
		if err := d.pool.QueryRow(ctx, "SELECT $1::text::interval::"+s.declared+" = $1::text::interval", s.text).Scan(&kept); err != nil {
			return "", err
		}
		if !kept {
			return fmt.Sprintf("%s has more than the type %s keeps", engine.Clip(s.text), s.declared), nil
		}
	}
	return "", nil
}

// keepsWhole refuses a typed value that its column would store less of.
func (d *DB) keepsWhole(ctx context.Context, columns map[string]heldColumn, c engine.Changes) error {
	check := func(values []*dbselectv1.CellChange) error {
		for _, v := range values {
			loses := columns[v.GetColumn()].held.loses()
			if loses == nil || !v.GetValue().HasText() || v.GetValue().GetIsNull() {
				continue
			}
			lost := loses(v.GetValue().GetText())
			if lost.why == "" && len(lost.spans) > 0 {
				var refused *pgconn.PgError
				var err error
				// Text that is no interval is the change's own to be refused for.
				if lost.why, err = d.spanPast(ctx, lost.spans); err != nil && !errors.As(err, &refused) {
					return err
				}
			}
			if lost.why != "" {
				return &engine.ValueError{Column: v.GetColumn(), Err: errors.New(lost.why)}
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
