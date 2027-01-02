package postgres

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"golang.org/x/text/encoding/charmap"

	"github.com/MicahParks/dbselect/internal/crash"
	"github.com/MicahParks/dbselect/internal/engine"
)

var _ engine.Converter = (*PostgreSQL)(nil)

// aliases are the names PostgreSQL takes for a type beside the one its catalog says.
var aliases = map[string]string{
	"int": "integer", "int4": "integer", "int2": "smallint", "int8": "bigint", "float4": "real", "float8": "double precision",
	"float": "double precision", "bool": "boolean", "varchar": "character varying", "char varying": "character varying",
	"char": "character", "bpchar": "character", "decimal": "numeric", "dec": "numeric", "varbit": "bit varying",
	"timestamp": "timestamp without time zone", "timestamptz": "timestamp with time zone",
	"time": "time without time zone", "timetz": "time with time zone",
}

const (
	// longestVarchar is the most characters a varchar's length may name, and nameBytes the longest name.
	longestVarchar = 10485760
	nameBytes      = 63
	mostDigits     = 1000
	special        = "postgresql"
)

// canonical is a type as the catalog says it: its name, then its length or precision where the catalog has it.
func canonical(declared string) (name, full string) {
	inside := ""
	if m := modifier.FindString(declared); m != "" {
		inside = strings.ReplaceAll(m, " ", "")
	}
	name = strings.Join(strings.Fields(strings.ToLower(modifier.ReplaceAllString(declared, " "))), " ")
	array := ""
	if at := strings.IndexByte(name, '['); at >= 0 {
		name, array = strings.TrimSpace(name[:at]), name[at:]
	}
	if known, ok := aliases[name]; ok {
		name = known
	}
	if array != "" {
		return name + array, name + inside + array
	}
	if first, rest, ok := strings.Cut(name, " "); ok && inside != "" && (first == "timestamp" || first == "time") {
		return name, first + inside + " " + rest
	}
	return name, name + inside
}

func (d *PostgreSQL) ColumnType(declared string) (engine.ColumnType, engine.DataColumn, bool) {
	name, full := canonical(declared)
	if name == "" {
		return engine.ColumnType{}, engine.DataColumn{}, false
	}
	column := dataColumn(full, false)
	column.Declared = full
	length := 0
	if m := modifier.FindStringSubmatch(full); m != nil {
		first, _, _ := strings.Cut(m[1], ",")
		length, _ = strconv.Atoi(first)
	}
	t := engine.ColumnType{Kind: column.Type.Kind, Scale: column.Type.Scale, Fraction: column.Type.Fraction}
	switch name {
	case "smallint":
		t.Bits = 16
	case "integer":
		t.Bits = 32
	case "bigint":
		t.Bits = 64
	case "oid":
		t.Bits, t.Unsigned = 32, true
	case "numeric":
		t.Digits, t.NaN, t.Infinite = length, true, length == 0
	case "real":
		t.Bits, t.NaN, t.Infinite = 32, true, true
	case "double precision":
		t.Bits, t.NaN, t.Infinite = 64, true, true
	case "character varying":
		t.Length = length
	case "character":
		t.Length, t.Fixed = max(length, 1), true
	case "name":
		t.Length, t.Unit = nameBytes, engine.UnitBytes
	case `"char"`:
		t.Length, t.Unit = 1, engine.UnitBytes
	case "jsonb":
		t.NoZero, t.OneName = true, true
	case "date", "timestamp without time zone", "timestamp with time zone":
		t.Special = special
	case "time without time zone":
		t.First, t.Last = "00:00:00", "24:00:00"
	}
	if t.Kind == engine.KindText {
		t.NoZero, t.Narrow = true, true
	}
	return t, column, true
}

func (d *PostgreSQL) Carry(c engine.DataColumn) (engine.ColumnType, engine.DataColumn, string, bool) {
	if c.Type.Kind != engine.KindOwn {
		return engine.ColumnType{}, c, "", false
	}
	if c.Type.Own == "money" {
		c.Type = engine.DataType{Kind: engine.KindNumber, Scale: 2}
		c.Read = func(expr string) string { return expr + "::numeric" }
		c.Order = nil
		return engine.ColumnType{Kind: engine.KindNumber, Digits: 19, Scale: 2}, c, "a number", true
	}
	c.Type = engine.DataType{Kind: engine.KindText}
	return engine.ColumnType{Kind: engine.KindText}, c, "the text PostgreSQL writes for it", true
}

// foldedSQL are a schema's columns of citext, or of a collation that takes two texts for one.
const foldedSQL = `
SELECT c.relname, a.attname
FROM pg_catalog.pg_attribute a
JOIN pg_catalog.pg_class c ON c.oid = a.attrelid
JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
JOIN pg_catalog.pg_type t ON t.oid = a.atttypid
LEFT JOIN pg_catalog.pg_collation o ON o.oid = a.attcollation
WHERE n.nspname = $1 AND a.attnum > 0 AND NOT a.attisdropped AND (t.typname = 'citext' OR NOT o.collisdeterministic)`

func (d *PostgreSQL) Folded(ctx context.Context, schema string) (map[[2]string]bool, error) {
	out := map[[2]string]bool{}
	err := each(ctx, d.pool, foldedSQL, []any{schema}, func(row pgx.CollectableRow) error {
		var at [2]string
		err := row.Scan(&at[0], &at[1])
		out[at] = true
		return err
	})
	return out, err
}

// charsets are the encodings of a database that holds fewer characters than UTF-8 does.
var charsets = map[string]*charmap.Charmap{
	"LATIN1": charmap.ISO8859_1, "LATIN2": charmap.ISO8859_2, "LATIN3": charmap.ISO8859_3, "LATIN4": charmap.ISO8859_4,
	"LATIN5": charmap.ISO8859_9, "LATIN6": charmap.ISO8859_10, "LATIN7": charmap.ISO8859_13, "LATIN8": charmap.ISO8859_14,
	"LATIN9": charmap.ISO8859_15, "LATIN10": charmap.ISO8859_16, "ISO_8859_5": charmap.ISO8859_5, "ISO_8859_6": charmap.ISO8859_6,
	"ISO_8859_7": charmap.ISO8859_7, "ISO_8859_8": charmap.ISO8859_8, "KOI8R": charmap.KOI8R, "KOI8U": charmap.KOI8U,
	"WIN866": charmap.CodePage866, "WIN874": charmap.Windows874, "WIN1250": charmap.Windows1250, "WIN1251": charmap.Windows1251,
	"WIN1252": charmap.Windows1252, "WIN1253": charmap.Windows1253, "WIN1254": charmap.Windows1254, "WIN1255": charmap.Windows1255,
	"WIN1256": charmap.Windows1256, "WIN1257": charmap.Windows1257, "WIN1258": charmap.Windows1258,
}

const (
	convertSQL = `SELECT pg_catalog.getdatabaseencoding()`
	takenSQL   = `
SELECT c.relname, c.relkind IN ('r', 'p', 'v', 'm', 'f')
FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
WHERE n.nspname = $1`
)

func (d *PostgreSQL) Convert(ctx context.Context, schema string) (*engine.ConvertTarget, error) {
	var encoding string
	if err := d.pool.QueryRow(ctx, convertSQL).Scan(&encoding); err != nil {
		return nil, fmt.Errorf("failed to read the database's encoding: %w", err)
	}
	out := &engine.ConvertTarget{
		Fold: engine.FoldLower, TablesByCase: true, ColumnsByCase: true, NameLength: nameBytes, NameBytes: true,
		Type: typeFor, KeepsCase: true,
		Collate:  func(engine.ColumnType, bool, bool) string { return "" },
		Identity: "GENERATED BY DEFAULT AS IDENTITY",
		Numbers:  func(t engine.ColumnType) bool { return t.Kind == engine.KindNumber && t.Bits >= 16 && !t.Unsigned },
		Unindexed: func(t engine.ColumnType) string {
			if t.Kind == engine.KindJSON && !t.NoZero {
				return "PostgreSQL orders no json"
			}
			return ""
		},
		Actions: []string{"NO ACTION", "RESTRICT", "CASCADE", "SET NULL", "SET DEFAULT"},
		Known: func(ctx context.Context, declared string) (bool, error) {
			_, full := canonical(declared)
			var known bool
			err := d.pool.QueryRow(ctx, "SELECT pg_catalog.to_regtype($1) IS NOT NULL", modifier.ReplaceAllString(full, "")).Scan(&known)
			return known, err
		},
		Expressions: engine.ConvertExpressions{
			Now: "CURRENT_TIMESTAMP", UTC: "(CURRENT_TIMESTAMP AT TIME ZONE 'UTC')", Today: "CURRENT_DATE", UUID: "pg_catalog.gen_random_uuid()",
			True: "true", False: "false", Length: "pg_catalog.char_length(%s)", Concat: "||", Spelled: dialect,
			Text:  engine.Literal,
			Bytes: func(value []byte) string { return `'\x` + hex.EncodeToString(value) + "'" },
		},
	}
	if page := charsets[encoding]; page != nil {
		out.Holds = func(r rune) bool {
			_, ok := page.EncodeRune(r)
			return ok
		}
	}
	err := each(ctx, d.pool, takenSQL, []any{schema}, func(row pgx.CollectableRow) error {
		var name string
		var table bool
		if err := row.Scan(&name, &table); err != nil {
			return err
		}
		out.Taken = append(out.Taken, name)
		if table {
			out.Tables = append(out.Tables, name)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list the schema's names: %w", err)
	}
	return out, nil
}

func typeFor(t engine.ColumnType, _ bool) string {
	fraction := func(name string) string {
		switch {
		case t.Fraction == engine.FractionDatetime:
			return name + "(3)"
		case t.Fraction == engine.FractionMinute:
			return name + "(0)"
		case t.Fraction >= 6:
			return name
		}
		return name + "(" + strconv.Itoa(t.Fraction) + ")"
	}
	switch t.Kind {
	case engine.KindNumber:
		bits := t.Bits
		if t.Unsigned && bits > 0 {
			bits++
		}
		switch {
		case bits == 0 && (t.Digits == 0 || t.Digits > mostDigits || t.Scale == engine.AnyScale):
			return "numeric"
		case bits == 0:
			return "numeric(" + strconv.Itoa(max(t.Digits, t.Scale)) + "," + strconv.Itoa(max(t.Scale, 0)) + ")"
		case bits <= 16:
			return "smallint"
		case bits <= 32:
			return "integer"
		case bits <= 64:
			return "bigint"
		}
		return "numeric(20,0)"
	case engine.KindFloat:
		if t.Bits == 32 {
			return "real"
		}
		return "double precision"
	case engine.KindBool:
		return "boolean"
	case engine.KindBytes:
		return "bytea"
	case engine.KindDate:
		return "date"
	case engine.KindTime:
		return fraction("time")
	case engine.KindTimestamp:
		return fraction("timestamp")
	case engine.KindInstant:
		return fraction("timestamptz")
	case engine.KindUUID:
		return "uuid"
	case engine.KindJSON:
		return "jsonb"
	}
	switch {
	case t.Length == 0 || t.Length > longestVarchar:
		return "text"
	case t.Fixed:
		return "char(" + strconv.Itoa(t.Length) + ")"
	}
	return "varchar(" + strconv.Itoa(t.Length) + ")"
}

// remainsSQL are what a schema holds beyond its tables, none of them an extension's: those of a kind the server
// writes as text by it.
const remainsSQL = `
SELECT CASE c.relkind WHEN 'v' THEN 'view' WHEN 'm' THEN 'materialized view' ELSE 'foreign table' END, c.relname, '',
       CASE WHEN c.relkind = 'f' THEN '' ELSE pg_catalog.pg_get_viewdef(c.oid, true) END
FROM pg_catalog.pg_class c
WHERE c.relnamespace = (SELECT oid FROM pg_catalog.pg_namespace WHERE nspname = $1) AND c.relkind IN ('v', 'm', 'f')
  AND NOT EXISTS (SELECT 1 FROM pg_catalog.pg_depend d WHERE d.objid = c.oid AND d.deptype = 'e')
UNION ALL
SELECT CASE p.prokind WHEN 'p' THEN 'procedure' WHEN 'a' THEN 'aggregate' ELSE 'function' END,
       p.proname || '(' || pg_catalog.pg_get_function_identity_arguments(p.oid) || ')', '',
       CASE WHEN p.prokind = 'a' THEN '' ELSE pg_catalog.pg_get_functiondef(p.oid) END
FROM pg_catalog.pg_proc p
WHERE p.pronamespace = (SELECT oid FROM pg_catalog.pg_namespace WHERE nspname = $1)
  AND NOT EXISTS (SELECT 1 FROM pg_catalog.pg_depend d WHERE d.objid = p.oid AND d.deptype = 'e')
UNION ALL
SELECT 'trigger', t.tgname, c.relname, pg_catalog.pg_get_triggerdef(t.oid, true)
FROM pg_catalog.pg_trigger t JOIN pg_catalog.pg_class c ON c.oid = t.tgrelid
WHERE c.relnamespace = (SELECT oid FROM pg_catalog.pg_namespace WHERE nspname = $1) AND NOT t.tgisinternal
UNION ALL
SELECT 'rule', r.rulename, c.relname, pg_catalog.pg_get_ruledef(r.oid, true)
FROM pg_catalog.pg_rewrite r JOIN pg_catalog.pg_class c ON c.oid = r.ev_class
WHERE c.relnamespace = (SELECT oid FROM pg_catalog.pg_namespace WHERE nspname = $1) AND r.rulename <> '_RETURN'
UNION ALL
SELECT 'row security policy', p.polname, c.relname, COALESCE(pg_catalog.pg_get_expr(p.polqual, p.polrelid), pg_catalog.pg_get_expr(p.polwithcheck, p.polrelid), '')
FROM pg_catalog.pg_policy p JOIN pg_catalog.pg_class c ON c.oid = p.polrelid
WHERE c.relnamespace = (SELECT oid FROM pg_catalog.pg_namespace WHERE nspname = $1)
UNION ALL
SELECT 'sequence', c.relname, '', ''
FROM pg_catalog.pg_class c
WHERE c.relnamespace = (SELECT oid FROM pg_catalog.pg_namespace WHERE nspname = $1) AND c.relkind = 'S'
  AND NOT EXISTS (SELECT 1 FROM pg_catalog.pg_depend d WHERE d.objid = c.oid AND d.deptype IN ('a', 'i', 'e'))
ORDER BY 1, 3, 2`

func (d *PostgreSQL) Remains(ctx context.Context, schema string) ([]engine.Remainder, error) {
	var out []engine.Remainder
	err := each(ctx, d.pool, remainsSQL, []any{schema}, func(row pgx.CollectableRow) error {
		var r engine.Remainder
		err := row.Scan(&r.Kind, &r.Name, &r.Table, &r.Source)
		out = append(out, r)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list what the schema holds beside its tables: %w", err)
	}
	return out, nil
}

// bulkLoad is one COPY in a transaction, whose rows go to the server as they come.
type bulkLoad struct {
	c     *dataConn
	rows  chan []byte
	free  chan []byte
	ended chan struct{}
	stop  context.CancelFunc
	err   error
	bytes []bool
	open  bool
}

// copyChunk is how much of a COPY goes in one message, about.
const copyChunk = 64 << 10

// BulkLoad is a COPY, which the table's triggers and foreign keys see as they do an insert.
func (d *PostgreSQL) BulkLoad(ctx context.Context, schema, name string, columns []engine.DataColumn) (engine.BulkLoad, error) {
	c, err := d.dataConn(ctx, "BEGIN ISOLATION LEVEL READ COMMITTED", dataSession)
	if err != nil {
		return nil, err
	}
	return c.copyInto(ctx, schema, name, columns), nil
}

func (c *dataConn) copyInto(ctx context.Context, schema, name string, columns []engine.DataColumn) *bulkLoad {
	names := make([]string, len(columns))
	l := &bulkLoad{c: c, rows: make(chan []byte, 4), free: make(chan []byte, 5), ended: make(chan struct{}), bytes: make([]bool, len(columns)), open: true}
	for i, column := range columns {
		names[i], l.bytes[i] = ident(column.Name), column.Type.Kind == engine.KindBytes
	}
	copying, stop := context.WithCancel(ctx)
	l.stop = stop
	sql := "COPY " + ident(schema, name) + " (" + strings.Join(names, ", ") + ") FROM STDIN"
	crash.Go(func() {
		defer close(l.ended)
		defer crash.Reported(&l.err)
		_, l.err = c.conn.PgConn().CopyFrom(copying, &chunks{of: l}, sql)
	})
	return l
}

// chunks reads a load's rows as one stream.
type chunks struct {
	of        *bulkLoad
	now, rest []byte
}

func (r *chunks) Read(p []byte) (int, error) {
	for len(r.rest) == 0 {
		if r.now != nil {
			select {
			case r.of.free <- r.now[:0]:
			default:
			}
			r.now = nil
		}
		next, ok := <-r.of.rows
		if !ok {
			return 0, io.EOF
		}
		r.now, r.rest = next, next
	}
	n := copy(p, r.rest)
	r.rest = r.rest[n:]
	return n, nil
}

func (l *bulkLoad) Load(ctx context.Context, rows [][][]byte) error {
	buf := l.take()
	for _, row := range rows {
		for i, v := range row {
			if i > 0 {
				buf = append(buf, '\t')
			}
			switch {
			case v == nil:
				buf = append(buf, '\\', 'N')
			case l.bytes[i]:
				buf = append(buf, '\\', '\\', 'x')
				buf = hex.AppendEncode(buf, v)
			default:
				buf = appendCopyText(buf, v)
			}
		}
		if buf = append(buf, '\n'); len(buf) >= copyChunk {
			if err := l.send(ctx, buf); err != nil {
				return err
			}
			buf = l.take()
		}
	}
	return l.send(ctx, buf)
}

func (l *bulkLoad) take() []byte {
	select {
	case buf := <-l.free:
		return buf
	default:
		return make([]byte, 0, copyChunk+copyChunk/4)
	}
}

func (l *bulkLoad) send(ctx context.Context, buf []byte) error {
	select {
	case l.rows <- buf:
		return nil
	case <-l.ended:
		if l.err == nil {
			return errors.New("PostgreSQL ended the copy before its last row")
		}
		return l.err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// appendCopyText writes a value as COPY's text format reads one.
func appendCopyText(out, v []byte) []byte {
	for {
		at := slices.IndexFunc(v, func(c byte) bool { return c == '\\' || c == '\t' || c == '\n' || c == '\r' })
		if at < 0 {
			return append(out, v...)
		}
		out = append(append(out, v[:at]...), '\\')
		switch v[at] {
		case '\t':
			out = append(out, 't')
		case '\n':
			out = append(out, 'n')
		case '\r':
			out = append(out, 'r')
		default:
			out = append(out, '\\')
		}
		v = v[at+1:]
	}
}

func (l *bulkLoad) Commit(ctx context.Context) error {
	if err := l.End(ctx); err != nil {
		l.c.Close()
		return err
	}
	return l.c.Commit(ctx)
}

func (l *bulkLoad) Rollback() {
	if l.open {
		l.Stop()
		l.c.Close()
	}
}

func (l *bulkLoad) End(context.Context) error {
	if !l.open {
		return errors.New("the load has ended")
	}
	l.open = false
	close(l.rows)
	<-l.ended
	l.stop()
	return l.err
}

func (l *bulkLoad) Stop() {
	if !l.open {
		return
	}
	l.open = false
	l.stop()
	close(l.rows)
	<-l.ended
}
