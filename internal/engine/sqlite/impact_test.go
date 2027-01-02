package sqlite

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	et "github.com/MicahParks/dbselect/internal/engine/enginetest"
)

var impactSetup = []string{
	"CREATE TABLE parent (id INTEGER PRIMARY KEY)",
	"CREATE TABLE t (id INTEGER PRIMARY KEY, email TEXT, qty INTEGER, keyed INTEGER, parent_id INTEGER, pad TEXT, CONSTRAINT positive CHECK (qty > 0))",
	"INSERT INTO parent VALUES (1)",
	"WITH RECURSIVE n (i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 5000) INSERT INTO t SELECT i, 'e', i, i, 1, printf('%0200d', i) FROM n",
	"CREATE INDEX t_keyed ON t (keyed)",
	"CREATE TRIGGER touch BEFORE DELETE ON t BEGIN SELECT 1; END",
	"CREATE VIEW v AS SELECT id FROM t",
}

var impactCases = map[string]et.ImpactCase{
	"add a column":               {Change: et.AddColumn("x", "INTEGER", "", true)},
	"add a column of a constant": {Change: et.AddColumn("x", "varchar(20)", "'x'", false)},
	"add a checked column":       {Change: et.AddColumn("x", "INTEGER CHECK (x > 0)", "5", true), Unknown: true},
	"drop a column":              {Change: dbselectv1.TableChange_builder{DropColumn: new("email")}.Build()},
	"drop an indexed column":     {Change: dbselectv1.TableChange_builder{DropColumn: new("keyed")}.Build()},
	"rename a column":            {Change: et.RenameColumn("email", "z")},
	"change a type":              {Change: et.Retype("email", "INTEGER")},
	"set NOT NULL":               {Change: et.SetNullable("email", false)},
	"set a default":              {Change: et.SetDefault("email", "'x'")},
	"add a unique key":           {Change: et.AddKey(dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE, "", "qty")},
	"add a check":                {Change: et.AddCheck("more", "qty > 0")},
	"add a foreign key":          {Change: et.AddForeignKey("", "parent_id", "main", "parent", "id")},
	"drop a check":               {Change: et.DropConstraint(dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK, "positive")},
	"add an index":               {Change: et.AddIndex("", false, "qty")},
	"add a unique index":         {Change: et.AddIndex("t_uni", true, "qty")},
	"drop an index":              {Setup: []string{"CREATE INDEX t_pad ON t (pad)"}, Change: dbselectv1.TableChange_builder{DropIndex: new("t_pad")}.Build()},
	"rename the table":           {Change: dbselectv1.TableChange_builder{RenameTable: new("z")}.Build()},
	"add a trigger":              {Change: dbselectv1.TableChange_builder{AddTrigger: new("CREATE TRIGGER z BEFORE DELETE ON t BEGIN SELECT 1; END")}.Build()},
	"drop a trigger":             {Change: dbselectv1.TableChange_builder{DropTrigger: new("touch")}.Build()},
	"replace a trigger":          {Change: et.ReplaceTrigger("touch", "CREATE TRIGGER touch BEFORE DELETE ON t BEGIN SELECT 1; END")},
	"drop the table":             {},
	"change a view":              {Table: "v", Change: dbselectv1.TableChange_builder{SetViewQuery: new("SELECT id FROM t WHERE id > 1")}.Build()},
}

// TestImpact makes each change in a transaction, in WAL mode and out of it, and before it is committed has another
// connection read and write. In WAL mode the log's size is the pages it wrote, and the count of bytes read that the
// system keeps of its process, where it keeps one, says whether it read the table.
func TestImpact(t *testing.T) {
	made := filepath.Join(t.TempDir(), "made.db")
	if err := os.WriteFile(made, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	setup := open(t, made, false)
	for _, s := range impactSetup {
		if _, err := setup.db.ExecContext(t.Context(), s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	setup.Close()
	fresh, err := os.ReadFile(made)
	if err != nil {
		t.Fatal(err)
	}
	for _, journal := range []string{"wal", "delete"} {
		for name, c := range impactCases {
			t.Run(journal+": "+name, func(t *testing.T) {
				if c.Table == "" {
					c.Table = "t"
				}
				file := filepath.Join(t.TempDir(), "impact.db")
				if err := os.WriteFile(file, fresh, 0o600); err != nil {
					t.Fatal(err)
				}
				db := open(t, file, false)
				if _, err := db.db.ExecContext(t.Context(), "PRAGMA journal_mode = "+journal); err != nil {
					t.Fatal(err)
				}
				for _, s := range c.Setup {
					if _, err := db.db.ExecContext(t.Context(), s); err != nil {
						t.Fatal(err)
					}
				}
				table := et.Judge(t, db, "main", c.Table, c.Change)
				if table.GetFileSizeBytes() < 1<<20 || table.HasEstimatedRows() || table.HasSizeBytes() {
					t.Errorf("the size read is %v", table)
				}
				impact := table.GetChanges()[0]
				c.Gentle = journal == "delete" && !engine.Harmless(impact)
				et.CheckImpact(t, c, impact, measureImpact(t, db, open(t, file, false), file, journal, et.Plan(t, db, "main", c), impact))
			})
		}
	}
}

// bytesRead counts what the process that runs a connection's statements has read: this one, or the connection's shell.
func bytesRead(t *testing.T, conn *sql.Conn) (int64, bool) {
	t.Helper()
	process := "self"
	far(conn, func(f *farConn) { process = strconv.Itoa(f.s.pid) })
	counted, err := os.ReadFile("/proc/" + process + "/io")
	if err != nil {
		return 0, false
	}
	var read int64
	if _, err := fmt.Sscanf(string(counted), "rchar: %d", &read); err != nil {
		t.Fatal(err)
	}
	return read, true
}

func measureImpact(t *testing.T, db, other *DB, file, journal string, stmts []engine.Statement, impact *dbselectv1.ChangeImpact) et.Measured {
	t.Helper()
	conn, err := db.db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	run := func(s string) {
		t.Helper()
		if _, err := conn.ExecContext(t.Context(), s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	framed := func(st engine.Statement) bool { return st.SQL == foreignKeysOff || st.SQL == foreignKeysOn }
	rebuilt := slices.ContainsFunc(stmts, framed)
	if journal == "wal" {
		run("PRAGMA wal_checkpoint(TRUNCATE)")
	}
	whole, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	// A cache smaller than the change stands for a table larger than the cache.
	run("PRAGMA cache_size = 5")
	run("PRAGMA shrink_memory")
	if rebuilt {
		run(foreignKeysOff)
	}
	tx, err := conn.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	before, counts := bytesRead(t, conn)
	for _, st := range stmts {
		if !framed(st) {
			if err := runDDL(t.Context(), tx, st.SQL); err != nil {
				t.Fatalf("%s: %v", st.SQL, err)
			}
		}
	}
	after, _ := bytesRead(t, conn)
	blocked := func(s string) bool {
		probe, err := other.db.Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = probe.Close() }()
		if _, err := probe.ExecContext(t.Context(), "PRAGMA busy_timeout = 0"); err != nil {
			t.Fatal(err)
		}
		_, err = probe.ExecContext(t.Context(), s)
		if err != nil && !strings.Contains(strings.ToLower(err.Error()), "lock") {
			t.Fatalf("%s: %v", s, err)
		}
		return err != nil
	}
	got := et.Measured{Blocking: dbselectv1.Blocking_BLOCKING_NONE, Work: dbselectv1.TableWork_TABLE_WORK_NONE}
	switch reads, writes := blocked("SELECT id FROM parent"), blocked("DELETE FROM parent WHERE id = 5"); {
	case reads && writes:
		got.Blocking = blocksAll
	case writes:
		got.Blocking = blocksWrites
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if journal != "wal" || !counts {
		got.Work = impact.GetWork()
		if got.Work == indexes {
			got.Work = dbselectv1.TableWork_TABLE_WORK_SCAN
		}
		return got
	}
	log, err := os.Stat(file + "-wal")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("a file of %d KB, %d KB read, %d KB written", whole.Size()>>10, (after-before)>>10, log.Size()>>10)
	switch {
	case log.Size() > whole.Size()*8/10:
		got.Work = rewrites
	// The index dropped is nearly as large as its table.
	case after-before > whole.Size()*4/10:
		got.Work = dbselectv1.TableWork_TABLE_WORK_SCAN
	}
	return got
}

// TestAssessSchema holds a schema's changes to their places: a table the changes make is left out, each impact names
// the change it is of, and a rebuild's statements are all on the change that does the most.
func TestAssessSchema(t *testing.T) {
	db, _ := prepared(t)
	alter := func(table string, change *dbselectv1.TableChange) *dbselectv1.SchemaChange {
		return dbselectv1.SchemaChange_builder{AlterTable: dbselectv1.TableChanges_builder{Name: new(table), Changes: []*dbselectv1.TableChange{change}}.Build()}.Build()
	}
	for _, s := range []string{"CREATE TABLE impact (id INTEGER PRIMARY KEY, qty INTEGER)", "CREATE TABLE gone (id INTEGER PRIMARY KEY)"} {
		if _, err := db.db.ExecContext(t.Context(), s); err != nil {
			t.Fatal(err)
		}
	}
	changes := []*dbselectv1.SchemaChange{
		dbselectv1.SchemaChange_builder{CreateTable: dbselectv1.NewTable_builder{Name: new("made"), Table: dbselectv1.TableSpec_builder{
			Columns: []*dbselectv1.ColumnSpec{dbselectv1.ColumnSpec_builder{Name: new("id"), DataType: new("INTEGER")}.Build()},
		}.Build()}.Build()}.Build(),
		alter("made", et.AddIndex("", false, "id")),
		alter("impact", et.AddColumn("x", "INTEGER", "", true)),
		alter("impact", et.Retype("qty", "TEXT")),
		dbselectv1.SchemaChange_builder{DropTable: new("gone")}.Build(),
	}
	for _, asListed := range []bool{false, true} {
		tables, err := engine.AssessSchema(t.Context(), db, "main", changes, asListed)
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(tables, func(t *dbselectv1.TableImpact) bool { return t.GetName() == "gone" })
		if len(tables) != 2 || i < 0 {
			t.Fatalf("the tables are %v", tables)
		}
		drop := tables[i].GetChanges()
		if len(drop) != 1 || drop[0].GetChange() != "drop the table" || drop[0].GetChangeIndex() != 4 || drop[0].GetWork() != scans || !slices.Equal(drop[0].GetStatements(), []string{`DROP TABLE "main"."gone";`}) {
			t.Errorf("the drop is %v", drop)
		}
		tables = slices.Delete(tables, i, i+1)
		if tables[0].GetName() != "impact" || !tables[0].GetSmall() || len(tables[0].GetChanges()) != 2 {
			t.Fatalf("the tables are %v", tables)
		}
		for _, c := range tables[0].GetChanges() {
			switch c.GetChangeIndex() {
			case 2:
				if !engine.Harmless(c) || len(c.GetStatements()) > 0 || c.GetChange() != "add column x" {
					t.Errorf("the added column is %v", c)
				}
			case 3:
				if c.GetWork() != rewrites || len(c.GetStatements()) < 4 {
					t.Errorf("the new type is %v", c)
				}
			default:
				t.Errorf("an impact of change %d", c.GetChangeIndex())
			}
		}
	}
	if _, err := engine.AssessSchema(t.Context(), db, "main", []*dbselectv1.SchemaChange{alter("absent", et.AddIndex("", false, "id"))}, true); err == nil {
		t.Error("a table that is not there was assessed")
	}
}
