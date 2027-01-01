//go:build integration

package sqlserver

import (
	"context"
	"database/sql"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MicahParks/dbselect/internal/bakfile"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// loadKinds are the tables of each kind whose rows are changed: one while the backup is taken, and one only before.
var loadKinds = map[string]string{
	"plain":  "(id INT NOT NULL PRIMARY KEY, a INT, s VARCHAR(400))",
	"rowed":  "(id INT NOT NULL PRIMARY KEY, a INT, s VARCHAR(400)) WITH (DATA_COMPRESSION = ROW)",
	"paged":  "(id INT NOT NULL PRIMARY KEY, a INT, s VARCHAR(400)) WITH (DATA_COMPRESSION = PAGE)",
	"heap":   "(id INT NOT NULL PRIMARY KEY NONCLUSTERED, a INT, s VARCHAR(4000))",
	"loose":  "(id INT NOT NULL, a INT, s VARCHAR(400), INDEX loose CLUSTERED (a))",
	"long":   "(id INT NOT NULL PRIMARY KEY, a INT, s VARCHAR(400), big VARCHAR(MAX), wide VARCHAR(8000), wider VARCHAR(8000))",
	"column": "(id INT NOT NULL, a INT, s VARCHAR(400), INDEX all_of_it CLUSTERED COLUMNSTORE)",
	"seldom": "(id INT NOT NULL PRIMARY KEY, a INT, s VARCHAR(400) SPARSE)",
	"bulk":   "(id INT NOT NULL, a INT, s VARCHAR(4000))",
	"tight":  "(id INT NOT NULL PRIMARY KEY NONCLUSTERED, a INT, s VARCHAR(4000)) WITH (DATA_COMPRESSION = PAGE)",
	"ages":   "(id INT NOT NULL, a INT, s VARCHAR(400), INDEX ages CLUSTERED (id) ON thirds (id))",
}

const loadRows = 6000

type loader struct {
	db   *sql.DB
	next atomic.Int64
}

// change is a few statements that change rows of a table.
func (l *loader) change(r *rand.Rand, kind, table string) string {
	most := 40
	if r.IntN(4) == 0 {
		// Enough that a rollback is left to the cleaner.
		most = 3000
	}
	many := 1 + r.IntN(most)
	if kind == "long" {
		many = 1 + many/40
	}
	from := 1 + r.IntN(loadRows)
	where := fmt.Sprintf(" WHERE id BETWEEN %d AND %d", from, from+many)
	text := fmt.Sprintf("REPLICATE('%c', %d)", 'a'+r.IntN(26), r.IntN(300))
	if strings.Contains("heap bulk tight", kind) && r.IntN(3) == 0 {
		text = "CAST(CRYPT_GEN_RANDOM(1500) AS VARCHAR(4000))"
	}
	switch r.IntN(6) {
	case 0:
		return "DELETE " + table + where
	case 1, 2:
		first := l.next.Add(int64(many)) - int64(many)
		return fmt.Sprintf("INSERT %s (id, a, s) SELECT %d + i, i, %s FROM numbers WHERE i <= %d", table, first, text, many)
	case 3:
		switch {
		case kind == "bulk":
			// Its pages are written with no record of each row in the log.
			return fmt.Sprintf("INSERT %s WITH (TABLOCK) (id, a, s) SELECT i, %d, %s FROM numbers WHERE i <= %d", table, from, text, many)
		case kind == "column" && r.IntN(8) == 0:
			// As many as go to a compressed group at once.
			return fmt.Sprintf("DELETE %s WHERE id > 100000; INSERT %[1]s (id, a, s) SELECT 100000 * n.i + m.i, m.i, 'many' FROM numbers m CROSS JOIN numbers n WHERE m.i <= 17100 AND n.i <= 6", table)
		case kind == "long":
			return "UPDATE " + table + [...]string{
				" SET big.WRITE('" + strings.Repeat("Z", 1+r.IntN(40)) + "', 9, 5)", " SET big = REPLICATE(CAST('n' AS VARCHAR(MAX)), 9000 + id)", " SET big = NULL", " SET wide = REPLICATE('w', 5000), wider = REPLICATE('v', 4000)", " SET big = 'short'",
			}[r.IntN(5)] + where + " AND (big IS NULL OR LEN(big) > 50)"
		}
	}
	return "UPDATE " + table + " SET a = a + 1, s = " + text + where
}

// begun is a batch that changes a table in a transaction, and may roll a part of it back. It leaves the transaction open.
func (l *loader) begun(r *rand.Rand, kind, table string) string {
	var b strings.Builder
	b.WriteString("BEGIN TRAN; ")
	some := func() {
		for range 1 + r.IntN(3) {
			b.WriteString(l.change(r, kind, table) + "; ")
		}
	}
	some()
	for range r.IntN(3) {
		b.WriteString("SAVE TRAN part; ")
		some()
		if r.IntN(2) == 0 {
			b.WriteString("ROLLBACK TRAN part; ")
			if r.IntN(2) == 0 {
				some()
			}
		}
	}
	return b.String()
}

// transaction is begun's, and then kept or rolled back.
func (l *loader) transaction(r *rand.Rand, kind, table string) string {
	if r.IntN(3) == 0 {
		return l.begun(r, kind, table) + "ROLLBACK"
	}
	return l.begun(r, kind, table) + "COMMIT"
}

// undoneStatement changes what tables there are, or how one is stored, in a transaction that is rolled back.
func undoneStatement(r *rand.Rand) string {
	return [...]string{
		"TRUNCATE TABLE still_plain", "ALTER TABLE still_paged ADD more INT NOT NULL DEFAULT 5", "CREATE TABLE never (i INT); INSERT never VALUES (1)", "ALTER TABLE still_heap REBUILD",
		"DROP TABLE still_loose; ALTER TABLE still_heap REBUILD", "CREATE INDEX still_a ON still_rowed (a)", "ALTER TABLE still_seldom ALTER COLUMN a BIGINT", "EXEC sp_rename 'still_tight', 'other'; ALTER TABLE still_heap REBUILD",
		"ALTER TABLE still_ages SWITCH PARTITION 1 TO still_aged PARTITION 1; ALTER TABLE still_heap REBUILD", "ALTER INDEX ALL ON still_long REBUILD",
	}[r.IntN(10)]
}

// upkeep makes a table or its indexes anew, as a server's nightly jobs do.
func upkeep(r *rand.Rand, kind, table string) string {
	if kind == "heap" || kind == "bulk" || kind == "tight" {
		return "ALTER TABLE " + table + " REBUILD"
	}
	if kind == "column" {
		return "ALTER INDEX ALL ON " + table + " REORGANIZE WITH (COMPRESS_ALL_ROW_GROUPS = ON)"
	}
	return "ALTER INDEX ALL ON " + table + [...]string{" REBUILD", " REBUILD WITH (ONLINE = ON)", " REORGANIZE"}[r.IntN(3)]
}

// run runs a batch on a connection of its own. Two that wait for each other are ended by the server.
func (l *loader) run(ctx context.Context, batch string) {
	c, err := l.db.Conn(ctx)
	if err != nil {
		return
	}
	defer c.Close()
	_, _ = c.ExecContext(ctx, "SET XACT_ABORT OFF; SET LOCK_TIMEOUT 3000; "+batch)
	_, _ = c.ExecContext(context.WithoutCancel(ctx), "IF @@TRANCOUNT > 0 ROLLBACK")
}

// TestBackupUnderLoad takes backups of a database that is written to, with rows of transactions that were rolled back in
// its pages, and holds each table that is not in doubt to what RESTORE makes of it. DBSELECT_BACKUP_ROUNDS is how many:
// it loads the server, so it is not one of the suite's. DBSELECT_BACKUP_RECOVERY is OFF for a database without accelerated
// recovery.
func TestBackupUnderLoad(t *testing.T) {
	rounds, _ := strconv.Atoi(os.Getenv("DBSELECT_BACKUP_ROUNDS"))
	if rounds == 0 {
		t.Skip("DBSELECT_BACKUP_ROUNDS is not set")
	}
	recovery := os.Getenv("DBSELECT_BACKUP_RECOVERY")
	if recovery == "" {
		recovery = "ON"
	}
	eachServer(t, func(t *testing.T, year, url string) {
		name := "dbselect_load"
		to := func(database string) string {
			return strings.Replace(enginetest.As(t, url, "sa", "Dbselect-sa-1"), "database=dbselect", "database="+database, 1)
		}
		open := func(database string) *sql.DB {
			db, err := sql.Open("sqlserver", to(database))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = db.Close() })
			return db
		}
		admin := open("master")
		run := func(db *sql.DB, statement string) {
			t.Helper()
			if _, err := db.ExecContext(t.Context(), statement); err != nil {
				t.Fatalf("%.200s: %v", statement, err)
			}
		}
		drop := func(database string) string {
			return "IF DATABASEPROPERTYEX('" + database + "', 'Status') = 'ONLINE' ALTER DATABASE " + database + " SET SINGLE_USER WITH ROLLBACK IMMEDIATE; DROP DATABASE IF EXISTS " + database
		}
		run(admin, drop(name))
		run(admin, "CREATE DATABASE "+name)
		t.Cleanup(func() {
			for _, database := range []string{name, name + "_restored"} {
				_, _ = admin.ExecContext(context.Background(), drop(database))
			}
		})
		run(admin, "ALTER DATABASE "+name+" SET RECOVERY SIMPLE, ACCELERATED_DATABASE_RECOVERY = "+recovery)
		l := &loader{db: open(name)}
		// Changing how the database keeps versions ends every session in it.
		l.db.SetMaxIdleConns(-1)
		l.next.Store(1 << 20)
		run(l.db, "CREATE PARTITION FUNCTION third (INT) AS RANGE RIGHT FOR VALUES (2000, 4000, 1000000)")
		run(l.db, "CREATE PARTITION SCHEME thirds AS PARTITION third ALL TO ([PRIMARY])")
		run(l.db, "CREATE TABLE numbers (i INT NOT NULL PRIMARY KEY)")
		run(l.db, "INSERT numbers SELECT TOP (20000) ROW_NUMBER() OVER (ORDER BY (SELECT 1)) FROM sys.all_columns a CROSS JOIN sys.all_columns b")
		run(l.db, "CREATE TABLE filler (id INT NOT NULL PRIMARY KEY, fill CHAR(8000) NOT NULL DEFAULT 'wide')")
		run(l.db, "INSERT filler (id) SELECT i FROM numbers WHERE i <= 5000")
		kinds := slices.Sorted(maps.Keys(loadKinds))
		for _, kind := range kinds {
			for _, table := range []string{"busy_" + kind, "still_" + kind} {
				run(l.db, "CREATE TABLE "+table+" "+loadKinds[kind])
				run(l.db, "INSERT "+table+" (id, a, s) SELECT i, i, REPLICATE('x', i % 90) FROM numbers WHERE i <= "+strconv.Itoa(loadRows))
				if kind == "long" {
					run(l.db, "UPDATE "+table+" SET big = REPLICATE(CAST('m' AS VARCHAR(MAX)), 20000), wide = REPLICATE('w', 3000) WHERE id % 20 = 0")
				}
			}
		}
		run(l.db, "CREATE TABLE still_aged "+loadKinds["ages"])
		seed := rand.Uint64()
		t.Logf("seed %d", seed)
		r := rand.New(rand.NewPCG(seed, 1))
		held := t.TempDir()
		there := "/var/opt/mssql/data/" + name + ".bak"
		certain, doubted := map[string]int{}, map[string]int{}
		var left, differential, turnedOff, long int
		for round := range rounds {
			if round%10 == 0 {
				run(admin, "ALTER DATABASE "+name+" SET READ_COMMITTED_SNAPSHOT "+[...]string{"ON", "OFF"}[r.IntN(2)]+" WITH ROLLBACK IMMEDIATE")
				if year == "2025" && recovery == "ON" {
					run(admin, "ALTER DATABASE "+name+" SET OPTIMIZED_LOCKING = "+[...]string{"ON", "OFF"}[r.IntN(2)]+" WITH ROLLBACK IMMEDIATE")
				}
			}
			if round%4 == 3 {
				// The tables stay small, or each round takes longer than the last.
				for _, kind := range kinds {
					run(l.db, "DELETE busy_"+kind+" WHERE id > 1000000")
					run(l.db, "DELETE still_"+kind+" WHERE id > 1000000")
				}
				run(l.db, "TRUNCATE TABLE busy_bulk; TRUNCATE TABLE still_bulk")
			}
			for _, kind := range kinds {
				for range r.IntN(3) {
					l.run(t.Context(), l.transaction(r, kind, "still_"+kind))
				}
				if r.IntN(12) == 0 {
					l.run(t.Context(), upkeep(r, kind, "still_"+kind))
				}
			}
			if r.IntN(5) == 0 {
				l.run(t.Context(), "BEGIN TRAN; "+undoneStatement(r)+"; ROLLBACK")
			}
			off := recovery == "ON" && r.IntN(10) == 0
			if off {
				turnedOff++
				if year == "2025" {
					run(admin, "ALTER DATABASE "+name+" SET OPTIMIZED_LOCKING = OFF WITH ROLLBACK IMMEDIATE")
				}
				run(admin, "ALTER DATABASE "+name+" SET ACCELERATED_DATABASE_RECOVERY = OFF WITH ROLLBACK IMMEDIATE")
			}
			loading, stop := context.WithCancel(t.Context())
			var wg sync.WaitGroup
			if r.IntN(6) == 0 {
				// It runs all through the backup, and the log has nothing of what it did before.
				kind := kinds[r.IntN(len(kinds))]
				batch := l.begun(r, kind, "still_"+kind)
				if r.IntN(4) == 0 {
					batch = "BEGIN TRAN; " + undoneStatement(r) + "; "
				}
				wg.Go(func() { l.run(loading, batch+"WAITFOR DELAY '00:02:00'; ROLLBACK") })
				time.Sleep(3 * time.Second)
				run(l.db, "CHECKPOINT")
				long++
			}
			for range r.IntN(6) {
				own := rand.New(rand.NewPCG(r.Uint64(), 1))
				wg.Go(func() {
					for loading.Err() == nil {
						kind := kinds[own.IntN(len(kinds))]
						if own.IntN(120) == 0 {
							l.run(loading, upkeep(own, kind, "busy_"+kind))
							continue
						}
						l.run(loading, l.transaction(own, kind, "busy_"+kind))
					}
				})
			}
			time.Sleep(time.Duration(r.IntN(300)) * time.Millisecond)
			taken := " WITH INIT, FORMAT, COMPRESSION, BUFFERCOUNT = 2, MAXTRANSFERSIZE = 65536"
			files := []string{there}
			run(l.db, "BACKUP DATABASE "+name+" TO DISK = '"+there+"'"+taken)
			if r.IntN(4) == 0 {
				kind := kinds[r.IntN(len(kinds))]
				l.run(t.Context(), l.transaction(r, kind, "still_"+kind))
				files = append(files, there+".diff")
				run(l.db, "BACKUP DATABASE "+name+" TO DISK = '"+files[1]+"'"+taken+", DIFFERENTIAL")
				differential++
			}
			stop()
			wg.Wait()
			if off {
				run(admin, "ALTER DATABASE "+name+" SET ACCELERATED_DATABASE_RECOVERY = ON WITH ROLLBACK IMMEDIATE")
			}
			run(admin, drop(name+"_restored"))
			paths := make([]string, len(files))
			for i, file := range files {
				var b []byte
				if err := admin.QueryRowContext(t.Context(), "SELECT BulkColumn FROM OPENROWSET(BULK '"+file+"', SINGLE_BLOB) f").Scan(&b); err != nil {
					t.Fatal(err)
				}
				paths[i] = filepath.Join(held, filepath.Base(file))
				if err := os.WriteFile(paths[i], b, 0o600); err != nil {
					t.Fatal(err)
				}
				with := "RECOVERY"
				if i < len(files)-1 {
					with = "NORECOVERY"
				}
				run(admin, "RESTORE DATABASE "+name+"_restored FROM DISK = '"+file+"' WITH "+with+", REPLACE, MOVE '"+name+"' TO '/var/opt/mssql/data/"+name+"_restored.mdf', MOVE '"+name+"_log' TO '/var/opt/mssql/data/"+name+"_restored.ldf'")
			}
			restored, err := sql.Open("sqlserver", to(name+"_restored"))
			if err != nil {
				t.Fatal(err)
			}
			func() {
				defer func() { _ = restored.Close() }()
				d, err := bakfile.Open(t.Context(), paths, bakfile.Options{})
				if err != nil {
					t.Errorf("round %d: %v", round, err)
					return
				}
				defer d.Close()
				for _, table := range d.Tables {
					if table.Name == "numbers" || table.Name == "filler" {
						continue
					}
					doubt, err := table.Doubt(t.Context())
					if err != nil {
						t.Fatal(err)
					}
					if doubt != "" {
						doubted[doubt]++
						continue
					}
					certain[table.Name]++
					want, err := askedRows(t.Context(), restored, table)
					if err != nil {
						t.Errorf("round %d: %s is not in doubt, and is not as it is restored: %v", round, table.Name, err)
						continue
					}
					got, err := backupRows(t, table)
					slices.Sort(got)
					slices.Sort(want)
					if err != nil || !slices.Equal(got, want) {
						t.Errorf("round %d: %s is not in doubt, and has %d rows, not %d, or others: %v", round, table.Name, len(got), len(want), err)
						if keep := os.Getenv("DBSELECT_BACKUP_KEEP"); keep != "" {
							for i, path := range paths {
								_ = exec.Command("cp", path, filepath.Join(keep, fmt.Sprintf("wrong-%s-%d-%d.bak", year, round, i))).Run()
							}
						}
					}
				}
			}()
			var aborted int
			_ = l.db.QueryRowContext(t.Context(), "SELECT current_aborted_transaction_count FROM sys.dm_tran_persistent_version_store_stats WHERE database_id = DB_ID()").Scan(&aborted)
			left += aborted
			if round%10 == 9 || round == rounds-1 {
				t.Logf("%s, %d rounds, %d of them differential, %d with recovery turned off, and %d beside a long transaction: certain %v, in doubt %v, and %d transactions rolled back and not cleaned in all", year, round+1, differential, turnedOff, long, certain, doubted, left)
			}
		}
	})
}
