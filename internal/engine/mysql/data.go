package mysql

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

var (
	_ engine.DataComparer = (*MySQL)(nil)
	_ engine.KeyCounter   = (*MySQL)(nil)
	_ engine.KeyCounter   = (*MariaDB)(nil)
)

// dataModes are what the session of a write of the app's own adds to its modes: a value a column cannot hold is refused
// rather than cut to fit, and a zero given to an AUTO_INCREMENT column is a zero.
const dataModes = "STRICT_ALL_TABLES,NO_AUTO_VALUE_ON_ZERO"

// escapes write text on one line, since the mysql shell reads a line break of two characters as one.
var escapes = strings.NewReplacer(`\`, `\\`, "\r", `\r`, "\n", `\n`, "\x00", `\0`)

var dataDialect = engine.DataDialect{
	Dialect:     dialect,
	MaxParams:   65535,
	InsertBatch: 500,
	Savepoints:  engine.Savepoints{Set: "SAVEPOINT dbselect_sync", Release: "RELEASE SAVEPOINT dbselect_sync", RollbackTo: "ROLLBACK TO SAVEPOINT dbselect_sync"},
	LockClause:  " FOR UPDATE",
	Literal: func(c engine.DataColumn, value []byte) (string, error) {
		literal := engine.Literal(escapes.Replace(string(value)))
		switch c.Type.Kind {
		case engine.KindBytes:
			if len(value) == 0 {
				return "''", nil
			}
			return "0x" + hex.EncodeToString(value), nil
		case engine.KindNumber:
			if engine.Numeral(string(value)) {
				literal = string(value)
			}
		}
		if c.Write != nil {
			literal = c.Write(literal)
		}
		return literal, nil
	},
	Script: engine.DataScript{
		Begin: []string{
			"SET @dbselect_modes = @@SESSION.sql_mode, @dbselect_zone = @@SESSION.time_zone",
			"SET SESSION sql_mode = '" + dataModes + "', time_zone = '+00:00'",
			"SET NAMES utf8mb4",
			"START TRANSACTION",
		},
		End: []string{"COMMIT", "SET SESSION sql_mode = @dbselect_modes, time_zone = @dbselect_zone"},
	},
}

func (*DB) DataDialect() engine.DataDialect { return dataDialect }

// dataTableSQL is whether a table's storage engine holds a transaction, and dataColumnsSQL which of its columns an
// update changes by itself, and the character set and collation of each.
const (
	dataTableSQL = `
SELECT COALESCE(e.TRANSACTIONS, ''), COALESCE(t.ENGINE, '')
FROM information_schema.TABLES t LEFT JOIN information_schema.ENGINES e ON e.ENGINE = t.ENGINE
WHERE t.TABLE_SCHEMA = ? AND t.TABLE_NAME = ?`
	dataColumnsSQL = `
SELECT COLUMN_NAME, EXTRA LIKE '%on update%', COALESCE(CHARACTER_SET_NAME, ''), COALESCE(COLLATION_NAME, '') FROM information_schema.COLUMNS
WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ?`
)

func (d *DB) DataTable(ctx context.Context, schema, name string) (engine.DataTable, error) {
	r, err := d.Relation(ctx, schema, name)
	if err != nil {
		return engine.DataTable{}, err
	}
	always, seek := map[string]bool{}, map[string]func(string) string{}
	err = d.each(ctx, dataColumnsSQL, []any{schema, name}, func(rows *sql.Rows) error {
		var column, charset, collation string
		var updated bool
		if err := rows.Scan(&column, &updated, &charset, &collation); err != nil {
			return err
		}
		always[column] = updated
		if charset != "" && charset != "utf8mb4" {
			// A parameter is utf8mb4, and one with a character that the column's set lacks is refused beside it.
			seek[column] = func(param string) string { return "CONVERT(" + param + " USING " + charset + ") COLLATE " + collation }
		}
		return nil
	})
	if err != nil {
		return engine.DataTable{}, fmt.Errorf("failed to read the table's columns: %w", err)
	}
	t := engine.DataTableOf(r, func(c *dbselectv1.ColumnDetails) engine.DataColumn {
		out := dataColumn(c.GetDataType())
		out.Identity, out.Always = c.GetIdentity() != "", always[c.GetName()]
		out.Seek = seek[c.GetName()]
		return out
	})
	var transactions, storage string
	if err := d.db.QueryRowContext(ctx, dataTableSQL, schema, name).Scan(&transactions, &storage); err != nil {
		return engine.DataTable{}, fmt.Errorf("failed to read the table's storage engine: %w", err)
	}
	if transactions != "YES" {
		t.NoSync = fmt.Sprintf("its storage engine, %s, holds no transaction, so a sync that stopped would keep part of its changes", storage)
		t.Moves = fmt.Sprintf("%s has no snapshot: a row written while it was read %s", storage, engine.MayMiss)
	}
	return t, nil
}

func bytewise(expr string) string { return "CAST(CONVERT(" + expr + " USING utf8mb4) AS BINARY)" }

var modifier = regexp.MustCompile(`\(([^)]*)\)`)

func dataColumn(declared string) engine.DataColumn {
	name := strings.ToLower(declared)
	args := ""
	if m := modifier.FindStringSubmatch(name); m != nil {
		args = m[1]
	}
	if i := strings.IndexAny(name, "( "); i >= 0 {
		name = name[:i]
	}
	first, second, _ := strings.Cut(args, ",")
	length, _ := strconv.Atoi(first)
	scale, _ := strconv.Atoi(second)
	hexed := func(own string) engine.DataColumn {
		return engine.DataColumn{
			Type:  engine.DataType{Kind: engine.KindOwn, Own: own},
			Read:  func(expr string) string { return "HEX(" + expr + ")" },
			Write: func(param string) string { return "UNHEX(" + param + ")" },
		}
	}
	switch name {
	case "year":
		// The text 0 is the year 2000, where the number is the year 0000.
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindNumber}, Write: func(param string) string { return "(" + param + " + 0)" }}
	case "tinyint", "smallint", "mediumint", "int", "bigint":
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindNumber}}
	case "decimal":
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindNumber, Scale: scale}}
	case "bit":
		read := func(expr string) string { return "(" + expr + " + 0)" }
		if length <= 1 {
			return engine.DataColumn{
				Type: engine.DataType{Kind: engine.KindBool}, Read: read,
				Write: func(param string) string { return "(" + param + " = 'true')" },
				Refuse: func(value []byte) error {
					if text := string(value); text != "true" && text != "false" {
						return errors.New("it is not a boolean")
					}
					return nil
				},
			}
		}
		return engine.DataColumn{
			Type: engine.DataType{Kind: engine.KindNumber}, Read: read,
			Write: func(param string) string { return "CAST(" + param + " AS UNSIGNED)" },
			// A cast reads a negative number as one from the greatest down.
			Refuse: func(value []byte) error {
				if bytes.HasPrefix(value, []byte("-")) {
					return errors.New("bits hold no negative number")
				}
				return nil
			},
		}
	case "float":
		// A float's own text stops at six digits: as a double, it has them all.
		return engine.DataColumn{
			Type: engine.DataType{Kind: engine.KindFloat, Bits: 32},
			Read: func(expr string) string { return "(" + expr + " + 0E0)" },
		}
	case "double":
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindFloat, Bits: 64}}
	case "char":
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindText, Padded: true}, Order: bytewise}
	case "varchar", "tinytext", "text", "mediumtext", "longtext", "enum", "set":
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindText}, Order: bytewise}
	case "binary":
		return engine.DataColumn{
			Type: engine.DataType{Kind: engine.KindBytes, Length: max(length, 1), Padded: true},
			// The zeros it is filled with are compared.
			Match: func(param string) string { return fmt.Sprintf("CAST(%s AS BINARY(%d))", param, max(length, 1)) },
		}
	case "varbinary":
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindBytes, Length: length}}
	case "tinyblob", "blob", "mediumblob", "longblob":
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindBytes}}
	case "date":
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindDate}}
	case "time":
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindTime, Fraction: length}}
	case "datetime":
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindTimestamp, Fraction: length}}
	case "timestamp":
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindInstant, Fraction: length}}
	case "json":
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindJSON}, Refuse: func(value []byte) error {
			if loss, _ := jsonText(string(value)); loss.Cut {
				return errors.New(loss.Why)
			}
			return nil
		}}
	case "uuid":
		return engine.DataColumn{
			Type:  engine.DataType{Kind: engine.KindUUID},
			Order: func(expr string) string { return "CAST(" + expr + " AS CHAR)" },
		}
	case "inet4", "inet6":
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindOwn, Own: name}, Order: func(expr string) string { return "CAST(" + expr + " AS CHAR)" }}
	case "geometry", "point", "linestring", "polygon", "multipoint", "multilinestring", "multipolygon", "geometrycollection", "vector":
		return hexed(name)
	case "geomcollection":
		// MySQL 8's name for the same type.
		return hexed("geometrycollection")
	}
	return engine.DataColumn{Type: engine.DataType{Why: "dbSelect does not compare " + declared}}
}

func (d *DB) Referencing(ctx context.Context, schema, name string) ([]engine.ForeignKey, error) {
	return d.cascader(d.db).Referencing(ctx, schema, name)
}

// patience lifts the server's limits on how long a session may wait or run: a side waits for the other's rows.
func (d *DB) patience() string {
	pause := strconv.Itoa(sqldb.Pause)
	set := "SET SESSION time_zone = '+00:00', net_write_timeout = " + pause + ", net_read_timeout = " + pause + ", wait_timeout = " + pause
	if d.info.Engine == dbselectv1.Engine_ENGINE_MARIADB {
		return set + ", max_statement_time = 0, idle_transaction_timeout = 0, idle_readonly_transaction_timeout = 0, idle_write_transaction_timeout = 0"
	}
	return set + ", max_execution_time = 0"
}

func (d *DB) DataReader(ctx context.Context, _ bool) (engine.DataReader, error) {
	return d.DataConn(ctx, sqldb.DataSpec{Setup: []string{
		d.patience(),
		"SET SESSION TRANSACTION ISOLATION LEVEL REPEATABLE READ",
		// MySQL 8 answers a table's AUTO_INCREMENT from a day-old copy otherwise. MariaDB passes over such a comment.
		"SET @dbselect_fresh = 1 /*!80000 , SESSION information_schema_stats_expiry = 0 */",
		"START TRANSACTION WITH CONSISTENT SNAPSHOT, READ ONLY",
	}})
}

func (d *DB) DataWriter(ctx context.Context) (engine.DataWriter, error) {
	return d.DataConn(ctx, sqldb.DataSpec{Setup: []string{
		d.patience(),
		"SET SESSION sql_mode = CONCAT(@@SESSION.sql_mode, '," + dataModes + "')",
		"SET SESSION TRANSACTION ISOLATION LEVEL READ COMMITTED",
		// Not READ WRITE, which would write on a connection opened read-only.
		"START TRANSACTION",
	}})
}

// EditTx is a transaction as an edit's is, with the settings that read a TIMESTAMP in UTC and write what is read. Its
// modes are those of every write of the app's own (sqldb.Kit.Session). Each read sees what is committed by then:
// InnoDB's default shows a read that takes no lock the rows of the transaction's first, so one that another session
// added since, and a delete's cascade would take, would not be counted.
func (d *DB) EditTx(ctx context.Context) (engine.EditTx, error) {
	return d.EditConn(ctx, sqldb.EditSpec{
		DataSpec: sqldb.DataSpec{Ready: logsRows, Setup: []string{
			"SET @dbselect_zone = @@SESSION.time_zone",
			"SET SESSION sql_mode = CONCAT(@@SESSION.sql_mode, '," + dataModes + "')",
			"SET SESSION TRANSACTION ISOLATION LEVEL READ COMMITTED",
			"START TRANSACTION",
		}},
		Settings: func(context.Context, *sql.Conn) ([]string, []string, error) {
			return []string{"SET SESSION time_zone = '+00:00'"}, []string{"SET SESSION time_zone = @dbselect_zone"}, nil
		},
		InsertRow: insertRow,
	})
}

// logsRows refuses a server that writes statements to its binary log: InnoDB takes no write there under READ COMMITTED.
func logsRows(ctx context.Context, conn *sql.Conn) error {
	rows, err := conn.QueryContext(ctx, "SHOW VARIABLES WHERE Variable_name = 'log_bin' AND Value = 'ON' OR Variable_name = 'binlog_format' AND Value = 'STATEMENT'")
	if err != nil {
		return fmt.Errorf("failed to read the binary log's format: %w", err)
	}
	defer rows.Close()
	set := 0
	for rows.Next() {
		set++
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("failed to read the binary log's format: %w", err)
	}
	if set == 2 {
		return errors.New("the server's binary log keeps statements, not rows")
	}
	return nil
}

// insertRow reads the number an AUTO_INCREMENT column gave the row. LAST_INSERT_ID is cleared first: an insert that
// makes no number leaves the one before it.
func insertRow(ctx context.Context, c *sqldb.EditConn, _ string, st engine.Statement, key []engine.DataColumn) ([][]byte, int64, error) {
	numbered := len(key) == 1 && key[0].Identity
	if numbered {
		if _, err := c.Conn().ExecContext(ctx, "DO LAST_INSERT_ID(0)"); err != nil {
			return nil, 0, err
		}
	}
	changed, err := c.ExecData(ctx, []engine.DataStatement{{SQL: st.SQL, Args: engine.DataArgs(st)}})
	if err != nil {
		return nil, 0, err
	}
	if !numbered {
		return nil, changed[0], nil
	}
	var id string
	if err := c.Conn().QueryRowContext(ctx, "SELECT CAST(LAST_INSERT_ID() AS CHAR)").Scan(&id); err != nil || id == "0" {
		return nil, changed[0], err
	}
	return [][]byte{[]byte(id)}, changed[0], nil
}

func (*DB) LastNumber(schema, table, _ string, read func(engine.DataStatement, int) ([][]byte, error)) (last, step string, ok bool, err error) {
	row, err := read(engine.DataStatement{SQL: "SELECT CAST(AUTO_INCREMENT - 1 AS CHAR), CAST(@@SESSION.auto_increment_increment AS CHAR) FROM information_schema.TABLES WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ?", Args: []any{schema, table}}, 2)
	if err != nil || row == nil || row[0] == nil {
		return "", "", false, err
	}
	return string(row[0]), string(row[1]), true, nil
}
