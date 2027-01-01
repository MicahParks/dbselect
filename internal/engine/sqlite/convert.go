package sqlite

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"zombiezen.com/go/sqlite"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

var _ engine.Converter = (*DB)(nil)

// nameLength is long past any other database's: SQLite's names have no limit of their own.
const nameLength = 1000

func (*DB) ColumnType(declared string) (engine.ColumnType, engine.DataColumn, bool) {
	column := dataColumn(declared)
	column.Declared = declared
	t := engine.ColumnType{Kind: column.Type.Kind, Scale: column.Type.Scale, Fraction: 9, Loose: true}
	name, inside, _ := strings.Cut(strings.ToUpper(strings.TrimSpace(declared)), "(")
	first, second, both := strings.Cut(strings.TrimSuffix(inside, ")"), ",")
	length, _ := strconv.Atoi(strings.TrimSpace(first))
	switch t.Kind {
	case engine.KindNumber:
		if strings.Contains(name, "INT") {
			t.Bits, t.Scale = 64, 0
			break
		}
		if t.Digits = length; length > 0 {
			t.Scale = 0
		}
		if n, err := strconv.Atoi(strings.TrimSpace(second)); both && err == nil {
			t.Scale = n
		}
	case engine.KindFloat:
		t.Bits, t.Infinite = 64, true
	case engine.KindText:
		if strings.Contains(name, "CHAR") {
			t.Length = length
		}
	}
	return t, column, true
}

// Carry reads a column whose type says nothing of its values as each value's own text.
func (*DB) Carry(c engine.DataColumn) (engine.ColumnType, engine.DataColumn, string, bool) {
	if c.Type.Kind != engine.KindOwn {
		return engine.ColumnType{}, c, "", false
	}
	c.Type, c.Tagged = engine.DataType{Kind: engine.KindText}, false
	c.Read, c.Arg, c.Show, c.Compare, c.Exact = exact, nil, nil, nil, nil
	return engine.ColumnType{Kind: engine.KindText, Loose: true}, c, "each value's own text", true
}

func (*DB) Folded(context.Context, string) (map[[2]string]bool, error) { return nil, nil }

const takenSQL = `SELECT name, type IN ('table', 'view') FROM main.sqlite_master`

func (d *DB) Convert(ctx context.Context, _ string) (*engine.ConvertTarget, error) {
	out := &engine.ConvertTarget{
		NameLength: nameLength, KeepsCase: true, FoldsCase: true,
		Type: typeFor,
		Collate: func(t engine.ColumnType, folded, _ bool) string {
			if t.Kind == engine.KindText && folded {
				return "COLLATE NOCASE"
			}
			return ""
		},
		Numbers:     func(t engine.ColumnType) bool { return t.Kind == engine.KindNumber && t.Bits > 0 },
		Unindexed:   func(engine.ColumnType) string { return "" },
		OneIdentity: true, KeyIdentity: true, SoleIdentity: true, Inline: true,
		Orphans: `SELECT parent, COUNT(*) FROM pragma_foreign_key_check(?) GROUP BY parent`,
		Actions: []string{"NO ACTION", "RESTRICT", "CASCADE", "SET NULL", "SET DEFAULT"},
		Expressions: engine.ConvertExpressions{
			Now: "(datetime('now', 'localtime'))", UTC: "CURRENT_TIMESTAMP", Today: "(date('now', 'localtime'))",
			True: "1", False: "0", Length: "length(%s)", Concat: "||",
			Text:  engine.Literal,
			Bytes: func(value []byte) string { return "x'" + hex.EncodeToString(value) + "'" },
		},
	}
	err := d.each(ctx, takenSQL, nil, func(rows *sql.Rows) error {
		var name string
		var table bool
		if err := rows.Scan(&name, &table); err != nil {
			return err
		}
		out.Taken = append(out.Taken, name)
		if table {
			out.Tables = append(out.Tables, name)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list the file's names: %w", err)
	}
	return out, nil
}

func typeFor(t engine.ColumnType, _ bool) string {
	switch t.Kind {
	case engine.KindNumber:
		switch {
		case t.Bits > 0:
			return "INTEGER"
		case t.Digits > 0 && t.Scale > 0:
			return fmt.Sprintf("DECIMAL(%d,%d)", t.Digits, t.Scale)
		case t.Digits > 0 && t.Scale == 0:
			return fmt.Sprintf("DECIMAL(%d)", t.Digits)
		}
		return "NUMERIC"
	case engine.KindFloat:
		return "REAL"
	case engine.KindBool:
		return "BOOLEAN"
	case engine.KindBytes:
		return "BLOB"
	case engine.KindDate:
		return "DATE"
	case engine.KindTime:
		return "TIME"
	case engine.KindTimestamp, engine.KindInstant:
		return "DATETIME"
	case engine.KindUUID, engine.KindJSON:
		return "TEXT"
	}
	switch {
	case t.Length > 0 && t.Fixed:
		return fmt.Sprintf("CHAR(%d)", t.Length)
	case t.Length > 0:
		return fmt.Sprintf("VARCHAR(%d)", t.Length)
	}
	return "TEXT"
}

const remainsSQL = `
SELECT type, name, CASE type WHEN 'trigger' THEN tbl_name ELSE '' END, COALESCE(sql, '')
FROM main.sqlite_master WHERE type IN ('view', 'trigger')
UNION ALL
SELECT 'virtual table', name, '', sql FROM main.sqlite_master WHERE type = 'table' AND sql LIKE 'CREATE VIRTUAL TABLE%'
ORDER BY 1, 3, 2`

func (d *DB) Remains(ctx context.Context, _ string) ([]engine.Remainder, error) {
	var out []engine.Remainder
	err := d.each(ctx, remainsSQL, nil, func(rows *sql.Rows) error {
		var r engine.Remainder
		err := rows.Scan(&r.Kind, &r.Name, &r.Table, &r.Source)
		out = append(out, r)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list what the file holds beside its tables: %w", err)
	}
	return out, nil
}

// bulkLoad runs one prepared insert for each row, in one transaction.
type bulkLoad struct {
	conn    *sqldb.DataConn
	columns []engine.DataColumn
	stmt    *sqlite.Stmt
}

// BulkLoad checks no foreign key as it goes: a table may reference one filled after it.
func (d *DB) BulkLoad(ctx context.Context, schema, name string, columns []engine.DataColumn) (engine.BulkLoad, error) {
	conn, err := d.DataConn(ctx, sqldb.DataSpec{Setup: []string{"PRAGMA foreign_keys = OFF", "BEGIN IMMEDIATE"}})
	if err != nil {
		return nil, err
	}
	l, err := newLoad(conn, schema, name, columns)
	if err != nil {
		conn.Rollback()
		return nil, err
	}
	return l, nil
}

func newLoad(conn *sqldb.DataConn, schema, name string, columns []engine.DataColumn) (*bulkLoad, error) {
	rel, err := relation(schema, name)
	if err != nil {
		return nil, err
	}
	names, params := make([]string, len(columns)), make([]string, len(columns))
	for i, c := range columns {
		names[i], params[i] = quote(c.Name), render(c.Write, dialect.Param(i+1))
	}
	l := &bulkLoad{conn: conn, columns: columns}
	insert := "INSERT INTO " + rel + " (" + strings.Join(names, ", ") + ") VALUES (" + strings.Join(params, ", ") + ")"
	err = l.raw(func(c *sqlite.Conn) error {
		l.stmt, _, err = c.PrepareTransient(insert)
		return refusedBy(err, insert)
	})
	if err != nil {
		return nil, err
	}
	return l, nil
}

func render(with func(string) string, expr string) string {
	if with == nil {
		return expr
	}
	return with(expr)
}

func refusedBy(err error, query string) error {
	if err == nil {
		return nil
	}
	return refused(err, query)
}

func (l *bulkLoad) raw(run func(c *sqlite.Conn) error) error {
	return l.conn.Conn().Raw(func(opened any) error {
		c, ok := opened.(*conn)
		if !ok {
			return fmt.Errorf("the driver handed over a %T", opened)
		}
		return run(c.raw)
	})
}

func (l *bulkLoad) Load(ctx context.Context, rows [][][]byte) error {
	return l.raw(func(c *sqlite.Conn) error {
		c.SetInterrupt(ctx.Done())
		defer c.SetInterrupt(nil)
		for _, row := range rows {
			for i, v := range row {
				if err := l.bind(i, v); err != nil {
					return fmt.Errorf("%s: %w", l.columns[i].Name, err)
				}
			}
			if _, err := l.stmt.Step(); err != nil {
				_ = l.stmt.Reset()
				return refused(err, "")
			}
			if err := l.stmt.Reset(); err != nil {
				return refused(err, "")
			}
		}
		return nil
	})
}

func (l *bulkLoad) bind(i int, v []byte) error {
	arg, err := sqldb.Arg(&l.columns[i], v)
	if err != nil {
		return err
	}
	at := i + 1
	switch arg := arg.(type) {
	case string:
		l.stmt.BindText(at, arg)
	case []byte:
		if v == nil {
			l.stmt.BindNull(at)
			return nil
		}
		l.stmt.BindBytes(at, arg)
	case int64:
		l.stmt.BindInt64(at, arg)
	case float64:
		if math.IsNaN(arg) {
			return errors.New("SQLite keeps no NaN")
		}
		l.stmt.BindFloat(at, arg)
	default:
		l.stmt.BindNull(at)
	}
	return nil
}

func (l *bulkLoad) end() {
	if l.stmt != nil {
		_ = l.raw(func(*sqlite.Conn) error { return l.stmt.Finalize() })
		l.stmt = nil
	}
}

func (l *bulkLoad) Commit(ctx context.Context) error {
	if l.stmt == nil {
		return errors.New("the load has ended")
	}
	l.end()
	return l.conn.Commit(ctx)
}

func (l *bulkLoad) Rollback() {
	l.end()
	l.conn.Rollback()
}
