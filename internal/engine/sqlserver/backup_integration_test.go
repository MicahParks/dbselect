package sqlserver

import (
	"context"
	"database/sql"
	"encoding/hex"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/bakfile"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// backupSetup is a table of every type, and its rows in each way SQL Server stores a table.
var backupSetup = []string{
	"CREATE TABLE numbers (i INT NOT NULL PRIMARY KEY)",
	"INSERT numbers SELECT TOP (9000) ROW_NUMBER() OVER (ORDER BY (SELECT 1)) FROM sys.all_columns a CROSS JOIN sys.all_columns b",
	`SELECT ISNULL(i, 0) AS id, CAST(i % 256 AS TINYINT) AS ti, CAST(i - 4000 AS SMALLINT) AS si, CAST(i AS BIGINT) * -1234567890123 AS bi,
		CASE i % 3 WHEN 0 THEN NULL ELSE CAST(i % 2 AS BIT) END AS b, CAST(i * 1.5 AS DECIMAL(9, 2)) AS dc, CAST(-i AS DECIMAL(38, 10)) * 1234567890123 AS dw,
		CAST(i * 0.25 AS MONEY) AS m, CAST(i * 0.01 AS SMALLMONEY) AS sm, i / 7.0E0 AS f, CAST(i / 3.0 AS REAL) AS r,
		DATEADD(DAY, i, CAST('1999-12-31' AS DATE)) AS d, DATEADD(SECOND, i * 7, CAST('00:00' AS TIME(3))) AS t, DATEADD(SECOND, i, CAST('2024-02-28T23:59:59' AS DATETIME)) AS dt,
		DATEADD(MINUTE, i, CAST('2024-01-01' AS SMALLDATETIME)) AS sdt, DATEADD(NANOSECOND, i * 100, CAST('0001-01-01' AS DATETIME2(7))) AS d2,
		TODATETIMEOFFSET(DATEADD(SECOND, i, CAST('2024-01-01' AS DATETIME2(2))), i % 120 - 60) AS o,
		CAST(HASHBYTES('MD5', CAST(i AS VARCHAR(9))) AS UNIQUEIDENTIFIER) AS g, CAST(i AS BINARY(6)) AS bn, CAST(HASHBYTES('SHA1', CAST(i AS VARCHAR(9))) AS VARBINARY(40)) AS vb,
		CAST('c' + CAST(i % 50 AS VARCHAR(9)) AS CHAR(8)) AS c, CASE i % 5 WHEN 0 THEN NULL WHEN 1 THEN '' ELSE 'value ' + CAST(i % 300 AS VARCHAR(9)) END AS vc,
		N'Жук ' + CAST(i AS NVARCHAR(9)) + N' 😀' AS nv, CASE WHEN i % 100 = 0 THEN REPLICATE(CAST('long ' AS VARCHAR(MAX)), i * 2) ELSE 'short' END AS lt,
		CASE WHEN i % 150 = 0 THEN CAST(REPLICATE(CAST('x' AS VARCHAR(MAX)), i * 5) AS VARBINARY(MAX)) END AS lb
	INTO heap FROM numbers WHERE i <= 3000`,
	"SELECT * INTO rowed FROM heap",
	"ALTER TABLE rowed ADD PRIMARY KEY (id) WITH (DATA_COMPRESSION = ROW)",
	"SELECT * INTO paged FROM heap",
	"ALTER TABLE paged ADD PRIMARY KEY (id) WITH (DATA_COMPRESSION = PAGE)",
	"SELECT * INTO columnar FROM heap",
	"CREATE CLUSTERED COLUMNSTORE INDEX columnar_all ON columnar",
	"DELETE columnar WHERE id % 10 = 0",
	"INSERT columnar SELECT * FROM heap WHERE id <= 50",
	// The pages that say what is in use come again after 8,088 pages.
	"CREATE TABLE wide (id INT NOT NULL PRIMARY KEY, fill CHAR(8000) NOT NULL DEFAULT 'wide')",
	"INSERT wide (id) SELECT i FROM numbers",
	"DELETE heap WHERE id % 7 = 0",
	"ALTER TABLE heap ADD later VARCHAR(20) NOT NULL DEFAULT 'as given'",
	"ALTER TABLE heap ALTER COLUMN vc VARCHAR(200)",
	"UPDATE heap SET vc = REPLICATE('moved ', 30) WHERE id % 11 = 0",
	"CREATE VIEW few AS SELECT id FROM heap",
}

// backupForms are the ways the backup is taken. A differential one comes after the others, and changed rows.
var backupForms = map[string]struct {
	files int
	with  string
}{
	"uncompressed": {files: 1, with: "NO_COMPRESSION"},
	"compressed":   {files: 1, with: "COMPRESSION, CHECKSUM"},
	"striped":      {files: 3, with: "COMPRESSION"},
}

// backedUp makes a database to back up, and gives it, what runs a statement in it, and what takes a backup of it into files.
func backedUp(t *testing.T, url, name string) (db *sql.DB, run func(statement string), take func(form string, files int, with string) []string) {
	t.Helper()
	as := func(database string) string {
		return strings.Replace(enginetest.As(t, url, "sa", "Dbselect-sa-1"), "database=dbselect", "database="+database, 1)
	}
	admin := enginetest.OpenURL(t, Driver{}, as("master"))
	drop := []string{
		"IF DB_ID('" + name + "') IS NOT NULL ALTER DATABASE " + name + " SET SINGLE_USER WITH ROLLBACK IMMEDIATE",
		"IF DB_ID('" + name + "') IS NOT NULL DROP DATABASE " + name,
	}
	enginetest.Exec(t, admin, append(drop, "CREATE DATABASE "+name, "ALTER DATABASE "+name+" SET RECOVERY SIMPLE")...)
	t.Cleanup(func() { enginetest.Try(t, admin, drop...) })
	db, err := sql.Open("sqlserver", as(name))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	run = func(statement string) {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), statement); err != nil {
			t.Fatalf("%.60s: %v", statement, err)
		}
	}
	folder := t.TempDir()
	return db, run, func(form string, files int, with string) []string {
		t.Helper()
		var disks, paths, there []string
		for i := range files {
			file := fmt.Sprintf("%s_%s_%d.bak", name, form, i)
			there = append(there, "/var/opt/mssql/data/"+file)
			disks = append(disks, "DISK = '"+there[i]+"'")
			paths = append(paths, filepath.Join(folder, file))
		}
		run("BACKUP DATABASE " + name + " TO " + strings.Join(disks, ", ") + " WITH INIT, FORMAT, " + with)
		for i, at := range there {
			var b []byte
			if err := db.QueryRowContext(t.Context(), "SELECT BulkColumn FROM OPENROWSET(BULK '"+at+"', SINGLE_BLOB) f").Scan(&b); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(paths[i], b, 0o600); err != nil {
				t.Fatal(err)
			}
			run("EXEC master.sys.xp_delete_files '" + at + "'")
		}
		return paths
	}
}

// TestBackupRead reads the server's own backups, and compares every row with what the server selects.
func TestBackupRead(t *testing.T) {
	eachServer(t, func(t *testing.T, year, url string) {
		db, run, take := backedUp(t, url, "dbselect_backup")
		for _, statement := range backupSetup {
			run(statement)
		}
		for form, c := range backupForms {
			sameRows(t, db, form, take(form, c.files, c.with))
		}
		// No rows are deleted from an index here: the server clears them away later, which may be while it takes the backup.
		for _, statement := range []string{
			"UPDATE paged SET vc = 'changed' WHERE id % 13 = 0", "UPDATE rowed SET ti = 7 WHERE id > 2000", "INSERT heap SELECT *, 'new' FROM rowed WHERE id <= 40", "CREATE TABLE late (id INT)", "INSERT late VALUES (1)",
		} {
			run(statement)
		}
		// The last full backup is the base, so it is taken again.
		full := take("compressed", 1, backupForms["compressed"].with)
		run("UPDATE heap SET nv = N'after' WHERE id % 17 = 0")
		sameRows(t, db, "differential", append(take("differential", 1, "COMPRESSION, DIFFERENTIAL"), full...))
	})
}

// backupAltered are tables whose rows were written before their columns were as they are, or under other settings: each
// keeps a value in a form of its own.
var backupAltered = []string{
	"CREATE VIEW one AS SELECT 1 AS one",
	"CREATE TABLE long (id INT NOT NULL, v NVARCHAR(MAX), w VARCHAR(8000), x VARCHAR(8000), INDEX c CLUSTERED COLUMNSTORE)",
	"INSERT long VALUES (1, N'aa', 'a', 'b'), (2, REPLICATE(CAST(N'x' AS NVARCHAR(MAX)), 10000), 'a', 'b'), (3, N'aa', REPLICATE('a', 8000), REPLICATE('b', 8000))",
	"CREATE TABLE packed (id INT NOT NULL, v SMALLMONEY, w INT, INDEX c CLUSTERED COLUMNSTORE)",
	"INSERT packed VALUES (1, 1.5, 7), (2, -3, 8)",
	"ALTER INDEX c ON packed REORGANIZE WITH (COMPRESS_ALL_ROW_GROUPS = ON)",
	"INSERT packed VALUES (3, 1.5, 7), (4, -3, 8)",
	"ALTER TABLE packed DROP COLUMN v",
	"ALTER TABLE packed ALTER COLUMN w BIGINT",
	"ALTER TABLE packed ADD x VARCHAR(20) NOT NULL DEFAULT 'as given'",
	"INSERT packed VALUES (5, 5000000000, 'x')",
	"SET ANSI_PADDING OFF; EXEC ('CREATE TABLE bare (id INT NOT NULL, b BINARY(6), c CHAR(6), d BINARY(6) NOT NULL, e CHAR(6) NOT NULL, v VARCHAR(6), INDEX c CLUSTERED COLUMNSTORE)')",
	"INSERT bare VALUES (1, 0x0102, 'ab', 0x0102, 'ab', 'ab  '), (2, 0x, '', 0x, '', ''), (3, 0x010203040506, 'abcdef', 0x010203040506, 'abcdef', 'abcdef'), (4, NULL, NULL, 0x00, ' ', NULL)",
	"ALTER INDEX c ON bare REORGANIZE WITH (COMPRESS_ALL_ROW_GROUPS = ON)",
	"INSERT bare SELECT id + 10, b, c, d, e, v FROM bare",
	"CREATE TABLE seldom (id INT NOT NULL, s VARCHAR(50) SPARSE, n INT SPARSE, v VARCHAR(20))",
	"INSERT seldom VALUES (1, 'one', 11, 'x'), (2, NULL, 12, ''), (3, 'three', NULL, NULL), (4, NULL, NULL, 'y')",
	"ALTER TABLE seldom ALTER COLUMN s DROP SPARSE",
	"INSERT seldom VALUES (5, 'one', 11, 'x'), (6, NULL, 12, '')",
	"ALTER TABLE seldom DROP COLUMN n",
	"INSERT seldom VALUES (7, 'one', 'x'), (8, NULL, '')",
	// The one sparse value of a row is as long as what stands for a text kept elsewhere.
	"CREATE TABLE eight (id INT NOT NULL, v VARCHAR(20) NOT NULL, b BIGINT SPARSE, d DATETIME SPARSE)",
	"INSERT eight VALUES (1, '', 5, NULL), (2, 'x', 5, NULL), (3, '', NULL, '2020-01-01'), (4, '', 1, '2020-01-01')",
	"CREATE TABLE given (id INT NOT NULL)",
	"INSERT given VALUES (1)",
	"ALTER TABLE given ADD b VARBINARY(30) NOT NULL DEFAULT 0x010000, v VARCHAR(30) NOT NULL DEFAULT 'a  ', n NVARCHAR(30) NOT NULL DEFAULT N'a  '",
	"CREATE TABLE variants (id INT NOT NULL)",
	"INSERT variants VALUES (1)",
	"ALTER TABLE variants ADD i SQL_VARIANT NOT NULL DEFAULT CAST(1 AS INT), t SQL_VARIANT NOT NULL DEFAULT CAST(N'abc' AS NVARCHAR(30))",
	"INSERT given (id) VALUES (2)",
	"INSERT variants (id) VALUES (2)",
}

// TestBackupAltered reads tables that were altered, or were made under ANSI_PADDING off.
func TestBackupAltered(t *testing.T) {
	eachServer(t, func(t *testing.T, year, url string) {
		db, run, take := backedUp(t, url, "dbselect_backup_altered")
		for _, statement := range backupAltered {
			run(statement)
		}
		if year == "2025" {
			run("CREATE TABLE vectors (id INT NOT NULL, v VECTOR(4))")
			run("INSERT vectors VALUES (1, '[8.59765625,1,2,0]'), (2, '[0,0,0,0]'), (3, NULL)")
		}
		sameRows(t, db, "altered", take("altered", 1, "COMPRESSION"))

		run("ALTER DATABASE CURRENT ADD FILEGROUP memory CONTAINS MEMORY_OPTIMIZED_DATA")
		run("ALTER DATABASE CURRENT ADD FILE (NAME = 'memory', FILENAME = '/var/opt/mssql/data/dbselect_backup_altered_memory') TO FILEGROUP memory")
		run(`CREATE TABLE quick (id INT NOT NULL PRIMARY KEY NONCLUSTERED, v INT, a DATETIME2 GENERATED ALWAYS AS ROW START NOT NULL, b DATETIME2 GENERATED ALWAYS AS ROW END NOT NULL, PERIOD FOR SYSTEM_TIME (a, b))
			WITH (MEMORY_OPTIMIZED = ON, SYSTEM_VERSIONING = ON (HISTORY_TABLE = dbo.quick_history))`)
		run("INSERT quick (id, v) VALUES (1, 1)")
		run("UPDATE quick SET v = 2")
		d, err := bakfile.Open(t.Context(), take("memory", 1, "COMPRESSION"), bakfile.Options{})
		if err != nil {
			t.Fatal(err)
		}
		defer d.Close()
		for _, table := range d.Tables {
			// The server moves the old rows to the table some time later.
			if doubt, err := table.Doubt(t.Context()); err != nil || (doubt != "") != (table.Name == "quick_history") {
				t.Errorf("%s is in doubt: %q, %v", table.Name, doubt, err)
			}
		}

		paths := take("stripes", 2, "NO_COMPRESSION")
		if err := os.Truncate(paths[1], sizeOf(t, paths[1])-64<<10); err != nil {
			t.Fatal(err)
		}
		short, err := bakfile.Open(t.Context(), paths, bakfile.Options{})
		if err != nil {
			t.Fatal(err)
		}
		defer short.Close()
		if !short.Cut() || !short.Set.Cut {
			t.Error("a backup whose second file is cut short is whole")
		}
	})
}

func sizeOf(t *testing.T, path string) int64 {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Size()
}

func sameRows(t *testing.T, db *sql.DB, form string, paths []string) {
	t.Helper()
	d, err := bakfile.Open(t.Context(), paths, bakfile.Options{})
	if err != nil {
		t.Errorf("%s: %v", form, err)
		return
	}
	defer d.Close()
	if len(d.Tables) < 6 || len(d.Modules) != 1 {
		t.Errorf("%s: it has %d tables and %d modules", form, len(d.Tables), len(d.Modules))
	}
	for _, table := range d.Tables {
		if doubt, err := table.Doubt(t.Context()); err != nil || doubt != "" || table.Unread != "" || len(table.Left) > 0 {
			t.Errorf("%s: %s is in doubt or not read: %s %s %v %v", form, table.Name, doubt, table.Unread, table.Left, err)
			continue
		}
		want := servedRows(t, db, table)
		got, err := backupRows(t, table)
		if err != nil {
			t.Errorf("%s: %s: after %d rows: %v", form, table.Name, len(got), err)
			continue
		}
		if table.Rows != int64(len(got)) {
			t.Errorf("%s: %s counts %d rows, and has %d", form, table.Name, table.Rows, len(got))
		}
		slices.Sort(got)
		slices.Sort(want)
		if len(got) != len(want) {
			t.Errorf("%s: %s has %d rows, want %d", form, table.Name, len(got), len(want))
			continue
		}
		for i := range got {
			if got[i] != want[i] {
				t.Errorf("%s: %s has the row\n%.900s\nand not\n%.900s", form, table.Name, got[i], want[i])
				break
			}
		}
	}
}

// servedRows are a table's rows as the server has them, in the text backupRows gives them.
func servedRows(t *testing.T, db *sql.DB, table *bakfile.Table) []string {
	t.Helper()
	rows, err := askedRows(t.Context(), db, table)
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func askedRows(ctx context.Context, db *sql.DB, table *bakfile.Table) ([]string, error) {
	var list []string
	for _, c := range table.Columns {
		column := quote(c.Name)
		switch c.Base {
		case "float", "real":
			column = "CONVERT(VARCHAR(MAX), CONVERT(VARBINARY(8), " + column + "), 2)"
		case "binary", "varbinary":
			column = "CONVERT(VARCHAR(MAX), " + column + ", 2)"
		case "money", "smallmoney":
			column = "CONVERT(VARCHAR(40), " + column + ", 2)"
		case "date", "time", "datetime", "smalldatetime", "datetime2", "datetimeoffset":
			column = "CONVERT(VARCHAR(40), " + column + ", 121)"
		default:
			column = "CONVERT(NVARCHAR(MAX), " + column + ")"
		}
		list = append(list, "COALESCE("+column+", N'NULL')")
	}
	rows, err := db.QueryContext(ctx, "SELECT CONCAT("+strings.Join(list, ", N'|', ")+", N'|') FROM "+quote(table.Name))
	if err != nil {
		return nil, err
	}
	var want []string
	for rows.Next() {
		var row string
		if err := rows.Scan(&row); err != nil {
			return nil, err
		}
		want = append(want, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return want, nil
}

// backupRows are a table's rows in the text servedRows asks the server for.
func backupRows(t *testing.T, table *bakfile.Table) ([]string, error) {
	t.Helper()
	rows, err := table.Scan(t.Context(), 0)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next(t.Context()) {
		var b strings.Builder
		for i, c := range table.Columns {
			v, err := rows.Value(i)
			if err != nil {
				return out, err
			}
			switch {
			case v.Null:
				b.WriteString("NULL")
			case c.Kind == bakfile.KindInteger || c.Kind == bakfile.KindBoolean:
				b.WriteString(strconv.FormatInt(v.Integer, 10))
			case c.Base == "real":
				fmt.Fprintf(&b, "%08X", math.Float32bits(float32(v.Real)))
			case c.Kind == bakfile.KindReal:
				fmt.Fprintf(&b, "%016X", math.Float64bits(v.Real))
			case c.Kind == bakfile.KindBytes:
				b.WriteString(strings.ToUpper(hex.EncodeToString(v.Bytes)))
			default:
				b.Write(v.Bytes)
			}
			b.WriteByte('|')
		}
		out = append(out, b.String())
	}
	return out, rows.Err()
}
