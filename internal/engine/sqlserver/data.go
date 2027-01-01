package sqlserver

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/text/encoding/charmap"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

var (
	_ engine.DataComparer = (*DB)(nil)
	_ engine.KeyCounter   = (*DB)(nil)
)

var dataDialect = engine.DataDialect{
	Dialect:     dialect,
	MaxParams:   maxParams,
	InsertBatch: 500,
	Savepoints:  engine.Savepoints{Set: "SAVE TRANSACTION dbselect_sync", RollbackTo: "ROLLBACK TRANSACTION dbselect_sync"},
	LockHint:    " WITH (UPDLOCK, HOLDLOCK)",
	IdentityInsert: func(rel string, on bool) string {
		if on {
			return "SET IDENTITY_INSERT " + rel + " ON"
		}
		return "SET IDENTITY_INSERT " + rel + " OFF"
	},
	Literal: func(c engine.DataColumn, value []byte) (string, error) {
		switch c.Type.Kind {
		case engine.KindBytes:
			return "0x" + hex.EncodeToString(value), nil
		case engine.KindNumber, engine.KindFloat:
			if engine.Numeral(string(value)) {
				return string(value), nil
			}
		}
		literal := text(string(value))
		if c.Write != nil {
			return c.Write(literal), nil
		}
		return literal, nil
	},
	Script: engine.DataScript{
		Note:  "Run sqlcmd with -b, since it goes on after an error, and with -f 65001, since this is UTF-8.",
		Begin: []string{"SET XACT_ABORT ON", "BEGIN TRANSACTION"}, End: []string{"COMMIT TRANSACTION"},
	},
}

// misread is what no literal of a script can hold: a line break after a backslash, which SQL Server drops with it,
// and what sqlcmd and Management Studio take for their own within one, a line of GO or of a command and a
// variable's $(.
var misread = regexp.MustCompile(`(?i)\\\r?\n|\n[ \t]*(?:GO\b|:|!!)|\$\(`)

// text writes a literal, with a mark for each character that would be misread and what puts it back.
func text(value string) string {
	at := misread.FindAllStringIndex(value, -1)
	if at == nil {
		return "N" + engine.Literal(value)
	}
	signs := engine.Marks(value, "\u240A", "\u240D", "\u2982")
	marks := []struct{ of, sign, by string }{{"\n", signs[0], "NCHAR(10)"}, {"\r", signs[1], "NCHAR(13)"}, {"$(", signs[2], "N'$'"}}
	var b strings.Builder
	used := [3]bool{}
	start := 0
	for _, m := range at {
		b.WriteString(value[start:m[0]])
		found := value[m[0]:m[1]]
		for i, mark := range marks {
			if strings.Contains(found, mark.of) {
				used[i] = true
				found = strings.Replace(found, mark.of[:1], mark.sign, 1)
			}
		}
		b.WriteString(found)
		start = m[1]
	}
	b.WriteString(value[start:])
	// A replacement is cut at 4,000 characters unless its text may be longer, and finds a mark by its code alone.
	out := "CONVERT(NVARCHAR(MAX), N" + engine.Literal(b.String()) + ") COLLATE Latin1_General_BIN2"
	for i, mark := range marks {
		if used[i] {
			out = "REPLACE(" + out + ", N'" + mark.sign + "', " + mark.by + ")"
		}
	}
	return out
}

func (*DB) DataDialect() engine.DataDialect { return dataDialect }

// dataColumnsSQL is each column's type beneath an alias, and whether the server alone writes it, as a system-versioned
// table's period.
const dataColumnsSQL = `
SELECT c.name, CASE WHEN t.is_user_defined = 1 AND t.is_assembly_type = 0 THEN TYPE_NAME(c.system_type_id) ELSE t.name END,
       c.max_length, c.precision, c.scale, CAST(CASE WHEN c.generated_always_type > 0 THEN 1 ELSE 0 END AS BIT),
       COALESCE(CAST(COLLATIONPROPERTY(c.collation_name, 'CodePage') AS INT), 0),
       CAST(CASE WHEN t.is_user_defined = 1 AND t.is_assembly_type = 0 THEN 1 ELSE 0 END AS BIT)
FROM sys.columns c JOIN sys.types t ON t.user_type_id = c.user_type_id
WHERE c.object_id = OBJECT_ID(@p1)`

func (d *DB) DataTable(ctx context.Context, schema, name string) (engine.DataTable, error) {
	r, err := d.Relation(ctx, schema, name)
	if err != nil {
		return engine.DataTable{}, err
	}
	columns := map[string]engine.DataColumn{}
	err = d.each(ctx, dataColumnsSQL, []any{quote(schema, name)}, func(rows *sql.Rows) error {
		var column, typed string
		var length, precision, scale, codePage int
		var generated, alias bool
		if err := rows.Scan(&column, &typed, &length, &precision, &scale, &generated, &codePage, &alias); err != nil {
			return err
		}
		c := d.dataColumn(typed, length, precision, scale)
		if alias {
			c.Base = typeName(typed, length, precision, scale)
		}
		if generated {
			c.Computed = "SQL Server writes it"
		}
		if typed == "varchar" || typed == "char" || typed == "text" {
			c.Refuse = within(codePage)
		}
		columns[column] = c
		return nil
	})
	if err != nil {
		return engine.DataTable{}, fmt.Errorf("failed to read the table's columns: %w", err)
	}
	return engine.DataTableOf(r, func(c *dbselectv1.ColumnDetails) engine.DataColumn {
		out := columns[c.GetName()]
		if c.GetIdentity() != "" {
			out.Identity, out.Fixed = true, "SQL Server updates no identity column"
		}
		return out
	}), nil
}

// codePages are those of the collations whose characters are one byte each. SQL Server writes one that a column's
// code page lacks as another like it, or as a question mark.
var codePages = map[int]*charmap.Charmap{
	437: charmap.CodePage437, 850: charmap.CodePage850, 874: charmap.Windows874,
	1250: charmap.Windows1250, 1251: charmap.Windows1251, 1252: charmap.Windows1252, 1253: charmap.Windows1253, 1254: charmap.Windows1254,
	1255: charmap.Windows1255, 1256: charmap.Windows1256, 1257: charmap.Windows1257, 1258: charmap.Windows1258,
}

func within(codePage int) func(value []byte) error {
	page := codePages[codePage]
	if page == nil {
		return nil
	}
	return func(value []byte) error {
		for _, r := range string(value) {
			if _, ok := page.EncodeRune(r); !ok {
				return fmt.Errorf("its code page, %d, has no %q", codePage, r)
			}
		}
		return nil
	}
}

// uuidLength is how long a UUID's text is.
const uuidLength = 36

func (d *DB) dataColumn(name string, length, precision, scale int) engine.DataColumn {
	declared := typeName(name, length, precision, scale)
	convert := func(style string) func(string) string {
		return func(param string) string { return "CONVERT(" + declared + ", " + param + style + ")" }
	}
	own := func(read, write string) engine.DataColumn {
		return engine.DataColumn{
			Type:  engine.DataType{Kind: engine.KindOwn, Own: name},
			Read:  func(expr string) string { return fmt.Sprintf(read, expr) },
			Write: func(param string) string { return fmt.Sprintf(write, param) },
		}
	}
	switch name {
	case "tinyint", "smallint", "int", "bigint":
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindNumber}, Write: convert("")}
	case "decimal", "numeric":
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindNumber, Scale: scale}, Write: convert("")}
	case "money", "smallmoney":
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindNumber, Scale: 4}, Write: convert("")}
	case "real":
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindFloat, Bits: 32}, Write: convert("")}
	case "float":
		bits := 64
		if precision <= 24 {
			bits = 32
		}
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindFloat, Bits: bits}, Write: convert("")}
	case "bit":
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindBool}, Write: convert("")}
	case "char", "nchar":
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindText, Padded: true}, Order: d.bytewise, Match: convert("")}
	case "varchar", "nvarchar", "sysname", "text", "ntext":
		c := engine.DataColumn{Type: engine.DataType{Kind: engine.KindText}, Order: d.bytewise}
		if name == "varchar" || name == "nvarchar" {
			// Written as it is, text too long is refused; converted, it would be cut. A key is looked up converted,
			// since a varchar's index holds no nvarchar.
			c.Match = convert("")
		}
		return c
	case "binary":
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindBytes, Length: length, Padded: true}}
	case "varbinary":
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindBytes, Length: max(length, 0)}}
	case "image":
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindBytes}}
	case "date":
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindDate}, Write: convert(", 23")}
	case "time":
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindTime, Fraction: scale}, Write: convert("")}
	case "datetime2":
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindTimestamp, Fraction: scale}, Write: convert(", 121")}
	case "datetime":
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindTimestamp, Fraction: engine.FractionDatetime}, Write: convert(", 121")}
	case "smalldatetime":
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindTimestamp, Fraction: engine.FractionMinute}, Write: convert(", 121")}
	case "datetimeoffset":
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindInstant, Fraction: scale, Zoned: true}, Write: convert(", 121")}
	case "uniqueidentifier":
		// SQL Server sorts one by its last bytes first.
		return engine.DataColumn{
			Type:  engine.DataType{Kind: engine.KindUUID},
			Order: func(expr string) string { return "CONVERT(CHAR(36), " + expr + ") COLLATE Latin1_General_BIN2" },
			Write: convert(""),
			// Converted, text is read to its 36th character.
			Refuse: func(value []byte) error {
				if len(value) != uuidLength {
					return errors.New("it is not a UUID")
				}
				return nil
			},
		}
	case "json":
		return engine.DataColumn{Type: engine.DataType{Kind: engine.KindJSON}, Write: convert("")}
	case "xml":
		return own("CONVERT(NVARCHAR(MAX), %s)", "CONVERT(XML, %s)")
	case "vector":
		return own("CONVERT(NVARCHAR(MAX), %s)", "CONVERT(JSON, %s)")
	case "hierarchyid", "geometry", "geography":
		return own("CONVERT(VARCHAR(MAX), CONVERT(VARBINARY(MAX), %s), 2)", "CONVERT("+name+", CONVERT(VARBINARY(MAX), %s, 2))")
	case "timestamp", "rowversion":
		const why = "SQL Server writes it at every change"
		return engine.DataColumn{Type: engine.DataType{Why: why}, Computed: why}
	}
	return engine.DataColumn{Type: engine.DataType{Why: "dbSelect does not compare " + name}}
}

// bytewise sorts text by its characters' code points, a varchar's as the characters they are and not the bytes of
// its collation's code page. The collations that sort so came with SQL Server 2019: an older one's sorts the
// characters past the first 65,536 before a few of those.
func (d *DB) bytewise(expr string) string {
	if d.utf8 {
		return "CONVERT(VARCHAR(MAX), CONVERT(NVARCHAR(MAX), " + expr + ") COLLATE Latin1_General_100_BIN2_UTF8)"
	}
	return "CONVERT(NVARCHAR(4000), " + expr + ") COLLATE Latin1_General_100_BIN2"
}

func (d *DB) Referencing(ctx context.Context, schema, name string) ([]engine.ForeignKey, error) {
	return d.cascader(d.db).Referencing(ctx, schema, name)
}

const isolationSQL = `SELECT snapshot_isolation_state, is_read_committed_snapshot_on FROM sys.databases WHERE database_id = DB_ID()`

// DataReader reads at one moment where the database allows snapshot isolation, and each table at a moment of its own
// where it reads committed rows by their versions. Without either, a read waits for a row another session holds, so
// one beside a sync takes the sync's own rows as they are: what it writes is checked against the table all the same.
func (d *DB) DataReader(ctx context.Context, beside bool) (engine.DataReader, error) {
	var snapshot int
	var versions bool
	if err := d.db.QueryRowContext(ctx, isolationSQL).Scan(&snapshot, &versions); err != nil {
		return nil, fmt.Errorf("failed to read the database's isolation: %w", err)
	}
	level, moves := "SNAPSHOT", ""
	switch {
	case snapshot == 1:
	case versions:
		level, moves = "READ COMMITTED", "the database does not allow snapshot isolation, so each table was read at a moment of its own"
	default:
		level, moves = "READ COMMITTED", "the database does not allow snapshot isolation, so a row written during the compare may be missed or read twice"
		if beside {
			level = "READ UNCOMMITTED"
		}
	}
	return d.DataConn(ctx, sqldb.DataSpec{
		Setup: []string{"SET TRANSACTION ISOLATION LEVEL " + level, "BEGIN TRANSACTION"},
		Moves: moves,
	})
}

func (d *DB) DataWriter(ctx context.Context) (engine.DataWriter, error) {
	return d.DataConn(ctx, sqldb.DataSpec{Setup: []string{"BEGIN TRANSACTION"}, Exec: execData})
}

// execData reads each statement's own count, which the driver would add a trigger's to.
func execData(ctx context.Context, conn *sql.Conn, stmts []engine.DataStatement) ([]int64, error) {
	changed := make([]int64, 0, len(stmts))
	for _, st := range stmts {
		// A statement with parameters runs in a scope of its own, which SET IDENTITY_INSERT would end with.
		if len(st.Args) == 0 {
			if _, err := conn.ExecContext(ctx, st.SQL); err != nil {
				return changed, err
			}
			changed = append(changed, 0)
			continue
		}
		var n int64
		if err := conn.QueryRowContext(ctx, st.SQL+";\nSELECT CAST(@@ROWCOUNT AS BIGINT)", st.Args...).Scan(&n); err != nil {
			return changed, err
		}
		changed = append(changed, n)
	}
	return changed, nil
}

const (
	// utf8From is the version, 2019, whose collations sort text by its code points.
	utf8From = 15
	// jsonFrom is the version, 2025, that has the types json and vector.
	jsonFrom = 17
)

// since reports a server of a version or later; Azure's report an older one and have what the latest does.
func since(major string, engineEdition, version int) bool {
	n, _ := strconv.Atoi(major)
	return n >= version || engineEdition == 5 || engineEdition == 8
}

func (d *DB) EditTx(ctx context.Context) (engine.EditTx, error) {
	return d.EditConn(ctx, sqldb.EditSpec{
		DataSpec:  sqldb.DataSpec{Setup: []string{"BEGIN TRANSACTION"}, Exec: execData},
		InsertRow: insertRow,
	})
}

// insertRow reads the number an identity column gave the row, in the insert's own batch, whose scope a trigger's
// inserts are not in. OUTPUT would say more, and SQL Server refuses it on a table with triggers.
func insertRow(ctx context.Context, c *sqldb.EditConn, _ string, st engine.Statement, key []engine.DataColumn) ([][]byte, int64, error) {
	var changed int64
	var id sql.NullString
	err := c.Conn().QueryRowContext(ctx, st.SQL+";\nSELECT CAST(@@ROWCOUNT AS BIGINT), CONVERT(NVARCHAR(50), SCOPE_IDENTITY())", engine.DataArgs(st)...).Scan(&changed, &id)
	if err != nil || !id.Valid || len(key) != 1 || !key[0].Identity {
		return nil, changed, err
	}
	return [][]byte{[]byte(id.String)}, changed, nil
}

func (*DB) LastNumber(schema, table, _ string, read func(engine.DataStatement, int) ([][]byte, error)) (last, step string, ok bool, err error) {
	row, err := read(engine.DataStatement{SQL: "SELECT CONVERT(varchar(40), IDENT_CURRENT(@p1)), CONVERT(varchar(40), IDENT_INCR(@p1))", Args: []any{quote(schema, table)}}, 2)
	if err != nil || row == nil || row[0] == nil {
		return "", "", false, err
	}
	return string(row[0]), string(row[1]), true, nil
}
