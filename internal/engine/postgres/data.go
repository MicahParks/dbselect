package postgres

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

var (
	_ engine.DataComparer  = (*PostgreSQL)(nil)
	_ engine.SequenceMover = (*PostgreSQL)(nil)
	_ engine.KeyCounter    = (*PostgreSQL)(nil)
)

// dataSession is what a compare's and a sync's transactions set: each value written one way whatever the server's
// settings, and none of the server's limits on how long a statement or an idle transaction may take, since a side
// waits for the other's rows. A setting an older server lacks is passed over.
const dataSession = `
SELECT pg_catalog.set_config(s.name, s.value, true)
FROM (VALUES ('TimeZone', 'UTC'), ('DateStyle', 'ISO, YMD'), ('IntervalStyle', 'postgres'), ('extra_float_digits', '1'),
             ('bytea_output', 'hex'), ('lc_monetary', 'C'), ('statement_timeout', '0'),
             ('idle_in_transaction_session_timeout', '0'), ('transaction_timeout', '0')) s (name, value)
JOIN pg_catalog.pg_settings p ON p.name = s.name`

var dataDialect = engine.DataDialect{
	Dialect:     dialect,
	MaxParams:   65535,
	InsertBatch: 1,
	LockClause:  " FOR UPDATE",
	Overriding:  " OVERRIDING SYSTEM VALUE",
	Literal: func(c engine.DataColumn, value []byte) (string, error) {
		switch c.Type.Kind {
		case engine.KindBytes:
			return `'\x` + hex.EncodeToString(value) + "'", nil
		case engine.KindNumber:
			if engine.Numeral(string(value)) {
				return string(value), nil
			}
		case engine.KindBool:
			if text := string(value); text == "true" || text == "false" {
				return text, nil
			}
		}
		return engine.Literal(string(value)), nil
	},
	Script: engine.DataScript{
		Begin: []string{"BEGIN", "SET LOCAL client_encoding = 'UTF8'", "SET LOCAL standard_conforming_strings = on", "SET LOCAL TimeZone = 'UTC'"},
		End:   []string{"COMMIT"},
	},
}

func (*PostgreSQL) DataDialect() engine.DataDialect { return dataDialect }

// domainsSQL is the type beneath each of a table's columns of a domain.
const domainsSQL = `
WITH RECURSIVE base AS (
  SELECT a.attname, t.typtype, t.typbasetype, t.typtypmod
  FROM pg_catalog.pg_attribute a
  JOIN pg_catalog.pg_class c ON c.oid = a.attrelid
  JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
  JOIN pg_catalog.pg_type t ON t.oid = a.atttypid
  WHERE n.nspname = $1 AND c.relname = $2 AND a.attnum > 0 AND NOT a.attisdropped AND t.typtype = 'd'
  UNION ALL
  SELECT b.attname, t.typtype, t.typbasetype, CASE WHEN t.typtype = 'd' AND b.typtypmod = -1 THEN t.typtypmod ELSE b.typtypmod END
  FROM base b JOIN pg_catalog.pg_type t ON t.oid = b.typbasetype
  WHERE b.typtype = 'd' AND t.typtype = 'd'
)
SELECT b.attname, pg_catalog.format_type(b.typbasetype, b.typtypmod), t.typcategory::text
FROM base b JOIN pg_catalog.pg_type t ON t.oid = b.typbasetype
WHERE t.typtype <> 'd'`

// parentSQL is whether tables inherit from a table, whose own rows are then read apart from theirs. A partitioned
// table has none of its own.
const parentSQL = `
SELECT EXISTS (
  SELECT 1 FROM pg_catalog.pg_class c
  JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
  JOIN pg_catalog.pg_inherits i ON i.inhparent = c.oid
  WHERE n.nspname = $1 AND c.relname = $2 AND c.relkind = 'r'
)`

func (d *PostgreSQL) DataTable(ctx context.Context, schema, name string) (engine.DataTable, error) {
	r, err := d.Relation(ctx, schema, name)
	if err != nil {
		return engine.DataTable{}, err
	}
	rows, err := d.pool.Query(ctx, domainsSQL, schema, name)
	if err != nil {
		return engine.DataTable{}, fmt.Errorf("failed to read the table's domains: %w", err)
	}
	base := map[string]string{}
	var column, declared, category string
	_, err = pgx.ForEachRow(rows, []any{&column, &declared, &category}, func() error {
		base[column] = declared
		return nil
	})
	if err != nil {
		return engine.DataTable{}, fmt.Errorf("failed to read the table's domains: %w", err)
	}
	held, err := d.heldColumns(ctx, schema, name)
	if err != nil {
		return engine.DataTable{}, err
	}
	t := engine.DataTableOf(r, func(c *dbselectv1.ColumnDetails) engine.DataColumn {
		declared := c.GetDataType()
		if b, ok := base[c.GetName()]; ok {
			declared = b
		}
		out := dataColumn(declared, len(c.GetEnumLabels()) > 0)
		out.Base = base[c.GetName()]
		column := held[c.GetName()].held
		out.By = column.by
		if column.typed() {
			out.Match = func(expr string) string { return expr + "::" + column.declared }
		}
		switch out.Type.Kind {
		case engine.KindText, engine.KindJSON, engine.KindOwn:
			out.Refuse = held[c.GetName()].refuse()
		}
		out.Identity = c.GetIdentity() != ""
		if c.GetIdentity() == "always" {
			out.Fixed = "PostgreSQL updates no identity made GENERATED ALWAYS"
		}
		return out
	})
	if err := d.pool.QueryRow(ctx, parentSQL, schema, name).Scan(&t.Only); err != nil {
		return engine.DataTable{}, fmt.Errorf("failed to read the table's inheritance: %w", err)
	}
	if t.Hidden, err = d.hidden(ctx, schema, name); err != nil {
		return engine.DataTable{}, err
	}
	if r.GetKind() == dbselectv1.RelationKind_RELATION_KIND_PARTITIONED_TABLE {
		more, err := d.partitionTriggers(ctx, schema, name)
		if err != nil {
			return engine.DataTable{}, err
		}
		t.Triggers = append(t.Triggers, more...)
	}
	return t, nil
}

func bytewise(expr string) string { return expr + `::pg_catalog.text COLLATE pg_catalog."C"` }

// modifier is a type's length or precision, wherever its name holds it: timestamp(3) with time zone.
var modifier = regexp.MustCompile(`\(([^)]*)\)`)

func dataColumn(declared string, enum bool) engine.DataColumn {
	name := strings.TrimSpace(modifier.ReplaceAllString(declared, ""))
	name = strings.ReplaceAll(name, "  ", " ")
	precision, scale := -1, engine.AnyScale
	if m := modifier.FindStringSubmatch(declared); m != nil {
		first, second, both := strings.Cut(m[1], ",")
		if n, err := strconv.Atoi(first); err == nil {
			precision = n
			if !both {
				scale = 0
			}
		}
		if n, err := strconv.Atoi(second); both && err == nil && n >= 0 {
			scale = n
		}
	}
	fraction := 6
	if precision >= 0 {
		fraction = precision
	}
	switch name {
	case "smallint", "integer", "bigint", "oid":
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindNumber}}
	case "numeric":
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindNumber, Scale: scale}}
	case "real":
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindFloat, Bits: 32}}
	case "double precision":
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindFloat, Bits: 64}}
	case "boolean":
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindBool}}
	case "character varying", "text", `"char"`, "name", "citext":
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindText}, Order: bytewise}
	case "character":
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindText, Padded: true}, Order: bytewise}
	case "bytea":
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindBytes}}
	case "uuid":
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindUUID}}
	case "json", "jsonb":
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindJSON}}
	case "date":
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindDate}}
	case "time without time zone":
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindTime, Fraction: fraction}}
	case "timestamp without time zone":
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindTimestamp, Fraction: fraction}}
	case "timestamp with time zone":
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindInstant, Fraction: fraction}}
	}
	if enum {
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindText}, Order: bytewise}
	}
	return engine.DataColumn{Type: engine.DataType{Kind: engine.KindOwn, Own: name}, Order: bytewise}
}

func (d *PostgreSQL) Referencing(ctx context.Context, schema, name string) ([]engine.ForeignKey, error) {
	return referencingKeys(ctx, d.pool, schema, name)
}

// dataConn is a transaction on a connection of its own.
type dataConn struct {
	d    *DB
	conn *pgx.Conn
	// reader is one that goes on past a read that was stopped, in the same snapshot.
	reader bool
	done   bool
}

func (d *PostgreSQL) dataConn(ctx context.Context, setup ...string) (*dataConn, error) {
	conn, err := pgx.ConnectConfig(ctx, d.console)
	if err != nil {
		return nil, err
	}
	c := &dataConn{d: d.DB, conn: conn}
	for _, statement := range setup {
		if statement == dataSession {
			_, err = d.askRaw(ctx, conn.PgConn(), statement)
		} else {
			_, err = conn.PgConn().Exec(ctx, statement).ReadAll()
		}
		if err != nil {
			c.Close()
			return nil, err
		}
	}
	return c, nil
}

func (d *PostgreSQL) DataReader(ctx context.Context, _ bool) (engine.DataReader, error) {
	c, err := d.dataConn(ctx, "BEGIN ISOLATION LEVEL REPEATABLE READ READ ONLY", dataSession, "SAVEPOINT "+readSavepoint)
	if err != nil {
		return nil, err
	}
	c.reader = true
	return c, nil
}

func (d *PostgreSQL) DataWriter(ctx context.Context) (engine.DataWriter, error) {
	// Not READ WRITE, which would write on a connection opened read-only.
	return d.dataConn(ctx, "BEGIN ISOLATION LEVEL READ COMMITTED", dataSession)
}

func (*dataConn) Moves() string { return "" }

func dataArgs(args []any) (values [][]byte, formats []int16) {
	values, formats = make([][]byte, len(args)), make([]int16, len(args))
	for i, a := range args {
		switch a := a.(type) {
		case string:
			values[i] = []byte(a)
		case []byte:
			values[i], formats[i] = a, pgx.BinaryFormatCode
		}
	}
	return values, formats
}

// readSavepoint is what a read stopped before its end returns to.
const readSavepoint = "dbselect_read"

// ReadData asks for a column of bytes in the binary format, its bytes as they are, and for any other as text. One
// that is stopped cancels its statement, since the rest of the rows may be many.
func (c *dataConn) ReadData(ctx context.Context, st engine.DataStatement, columns []engine.DataColumn, row func([][]byte) error) error {
	formats := make([]int16, len(columns))
	for i, column := range columns {
		if column.Type.Kind == engine.KindBytes {
			formats[i] = pgx.BinaryFormatCode
		}
	}
	args, argFormats := dataArgs(st.Args)
	reading, stop := context.WithCancel(ctx)
	defer stop()
	result := c.conn.PgConn().ExecParams(reading, st.SQL, args, nil, argFormats, formats)
	var stopped error
	for stopped == nil && result.NextRow() {
		stopped = row(result.Values())
	}
	if stopped != nil {
		stop()
	}
	_, err := result.Close()
	if reading.Err() == nil {
		return err
	}
	if !c.reader || c.again(ctx) != nil {
		c.Close()
	}
	return errors.Join(stopped, ctx.Err())
}

// again makes the connection of a cancelled statement good for the next.
func (c *dataConn) again(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cancelFor)
	defer cancel()
	_, err := c.conn.PgConn().Exec(ctx, "ROLLBACK TO SAVEPOINT "+readSavepoint).ReadAll()
	return err
}

// ExecData sends the statements together. The server answers in order and skips what follows a refusal, so the
// statement refused is known without a savepoint before each.
func (c *dataConn) ExecData(ctx context.Context, stmts []engine.DataStatement) ([]int64, error) {
	batch := &pgconn.Batch{}
	prepared := len(stmts) > 1
	for _, st := range stmts {
		prepared = prepared && st.SQL == stmts[0].SQL
	}
	if prepared {
		if _, err := c.conn.PgConn().Prepare(ctx, "", stmts[0].SQL, nil); err != nil {
			return nil, err
		}
	}
	for _, st := range stmts {
		args, formats := dataArgs(st.Args)
		if prepared {
			batch.ExecPrepared("", args, formats, nil)
		} else {
			batch.ExecParams(st.SQL, args, nil, formats, nil)
		}
	}
	changed := make([]int64, 0, len(stmts))
	results := c.conn.PgConn().ExecBatch(ctx, batch)
	for results.NextResult() {
		tag, err := results.ResultReader().Close()
		if err != nil {
			break
		}
		changed = append(changed, tag.RowsAffected())
	}
	return changed, results.Close()
}

func (c *dataConn) Commit(ctx context.Context) error {
	if c.done {
		return errors.New("the transaction has ended")
	}
	defer c.Close()
	return engine.Commit(ctx, func(ctx context.Context) error {
		tag, err := c.conn.PgConn().Exec(ctx, "COMMIT").ReadAll()
		if err == nil && len(tag) == 1 && tag[0].CommandTag.String() != "COMMIT" {
			return pgx.ErrTxCommitRollback
		}
		return err
	}, answered)
}

func (c *dataConn) Rollback() { c.Close() }

// Close ends the connection, and with it what its transaction did.
func (c *dataConn) Close() {
	if c.done {
		return
	}
	c.done = true
	ctx, cancel := context.WithTimeout(context.Background(), cancelFor)
	defer cancel()
	_ = c.conn.Close(ctx)
}

// moveSequenceSQL moves the sequence behind a column, an identity's or a serial's, to the column's greatest value
// where it is behind it, and names the value it hands out next. setval outlives a rollback, which leaves a gap.
const moveSequenceSQL = `
SELECT pg_catalog.setval(s.seq, m.v) OPERATOR(pg_catalog.+) q.seqincrement
FROM (SELECT pg_catalog.pg_get_serial_sequence(%s, %s)::pg_catalog.regclass AS seq) s
CROSS JOIN (SELECT pg_catalog.max(%s)::bigint AS v FROM %s) m
JOIN pg_catalog.pg_sequence q ON q.seqrelid OPERATOR(pg_catalog.=) s.seq
WHERE q.seqincrement OPERATOR(pg_catalog.>) 0 AND m.v OPERATOR(pg_catalog.>=) q.seqstart AND m.v OPERATOR(pg_catalog.<=) q.seqmax
  AND m.v OPERATOR(pg_catalog.>) COALESCE(pg_catalog.pg_sequence_last_value(s.seq), q.seqstart OPERATOR(pg_catalog.-) 1)`

// MoveSequences moves them before the commit, so no other session is handed a number the sync wrote.
func (d *PostgreSQL) MoveSequences(ctx context.Context, w engine.DataWriter, schema, name string, columns []string) ([]engine.MovedSequence, error) {
	if w == nil {
		return nil, nil
	}
	const savepoint = "dbselect_sequences"
	run := func(sql string) error {
		_, err := w.ExecData(ctx, []engine.DataStatement{{SQL: sql}})
		return err
	}
	if err := run("SAVEPOINT " + savepoint); err != nil {
		return nil, err
	}
	var moved []engine.MovedSequence
	for _, column := range columns {
		st := engine.DataStatement{
			SQL:  fmt.Sprintf(moveSequenceSQL, "$1", "$2", ident(column), ident(schema, name)),
			Args: []any{ident(schema, name), column},
		}
		err := w.ReadData(ctx, st, []engine.DataColumn{{}}, func(values [][]byte) error {
			moved = append(moved, engine.MovedSequence{Table: name, Column: column, Next: string(values[0])})
			return nil
		})
		if err != nil {
			return nil, errors.Join(err, run("ROLLBACK TO SAVEPOINT "+savepoint))
		}
	}
	return moved, run("RELEASE SAVEPOINT " + savepoint)
}

func (d *PostgreSQL) SequenceScript(schema, name string, columns []string) (string, bool) {
	var b strings.Builder
	for _, column := range columns {
		table := ident(schema, name)
		fmt.Fprintf(&b, strings.TrimSpace(moveSequenceSQL)+";\n", engine.Literal(table), engine.Literal(column), ident(column), table)
	}
	return b.String(), false
}

// editConn is the transaction of a commit that can be undone.
type editConn struct {
	*dataConn
	names, own []string
}

// ownSettingsSQL reads the settings dataSession changes as the connection has them, and setSettingsSQL puts them back.
const (
	ownSettingsSQL = `
SELECT s.name, pg_catalog.current_setting(s.name)
FROM pg_catalog.pg_settings s
WHERE s.name IN ('TimeZone', 'DateStyle', 'IntervalStyle', 'extra_float_digits', 'bytea_output', 'lc_monetary', 'statement_timeout',
                 'idle_in_transaction_session_timeout', 'transaction_timeout')`
	setSettingsSQL = `
SELECT pg_catalog.set_config(s.name, s.value, true)
FROM ROWS FROM (pg_catalog.unnest($1::text[]), pg_catalog.unnest($2::text[])) s (name, value)`
)

func (d *PostgreSQL) EditTx(ctx context.Context) (engine.EditTx, error) {
	c, err := d.dataConn(ctx, "BEGIN")
	if err != nil {
		return nil, err
	}
	e := &editConn{dataConn: c}
	rows, err := d.askRaw(ctx, c.conn.PgConn(), ownSettingsSQL)
	if err != nil {
		c.Close()
		return nil, fmt.Errorf("failed to read the session's settings: %w", err)
	}
	for _, row := range rows {
		e.names, e.own = append(e.names, string(row[0])), append(e.own, string(row[1]))
	}
	if err := e.ForData(ctx); err != nil {
		c.Close()
		return nil, err
	}
	return e, nil
}

func (e *editConn) ForData(ctx context.Context) error {
	_, err := e.d.askRaw(ctx, e.conn.PgConn(), dataSession)
	return err
}

func (e *editConn) ForEdit(ctx context.Context) error {
	rows, err := e.d.ask(ctx, e.conn, nil, setSettingsSQL, []any{e.names, e.own})
	rows.Close()
	return errOr(err, rows.Err())
}

func (e *editConn) InsertRow(ctx context.Context, _ string, st engine.Statement, key []engine.DataColumn) ([][]byte, int64, error) {
	return engine.Returning(ctx, e, dialect, st, key)
}

// lastNumberSQL is empty for a column whose sequence is not its own, as one that several tables count by.
const lastNumberSQL = `
SELECT COALESCE(pg_catalog.pg_sequence_last_value(q.seqrelid), q.seqstart OPERATOR(pg_catalog.-) q.seqincrement)::pg_catalog.text,
       q.seqincrement::pg_catalog.text
FROM pg_catalog.pg_sequence q
WHERE q.seqrelid OPERATOR(pg_catalog.=) pg_catalog.pg_get_serial_sequence($1, $2)::pg_catalog.regclass`

func (*PostgreSQL) LastNumber(schema, table, column string, read func(engine.DataStatement, int) ([][]byte, error)) (last, step string, ok bool, err error) {
	row, err := read(engine.DataStatement{SQL: lastNumberSQL, Args: []any{ident(schema, table), column}}, 2)
	if err != nil || row == nil || row[0] == nil {
		return "", "", false, err
	}
	return string(row[0]), string(row[1]), true, nil
}
