//go:build integration

package sqlserver

import (
	"database/sql"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/bakfile"
)

// TestBackupRolledBack reads a backup of a database under accelerated recovery, whose pages hold what transactions wrote
// that were rolled back. The server's cleaner may have been at work, so what is in doubt is not held to, but what isn't
// has the server's own rows.
func TestBackupRolledBack(t *testing.T) {
	eachServer(t, func(t *testing.T, year, url string) {
		db, run, take := backedUp(t, url, "dbselect_undone")
		run("ALTER DATABASE CURRENT SET ACCELERATED_DATABASE_RECOVERY = ON")
		tables := map[string]string{
			"kept":    "(id INT NOT NULL PRIMARY KEY, a INT, s VARCHAR(4000))",
			"changed": "(id INT NOT NULL PRIMARY KEY, a INT, s VARCHAR(4000))",
			"deleted": "(id INT NOT NULL PRIMARY KEY, a INT, s VARCHAR(4000)) WITH (DATA_COMPRESSION = PAGE)",
			"added":   "(id INT NOT NULL, a INT, s VARCHAR(4000))",
			"part":    "(id INT NOT NULL PRIMARY KEY, a INT, s VARCHAR(4000)) WITH (DATA_COMPRESSION = ROW)",
			"moved":   "(id INT NOT NULL, a INT, s VARCHAR(4000))",
			"grouped": "(id INT NOT NULL, a INT, s VARCHAR(4000), INDEX columnar CLUSTERED COLUMNSTORE)",
			"thinned": "(id INT NOT NULL, a INT, s VARCHAR(4000), INDEX columnar CLUSTERED COLUMNSTORE)",
		}
		for name, columns := range tables {
			run("CREATE TABLE " + name + " " + columns)
			run("INSERT " + name + " SELECT TOP (20000) ROW_NUMBER() OVER (ORDER BY (SELECT 1)), 1, 'as it was' FROM sys.all_columns a CROSS JOIN sys.all_columns b")
		}
		for _, statement := range []string{
			"UPDATE kept SET s = 'changed, and kept' WHERE id % 3 = 0",
			"DELETE kept WHERE id % 7 = 0",
			"UPDATE moved SET s = REPLICATE('moved ', 300) WHERE id % 50 = 0",
			"DELETE moved WHERE id % 150 = 0",
			"UPDATE moved SET s = REPLICATE('again ', 600) WHERE id % 100 = 0",
			"UPDATE moved SET s = 'and back' WHERE id % 200 = 0",
			"BEGIN TRAN; UPDATE changed SET a = -1, s = 'never' WHERE id <= 9000; ROLLBACK",
			"BEGIN TRAN; DELETE deleted WHERE id <= 9000; ROLLBACK",
			"BEGIN TRAN; INSERT added SELECT id, -1, 'never' FROM kept WHERE id <= 9000; ROLLBACK",
			"ALTER INDEX ALL ON thinned REORGANIZE WITH (COMPRESS_ALL_ROW_GROUPS = ON)",
			"BEGIN TRAN; INSERT grouped SELECT id, -1, 'never' FROM kept WHERE id <= 9000; ROLLBACK",
			"BEGIN TRAN; DELETE thinned WHERE id <= 9000; ROLLBACK",
			"CREATE TABLE written (id INT NOT NULL PRIMARY KEY, a INT, s TEXT)",
			"INSERT written SELECT id, 1, REPLICATE(CAST('as it was ' AS VARCHAR(MAX)), 1 + id % 2000) FROM kept WHERE id <= 3000",
			// A piece of a long value is changed in its own page, and its row is left alone.
			"BEGIN TRAN; DECLARE @at BINARY(16), @id INT = 1; WHILE @id <= 3000 BEGIN SELECT @at = TEXTPTR(s) FROM written WHERE id = @id; IF @@ROWCOUNT = 1 UPDATETEXT written.s @at 3 2 'never'; SET @id += 1 END; ROLLBACK",
			"BEGIN TRAN; UPDATE part SET a = 2 WHERE id > 19000; SAVE TRAN here; UPDATE part SET a = -1 WHERE id <= 9000; ROLLBACK TRAN here; COMMIT",
		} {
			run(statement)
		}
		d, err := bakfile.Open(t.Context(), take("undone", 1, "COMPRESSION"), bakfile.Options{})
		if err != nil {
			t.Fatal(err)
		}
		defer d.Close()
		names := certain(t, db, d)
		for _, name := range []string{"kept", "moved"} {
			if slices.Contains(names, name) {
				continue
			}
			doubt, _ := d.Tables[slices.IndexFunc(d.Tables, func(t *bakfile.Table) bool { return t.Name == name })].Doubt(t.Context())
			if !strings.Contains(doubt, "while the backup was taken") {
				t.Errorf("%s is in doubt: %s", name, doubt)
			}
		}
	})
}

// TestBackupRolledBackLoad is a rolled back load of as many rows as go to a columnstore's compressed groups at once, which
// the database's own tables list.
func TestBackupRolledBackLoad(t *testing.T) {
	eachServer(t, func(t *testing.T, year, url string) {
		db, run, take := backedUp(t, url, "dbselect_undone_load")
		for _, statement := range []string{
			"ALTER DATABASE CURRENT SET ACCELERATED_DATABASE_RECOVERY = ON",
			"CREATE TABLE loaded (id INT NOT NULL, a INT, INDEX columnar CLUSTERED COLUMNSTORE)",
			"INSERT loaded VALUES (1, 1)",
			"BEGIN TRAN; INSERT loaded SELECT TOP (110000) ROW_NUMBER() OVER (ORDER BY (SELECT 1)), -1 FROM sys.all_columns a CROSS JOIN sys.all_columns b; ROLLBACK",
		} {
			run(statement)
		}
		d, err := bakfile.Open(t.Context(), take("load", 1, "COMPRESSION"), bakfile.Options{})
		if err != nil {
			t.Fatal(err)
		}
		defer d.Close()
		certain(t, db, d)
	})
}

// TestBackupRolledBackTables reads a backup whose system tables hold what was rolled back: the tables it was done to are in
// doubt, or as the server has them, and the others are certain. Where one that is missing may be the one, all are in doubt.
func TestBackupRolledBackTables(t *testing.T) {
	eachServer(t, func(t *testing.T, year, url string) {
		db, run, take := backedUp(t, url, "dbselect_undone_tables")
		for _, statement := range []string{
			"ALTER DATABASE CURRENT SET ACCELERATED_DATABASE_RECOVERY = ON",
			"CREATE PARTITION FUNCTION half (INT) AS RANGE RIGHT FOR VALUES (500)",
			"CREATE PARTITION SCHEME halves AS PARTITION half ALL TO ([PRIMARY])",
		} {
			run(statement)
		}
		changes := map[string]string{
			"kept":    "",
			"widened": "ALTER TABLE widened ADD more INT NOT NULL DEFAULT 5",
			"emptied": "TRUNCATE TABLE emptied",
			"rebuilt": "ALTER TABLE rebuilt REBUILD WITH (DATA_COMPRESSION = PAGE)",
			"indexed": "CREATE INDEX indexed_a ON indexed (a)",
			"checked": "ALTER TABLE checked ADD CONSTRAINT checked_a CHECK (a > -5)",
			"renamed": "EXEC sp_rename 'renamed', 'other'",
			"retyped": "ALTER TABLE retyped ALTER COLUMN a BIGINT",
			"parted":  "ALTER TABLE parted SWITCH PARTITION 1 TO apart PARTITION 1",
			"apart":   "",
			"grouped": "INSERT grouped SELECT n.id + 1000, 1 FROM kept n CROSS JOIN (SELECT TOP (110) id FROM kept) m",
		}
		for name := range changes {
			switch name {
			case "parted", "apart":
				run("CREATE TABLE " + name + " (id INT NOT NULL PRIMARY KEY, a INT) ON halves (id)")
			case "grouped":
				run("CREATE TABLE grouped (id INT NOT NULL, a INT, INDEX columnar CLUSTERED COLUMNSTORE)")
			default:
				run("CREATE TABLE " + name + " (id INT NOT NULL PRIMARY KEY, a INT)")
			}
			if name != "apart" {
				run("INSERT " + name + " SELECT TOP (1000) ROW_NUMBER() OVER (ORDER BY (SELECT 1)), 1 FROM sys.all_columns")
			}
		}
		var all []string
		for _, name := range slices.Sorted(maps.Keys(changes)) {
			if change := changes[name]; change != "" {
				all = append(all, change)
				run("BEGIN TRAN; " + change + "; ROLLBACK")
			}
		}
		read := func(form string) (names []string, listed int) {
			d, err := bakfile.Open(t.Context(), take(form, 1, "COMPRESSION"), bakfile.Options{})
			if err != nil {
				t.Fatal(err)
			}
			defer d.Close()
			return certain(t, db, d), len(d.Tables)
		}
		if names, _ := read("altered"); !slices.Contains(names, "kept") {
			t.Errorf("certain are only %v", names)
		}
		// A small transaction's changes are put back at once, and these are left.
		run("BEGIN TRAN; " + strings.Join(all, "; ") + "; ROLLBACK")
		if names, _ := read("together"); !slices.Contains(names, "kept") {
			t.Errorf("after one transaction, certain are only %v", names)
		}
		run("BEGIN TRAN; DROP TABLE checked; ALTER TABLE rebuilt REBUILD; ALTER TABLE indexed REBUILD; ROLLBACK")
		if names, listed := read("dropped"); listed < len(changes) && len(names) > 0 {
			t.Errorf("%d tables are listed of %d, and certain are %v", listed, len(changes), names)
		} else {
			t.Logf("%d tables are listed of %d", listed, len(changes))
		}
	})
}

// certain holds each table of a backup that is not in doubt to the server's own rows, and gives how many there are.
func certain(t *testing.T, db *sql.DB, d *bakfile.Database) (names []string) {
	t.Helper()
	for _, table := range d.Tables {
		doubt, err := table.Doubt(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if doubt != "" {
			t.Logf("%s is in doubt: %s", table.Name, doubt)
			continue
		}
		names = append(names, table.Name)
		got, err := backupRows(t, table)
		if err != nil {
			t.Errorf("%s: %v", table.Name, err)
			continue
		}
		want := servedRows(t, db, table)
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("%s has %d rows and the server %d, or others, and it is not in doubt", table.Name, len(got), len(want))
		}
	}
	return names
}
