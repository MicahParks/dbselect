//go:build integration

package sqlserver

import (
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/bakfile"
)

// TestBackupInMemory holds what a backup says of memory-optimized tables: whether a restore would have their rows.
func TestBackupInMemory(t *testing.T) {
	eachServer(t, func(t *testing.T, year, url string) {
		_, run, take := backedUp(t, url, "dbselect_memory")
		for _, statement := range []string{
			"ALTER DATABASE CURRENT ADD FILEGROUP memory CONTAINS MEMORY_OPTIMIZED_DATA",
			"ALTER DATABASE CURRENT ADD FILE (NAME = 'memory', FILENAME = '/var/opt/mssql/data/dbselect_memory_files') TO FILEGROUP memory",
			"CREATE TABLE durable (id INT NOT NULL PRIMARY KEY NONCLUSTERED) WITH (MEMORY_OPTIMIZED = ON, DURABILITY = SCHEMA_AND_DATA)",
			"CREATE TABLE passing (id INT NOT NULL PRIMARY KEY NONCLUSTERED) WITH (MEMORY_OPTIMIZED = ON, DURABILITY = SCHEMA_ONLY)",
			"CREATE TABLE usual (id INT NOT NULL PRIMARY KEY)",
			"INSERT durable VALUES (1)", "INSERT passing VALUES (1)", "INSERT usual VALUES (1)",
		} {
			run(statement)
		}
		d, err := bakfile.Open(t.Context(), take("memory", 1, "COMPRESSION"), bakfile.Options{})
		if err != nil {
			t.Fatal(err)
		}
		defer d.Close()
		want := map[string]string{"durable": "Restore the backup to a SQL Server", "passing": "a restore makes it empty", "usual": ""}
		for _, table := range d.Tables {
			if says := want[table.Name]; (says == "") != (table.Unread == "") || !strings.Contains(table.Unread, says) {
				t.Errorf("%s: %q does not say %q", table.Name, table.Unread, says)
			}
		}
		if len(d.Tables) != len(want) {
			t.Errorf("%d tables are listed", len(d.Tables))
		}
	})
}
