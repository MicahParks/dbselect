package oracle

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"

	goora "github.com/sijms/go-ora/v3"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

var (
	_ engine.DataComparer  = (*DB)(nil)
	_ engine.SequenceMover = (*DB)(nil)
	_ engine.KeyCounter    = (*DB)(nil)
)

const (
	dateFormat  = "'SYYYY-MM-DD HH24:MI:SS'"
	stampFormat = "'SYYYY-MM-DD HH24:MI:SS.FF9'"
	zonedFormat = "'SYYYY-MM-DD HH24:MI:SS.FF9 TZH:TZM'"
	// zonedInput has no space before the offset: after a time with no fraction, Oracle would take the offset's minus for
	// the space.
	zonedInput = "'SYYYY-MM-DD HH24:MI:SS.FF9TZH:TZM'"
	// literalBytes is the longest text one literal of Oracle's SQL holds, and rawBytes the most bytes HEXTORAW reads.
	literalBytes = 4000
	rawBytes     = 2000
	// lineBytes is the longest piece of a literal a script's line holds: SQL*Plus drops a line past 2,499 characters.
	lineBytes = 1000
)

var dataDialect = engine.DataDialect{
	Dialect:     dialect,
	MaxParams:   maxParams,
	InsertBatch: 200,
	Savepoints:  engine.Savepoints{Set: "SAVEPOINT dbselect_sync", RollbackTo: "ROLLBACK TO SAVEPOINT dbselect_sync"},
	LockClause:  " FOR UPDATE",
	// The wait is the longest a statement of go-ora's may be left in: it cancels none that waits for a lock.
	LockTable: func(rel string) string { return "LOCK TABLE " + rel + " IN SHARE MODE WAIT 10" },
	Literal: func(c engine.DataColumn, value []byte) (string, error) {
		switch c.Type.Kind {
		case engine.KindBytes:
			if len(value) > rawBytes {
				return "", fmt.Errorf("%s holds %d bytes, and Oracle's SQL writes no more than %d: apply the sync instead", c.Name, len(value), rawBytes)
			}
			return "HEXTORAW(" + pieces(hex.EncodeToString(value)) + ")", nil
		case engine.KindNumber:
			if engine.Numeral(string(value)) {
				return string(value), nil
			}
		}
		literal := longLiteral(string(value))
		if c.Write != nil {
			literal = c.Write(literal)
		}
		return literal, nil
	},
	Script: engine.DataScript{
		Note:  "In SQL*Plus and SQLcl, run SET DEFINE OFF and WHENEVER SQLERROR EXIT FAILURE ROLLBACK first: they read an ampersand as a variable, and go on after an error. SQL*Plus reads this, which is UTF-8, by NLS_LANG: set it to .AL32UTF8.",
		Begin: []string{"ALTER SESSION SET NLS_NUMERIC_CHARACTERS = '.,'"},
		End:   []string{"COMMIT"},
	},
}

// longLiteral writes text as one value, or as the parts of a CLOB where it is longer than a value holds.
func longLiteral(text string) string {
	if len(text) <= literalBytes {
		return pieces(text)
	}
	var parts []string
	for len(text) > 0 {
		part := upTo(text, literalBytes)
		parts, text = append(parts, "TO_CLOB("+pieces(part)+")"), text[len(part):]
	}
	return strings.Join(parts, " ||\n")
}

// upTo is text's first bytes, no more than most, to the end of a character.
func upTo(text string, most int) string {
	end := min(most, len(text))
	for end > 0 && end < len(text) && text[end]&0xC0 == 0x80 {
		end--
	}
	return text[:end]
}

// pieces writes text in literals no longer than a line, and apart at a line break that SQL*Plus would misread.
func pieces(text string) string {
	var out []string
	start := 0
	cut := func(end int) {
		for start < end {
			piece := upTo(text[start:end], lineBytes)
			out, start = append(out, engine.Literal(piece)), start+len(piece)
		}
	}
	for i := range len(text) {
		switch {
		case text[i] != '\n':
		case i > start && text[i-1] == '\r':
			// SQL*Plus drops it.
			cut(i - 1)
			out, start = append(out, "CHR(13)", "CHR(10)"), i+1
		case misread(text[:i], text[i+1:]):
			cut(i)
			out, start = append(out, "CHR(10)"), i+1
		}
	}
	cut(len(text))
	if len(out) == 0 {
		return "''"
	}
	return strings.Join(out, " ||\n")
}

// misread reports a line break that no value may hold in a script SQL*Plus runs, which reads one by its lines: a
// semicolon that ends a line, an empty line, and one of a slash or a point end the statement, a hyphen joins a line
// to the next, a number sign begins a command and an at sign a file's name, and a space at a line's end is dropped.
func misread(before, after string) bool {
	if strings.HasSuffix(before, " ") || strings.HasSuffix(before, "\t") {
		return true
	}
	line := strings.TrimRight(before[strings.LastIndexByte(before, '\n')+1:], " \t\r")
	next, _, _ := strings.Cut(after, "\n")
	next = strings.Trim(next, " \t\r")
	return strings.HasSuffix(line, ";") || strings.HasSuffix(line, "-") || next == "" || next == "/" || next == "." || next[0] == '#' || next[0] == '@'
}

func (*DB) DataDialect() engine.DataDialect { return dataDialect }

const alwaysIdentitySQL = `
SELECT column_name FROM sys.all_tab_identity_cols WHERE owner = :1 AND table_name = :2 AND generation_type = 'ALWAYS'`

// policiesSQL counts the policies on a table's reads that this login is not exempt from.
const policiesSQL = `
SELECT COUNT(*) FROM sys.all_policies
WHERE object_owner = :1 AND object_name = :2 AND enable = 'YES' AND sel = 'YES'
  AND USER <> 'SYS' AND NOT EXISTS (SELECT 1 FROM sys.session_privs WHERE privilege = 'EXEMPT ACCESS POLICY')`

func (d *DB) DataTable(ctx context.Context, schema, name string) (engine.DataTable, error) {
	r, err := d.Relation(ctx, schema, name)
	if err != nil {
		return engine.DataTable{}, err
	}
	always := ""
	err = d.one(ctx, alwaysIdentitySQL, schema, name).Scan(&always)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return engine.DataTable{}, fmt.Errorf("failed to read the table's identity: %w", err)
	}
	t := engine.DataTableOf(r, func(c *dbselectv1.ColumnDetails) engine.DataColumn {
		out := dataColumn(c.GetDataType())
		out.Identity = c.GetIdentity() != ""
		if c.GetName() == always && always != "" {
			out.Fixed = "Oracle updates no identity made GENERATED ALWAYS"
		}
		return out
	})
	if always != "" {
		t.NoInsert = "its identity column " + always + " is GENERATED ALWAYS, which Oracle gives no number but its own"
	}
	hidden := 0
	if err := d.one(ctx, policiesSQL, schema, name).Scan(&hidden); err != nil {
		return engine.DataTable{}, fmt.Errorf("failed to read the table's policies: %w", err)
	}
	if hidden > 0 {
		t.Hidden = "a policy of Virtual Private Database may hide some of its rows or values from this login"
	}
	return t, nil
}

func inCharset(expr string) string { return "TO_CHAR(" + expr + ")" }

func dataColumn(declared string) engine.DataColumn {
	name, modifiers, _ := strings.Cut(declared, "(")
	name = strings.TrimSpace(name)
	inside, after, _ := strings.Cut(modifiers, ")")
	after, _, _ = strings.Cut(after, "(")
	name = strings.TrimSpace(name + " " + strings.TrimSpace(after))
	first, second, both := strings.Cut(inside, ",")
	precision, err := strconv.Atoi(strings.TrimSpace(first))
	if err != nil {
		precision = -1
	}
	scale := engine.AnyScale
	if n, err := strconv.Atoi(second); both && err == nil && n >= 0 {
		scale = n
	} else if !both && precision >= 0 {
		scale = 0
	}
	fraction := 6
	if precision >= 0 {
		fraction = precision
	}
	in := func(function, format string) func(string) string {
		return func(param string) string { return function + "(" + param + ", " + format + ")" }
	}
	// A year of our era is written after a space, for the sign it does not have.
	text := func(format string) func(string) string {
		return func(expr string) string { return "LTRIM(TO_CHAR(" + expr + ", " + format + "))" }
	}
	switch name {
	case "NUMBER":
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindNumber, Scale: scale}}
	case "FLOAT":
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindNumber, Scale: engine.AnyScale}}
	case "BINARY_FLOAT", "BINARY_DOUBLE":
		bits := 64
		if name == "BINARY_FLOAT" {
			bits = 32
		}
		return engine.DataColumn{
			Type:  engine.DataType{Kind: engine.KindFloat, Bits: bits},
			Write: func(param string) string { return "TO_" + name + "(REPLACE(" + param + ", 'Infinity', 'INF'))" },
		}
	case "BOOLEAN":
		return engine.DataColumn{
			Type:  engine.DataType{Kind: engine.KindBool},
			Write: func(param string) string { return "TO_BOOLEAN(" + param + ")" },
		}
	case "VARCHAR2":
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindText, EmptyNull: true}}
	case "CHAR", "NCHAR":
		out := engine.DataColumn{
			Type: engine.DataType{Kind: engine.KindText, EmptyNull: true, Padded: true},
			// Only two CHARs are compared without the spaces one is filled with.
			Match: func(param string) string { return "CAST(" + param + " AS " + name + "(1000))" },
		}
		if name == "NCHAR" {
			out.Order = inCharset
		}
		return out
	case "NVARCHAR2":
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindText, EmptyNull: true}, Order: inCharset}
	case "CLOB", "NCLOB", "LONG":
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindText, EmptyNull: true}, Alone: true}
	case "RAW":
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindBytes, Length: max(precision, 0), EmptyNull: true}}
	case "BLOB":
		// go-ora reads an empty one as NULL, as the grid shows it.
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindBytes, EmptyNull: true}, Alone: true}
	case "DATE":
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindTimestamp}, Write: in("TO_DATE", dateFormat)}
	case "TIMESTAMP":
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindTimestamp, Fraction: fraction}, Write: in("TO_TIMESTAMP", stampFormat)}
	case "TIMESTAMP WITH TIME ZONE":
		return engine.DataColumn{
			Type: engine.DataType{Kind: engine.KindInstant, Fraction: fraction, Zoned: true},
			Read: text(zonedFormat), Write: in("TO_TIMESTAMP_TZ", zonedInput),
			Order: func(expr string) string { return expr },
			Exact: byRegion(fraction),
		}
	case "TIMESTAMP WITH LOCAL TIME ZONE":
		return engine.DataColumn{
			Type:  engine.DataType{Kind: engine.KindInstant, Fraction: fraction},
			Read:  text(stampFormat),
			Write: func(param string) string { return "FROM_TZ(TO_TIMESTAMP(" + param + ", " + stampFormat + "), 'UTC')" },
		}
	case "JSON":
		return engine.DataColumn{
			Type: engine.DataType{Kind: engine.KindJSON}, Alone: true,
			Write: func(param string) string { return "JSON(" + param + ")" },
			Exact: typedJSON(),
		}
	case "XMLTYPE":
		return engine.DataColumn{
			Type: engine.DataType{Kind: engine.KindOwn, Own: name}, Alone: true,
			Read:  func(expr string) string { return "XMLSERIALIZE(CONTENT " + expr + " AS CLOB)" },
			Write: func(param string) string { return "SYS.XMLTYPE(" + param + ")" },
		}
	case "VECTOR":
		return engine.DataColumn{
			Type: engine.DataType{Kind: engine.KindOwn, Own: name}, Alone: true,
			Read:  func(expr string) string { return "FROM_VECTOR(" + expr + " RETURNING CLOB)" },
			Write: func(param string) string { return toVector(param, inside) },
		}
	case "INTERVAL YEAR TO MONTH", "INTERVAL DAY TO SECOND", "INTERVAL YEAR", "INTERVAL DAY":
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindOwn, Own: name}, Order: inCharset}
	}
	return engine.DataColumn{Type: engine.DataType{Why: "dbSelect does not compare " + declared}}
}

func (d *DB) Referencing(ctx context.Context, schema, name string) ([]engine.ForeignKey, error) {
	return d.cascader(d.db).Referencing(ctx, schema, name)
}

// dataSession reads instants in UTC, and sorts and compares text by its bytes, as Oracle's own indexes hold it.
const dataSession = "ALTER SESSION SET TIME_ZONE = '+00:00' NLS_SORT = BINARY NLS_COMP = BINARY"

func (d *DB) DataReader(ctx context.Context, _ bool) (engine.DataReader, error) {
	return d.DataConn(ctx, sqldb.DataSpec{Ready: holdTransactions, Setup: []string{dataSession, "SET TRANSACTION READ ONLY"}})
}

func (d *DB) DataWriter(ctx context.Context) (engine.DataWriter, error) {
	return d.DataConn(ctx, sqldb.DataSpec{Ready: holdTransactions, Setup: []string{dataSession}, Exec: execData})
}

// identitySequenceSQL is the sequence behind an identity column that takes a number it is given: the first number no
// session has reserved, less those a session may still hold, and the last it can reach.
const identitySequenceSQL = `
SELECT TO_CHAR(GREATEST(s.last_number - s.cache_size, s.min_value), 'TM9'), TO_CHAR(s.max_value, 'TM9'), c.default_on_null
FROM sys.all_tab_identity_cols i
JOIN sys.all_sequences s ON s.sequence_owner = i.owner AND s.sequence_name = i.sequence_name
JOIN sys.all_tab_cols c ON c.owner = i.owner AND c.table_name = i.table_name AND c.column_name = i.column_name
WHERE i.owner = :1 AND i.table_name = :2 AND i.column_name = :3 AND i.generation_type = 'BY DEFAULT' AND s.increment_by > 0`

const moveIdentitySQL = "ALTER TABLE %s MODIFY (%s GENERATED BY DEFAULT%s AS IDENTITY (START WITH LIMIT VALUE))"

func onDefault(onNull string) string {
	if onNull == "YES" {
		return " ON NULL"
	}
	return ""
}

// MoveSequences moves them once the sync has committed: Oracle's DDL would commit it halfway.
func (d *DB) MoveSequences(ctx context.Context, w engine.DataWriter, schema, name string, columns []string) ([]engine.MovedSequence, error) {
	if w != nil {
		return nil, nil
	}
	var moved []engine.MovedSequence
	for _, column := range columns {
		var from, last, onNull string
		err := d.one(ctx, identitySequenceSQL, schema, name, column).Scan(&from, &last, &onNull)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return moved, err
		}
		// The server counts: a NUMBER(38) has more digits than an int64.
		var next sql.NullString
		highest := "MAX(" + quote(column) + ")"
		past := "SELECT CASE WHEN " + highest + " >= TO_NUMBER(:1) AND " + highest + " < TO_NUMBER(:2) THEN TO_CHAR(" + highest + " + 1, 'TM9') END FROM " + quote(schema, name)
		if err := d.one(ctx, past, from, last).Scan(&next); err != nil {
			return moved, err
		}
		if !next.Valid {
			continue
		}
		_, err = d.db.ExecContext(ctx, fmt.Sprintf(moveIdentitySQL, quote(schema, name), quote(column), onDefault(onNull)))
		if err != nil {
			return moved, err
		}
		moved = append(moved, engine.MovedSequence{Table: name, Column: column, Next: next.String})
	}
	return moved, nil
}

// moveIdentityScript does what MoveSequences does, in one block a client runs whole.
const moveIdentityScript = `BEGIN
  FOR i IN (
    SELECT c.default_on_null
    FROM sys.all_tab_identity_cols i
    JOIN sys.all_sequences s ON s.sequence_owner = i.owner AND s.sequence_name = i.sequence_name
    JOIN sys.all_tab_cols c ON c.owner = i.owner AND c.table_name = i.table_name AND c.column_name = i.column_name
    WHERE i.owner = %s AND i.table_name = %s AND i.column_name = %s
      AND i.generation_type = 'BY DEFAULT' AND s.increment_by > 0
      AND (SELECT MAX(%s) FROM %s) BETWEEN GREATEST(s.last_number - s.cache_size, s.min_value) AND s.max_value - 1
  ) LOOP
    EXECUTE IMMEDIATE CASE i.default_on_null WHEN 'YES' THEN %s ELSE %s END;
  END LOOP;
END;
/
`

func (d *DB) SequenceScript(schema, name string, columns []string) (string, bool) {
	var b strings.Builder
	for _, column := range columns {
		table, c := quote(schema, name), quote(column)
		alter := func(onNull string) string {
			return engine.Literal(fmt.Sprintf(moveIdentitySQL, table, c, onDefault(onNull)))
		}
		fmt.Fprintf(&b, moveIdentityScript, engine.Literal(schema), engine.Literal(name), engine.Literal(column), c, table, alter("YES"), alter("NO"))
	}
	return b.String(), true
}

const ownSettingsSQL = `
SELECT SESSIONTIMEZONE,
       (SELECT value FROM sys.nls_session_parameters WHERE parameter = 'NLS_SORT'),
       (SELECT value FROM sys.nls_session_parameters WHERE parameter = 'NLS_COMP')
FROM sys.dual`

func (d *DB) EditTx(ctx context.Context) (engine.EditTx, error) {
	return d.EditConn(ctx, sqldb.EditSpec{
		DataSpec: sqldb.DataSpec{Ready: holdTransactions, Exec: execData},
		Settings: func(ctx context.Context, conn *sql.Conn) ([]string, []string, error) {
			var zone, sort, comp string
			if err := conn.QueryRowContext(ctx, ownSettingsSQL).Scan(&zone, &sort, &comp); err != nil {
				return nil, nil, fmt.Errorf("failed to read the session's settings: %w", err)
			}
			own := "ALTER SESSION SET TIME_ZONE = " + engine.Literal(zone) + " NLS_SORT = " + engine.Literal(sort) + " NLS_COMP = " + engine.Literal(comp)
			return []string{dataSession}, []string{own}, nil
		},
		InsertRow: insertRow,
	})
}

// insertRow finds the row by the ROWID its insert returns, so a key that a trigger or a sequence makes is known too.
func insertRow(ctx context.Context, c *sqldb.EditConn, rel string, st engine.Statement, key []engine.DataColumn) ([][]byte, int64, error) {
	var rowid string
	args := append(engine.DataArgs(st), goora.Out{Dest: &rowid, Size: 100})
	result, err := execLong(ctx, c.Conn(), st.SQL+" RETURNING ROWIDTOCHAR(ROWID) INTO "+dialect.Param(len(args)), args)
	if err != nil {
		return nil, 0, err
	}
	changed, err := result.RowsAffected()
	if err != nil || rowid == "" {
		return nil, changed, err
	}
	var values [][]byte
	read := engine.DataStatement{SQL: "SELECT " + dialect.ReadColumns(key) + " FROM " + rel + " WHERE ROWID = CHARTOROWID(:1)", Args: []any{rowid}}
	err = c.ReadData(ctx, read, key, func(row [][]byte) error {
		values = engine.CloneValues(row)
		return nil
	})
	return values, changed, err
}

// lastNumberSQL is the last number a session may have been given: those a session holds ready count as given.
const lastNumberSQL = `
SELECT TO_CHAR(s.last_number - 1), TO_CHAR(s.increment_by)
FROM sys.all_tab_identity_cols i
JOIN sys.all_sequences s ON s.sequence_owner = i.owner AND s.sequence_name = i.sequence_name
WHERE i.owner = :1 AND i.table_name = :2 AND i.column_name = :3`

func (*DB) LastNumber(schema, table, column string, read func(engine.DataStatement, int) ([][]byte, error)) (last, step string, ok bool, err error) {
	row, err := read(engine.DataStatement{SQL: lastNumberSQL, Args: []any{schema, table, column}}, 2)
	if err != nil || row == nil || row[0] == nil {
		return "", "", false, err
	}
	return string(row[0]), string(row[1]), true, nil
}
