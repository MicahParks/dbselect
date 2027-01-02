package sqlserver

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/golang-sql/sqlexp"
	mssql "github.com/microsoft/go-mssqldb"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	et "github.com/MicahParks/dbselect/internal/engine/enginetest"
)

const (
	primaryKey = dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY
	uniqueKey  = dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE
	foreignKey = dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY
	checkKind  = dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK
)

var impactDrop = []string{
	"DROP VIEW IF EXISTS impact.v",
	"DROP TABLE IF EXISTS impact.large, impact.t, impact.heap, impact.other, impact.temporary, impact.squeezed, impact.wide, impact.parent",
}

var impactSetup = append(impactDrop[:2:2],
	"IF SCHEMA_ID('impact') IS NULL EXEC('CREATE SCHEMA impact')",
	"CREATE TABLE impact.parent (id INT PRIMARY KEY)",
	`CREATE TABLE impact.t (id INT NOT NULL CONSTRAINT t_pk PRIMARY KEY, email VARCHAR(50), note NVARCHAR(50), qty INT, nn INT NOT NULL, parent_id INT,
		code VARCHAR(20) CONSTRAINT t_code CHECK (code <> ''), amount DECIMAL(10, 2), at DATETIME2(3), pad CHAR(200) NOT NULL DEFAULT 'x', keyed VARCHAR(50),
		fk INT CONSTRAINT t_fk REFERENCES impact.parent (id), defaulted INT NOT NULL DEFAULT 1, free VARCHAR(MAX), sorted VARCHAR(20) COLLATE Latin1_General_BIN2,
		CONSTRAINT t_uni UNIQUE (nn))`,
	"CREATE TABLE impact.heap (id INT NOT NULL, maybe INT, pad CHAR(200) NOT NULL DEFAULT 'x')",
	"CREATE TABLE impact.other (id INT NOT NULL CONSTRAINT other_pk PRIMARY KEY NONCLUSTERED, pad CHAR(200) NOT NULL DEFAULT 'x')",
	"CREATE TABLE impact.squeezed (id INT NOT NULL PRIMARY KEY, qty INT) WITH (DATA_COMPRESSION = ROW)",
	"CREATE TABLE impact.wide (id INT NOT NULL PRIMARY KEY, a VARCHAR(4000), b VARCHAR(4000))",
	"INSERT INTO impact.parent SELECT TOP 10000 ROW_NUMBER() OVER (ORDER BY (SELECT 1)) FROM sys.all_columns a CROSS JOIN sys.all_columns b",
	"INSERT INTO impact.t (id, email, note, qty, nn, parent_id, code, amount, at, keyed) SELECT id, 'e', N'n', id, id, id, 'c', 1, SYSDATETIME(), 'k' FROM impact.parent",
	"INSERT INTO impact.heap (id, maybe) SELECT id, id FROM impact.parent",
	"INSERT INTO impact.other (id) SELECT id FROM impact.parent",
	"CREATE INDEX t_keyed ON impact.t (keyed)",
	"CREATE TRIGGER impact.t_touch ON impact.t AFTER DELETE AS RETURN",
	"CREATE VIEW impact.v AS SELECT id FROM impact.parent",
)

// largeSetup makes a table of far more pages than the catalog's that a statement reads.
var largeSetup = []string{
	"DROP TABLE IF EXISTS impact.large",
	"CREATE TABLE impact.large (id INT NOT NULL CONSTRAINT large_pk PRIMARY KEY, pad CHAR(200) NOT NULL DEFAULT 'x')",
	"INSERT INTO impact.large (id) SELECT TOP 100000 ROW_NUMBER() OVER (ORDER BY (SELECT 1)) FROM sys.all_columns a CROSS JOIN sys.all_columns b",
}

var impactCases = map[string]et.ImpactCase{
	"add a column":                       {Change: et.AddColumn("x", "INT", "", true)},
	"add a column that takes NULL":       {Change: et.AddColumn("x", "uniqueidentifier", "newid()", true)},
	"add a column of a constant":         {Change: et.AddColumn("x", "decimal(10, 2)", "5", false)},
	"add a column of now":                {Change: et.AddColumn("x", "datetime2", "sysdatetime()", false)},
	"add a column of random UUIDs":       {Change: et.AddColumn("x", "uniqueidentifier", "newid()", false), Gentle: true},
	"add a column of (max)":              {Change: et.AddColumn("x", "varchar(max)", "'x'", false), Gentle: true},
	"add an identity":                    {Change: et.AddColumn("x", "int identity(1, 1)", "", false), Unknown: true},
	"add a column past a page":           {Table: "wide", Change: et.AddColumn("x", "char(100)", "'x'", false), Unknown: true},
	"add a column to a compressed table": {Table: "squeezed", Change: et.AddColumn("x", "int", "", true), Unknown: true},
	"drop a column":                      {Change: dbselectv1.TableChange_builder{DropColumn: new("note")}.Build()},
	"rename a column":                    {Change: et.RenameColumn("qty", "z")},
	"widen a varchar":                    {Change: et.Retype("email", "varchar(100)")},
	"widen an indexed varchar":           {Change: et.Retype("keyed", "VARCHAR (100)")},
	"widen a checked varchar":            {Change: et.Retype("code", "varchar(40)")},
	"widen an nvarchar":                  {Change: et.Retype("note", "nvarchar(100)")},
	"narrow a varchar":                   {Change: et.Retype("email", "varchar(20)"), Gentle: true},
	"varchar to (max)":                   {Change: et.Retype("email", "varchar(max)"), Gentle: true},
	"(max) to varchar":                   {Change: et.Retype("free", "varchar(100)"), Unknown: true},
	"varchar to nvarchar":                {Change: et.Retype("email", "nvarchar(50)"), Gentle: true},
	"widen another collation":            {Change: et.Retype("sorted", "varchar(40)")},
	"integer to bigint":                  {Change: et.Retype("qty", "bigint"), Gentle: true},
	"integer to bigint under a default":  {Change: et.Retype("defaulted", "bigint"), Gentle: true},
	"the same integer":                   {Change: et.Retype("qty", "int")},
	"widen a decimal":                    {Change: et.Retype("amount", "decimal(12, 2)"), Gentle: true},
	"a finer datetime2":                  {Change: et.Retype("at", "datetime2"), Gentle: true},
	"widen a char":                       {Change: et.Retype("pad", "char(210)"), Gentle: true},
	"set NOT NULL":                       {Change: et.SetNullable("qty", false), Gentle: true},
	"drop NOT NULL":                      {Change: et.SetNullable("pad", true)},
	"set a default":                      {Change: et.SetDefault("qty", "5")},
	"drop a default":                     {Change: et.SetDefault("defaulted", "")},
	"add a primary key to a heap":        {Table: "heap", Change: et.AddKey(primaryKey, "", "id"), Gentle: true},
	"add a unique key":                   {Change: et.AddKey(uniqueKey, "", "id", "nn"), Gentle: true},
	"add a check":                        {Change: et.AddCheck("t_added", "qty > 0"), Gentle: true},
	"add a foreign key":                  {Change: et.AddForeignKey("t_added", "parent_id", "impact", "parent", "id"), Gentle: true},
	"drop a primary key":                 {Change: et.DropConstraint(primaryKey, "t_pk")},
	"drop a primary key alone":           {Table: "large", Setup: largeSetup, Change: et.DropConstraint(primaryKey, "large_pk")},
	"drop a nonclustered primary key":    {Table: "other", Change: et.DropConstraint(primaryKey, "other_pk")},
	"drop a unique key":                  {Change: et.DropConstraint(uniqueKey, "t_uni")},
	"drop a foreign key":                 {Change: et.DropConstraint(foreignKey, "t_fk")},
	"drop a check":                       {Change: et.DropConstraint(checkKind, "t_code")},
	"rename a key":                       {Change: et.RenameConstraint("t_code", "z")},
	"add an index":                       {Change: et.AddIndex("", false, "parent_id"), Gentle: true},
	"add a unique index":                 {Change: et.AddIndex("t_unique", true, "qty", "id"), Gentle: true},
	"drop an index":                      {Change: dbselectv1.TableChange_builder{DropIndex: new("t_keyed")}.Build()},
	"rename an index":                    {Change: et.RenameIndex("t_keyed", "z")},
	"rename the table":                   {Change: dbselectv1.TableChange_builder{RenameTable: new("z")}.Build()},
	"comment on the table":               {Change: dbselectv1.TableChange_builder{SetComment: new("c")}.Build()},
	"comment on a column":                {Change: et.ColumnComment("qty", "c")},
	"add a trigger":                      {Change: dbselectv1.TableChange_builder{AddTrigger: new("CREATE TRIGGER impact.z ON impact.t AFTER DELETE AS RETURN")}.Build()},
	"drop a trigger":                     {Change: dbselectv1.TableChange_builder{DropTrigger: new("t_touch")}.Build()},
	"disable a trigger":                  {Change: dbselectv1.TableChange_builder{SetTriggerEnabled: dbselectv1.TriggerEnabled_builder{Name: new("t_touch")}.Build()}.Build()},
	"replace a trigger":                  {Change: et.ReplaceTrigger("t_touch", "CREATE TRIGGER impact.t_touch ON impact.t AFTER UPDATE AS RETURN")},
	"drop the table":                     {Table: "large", Setup: largeSetup},
	"comment on a view":                  {Table: "v", Change: dbselectv1.TableChange_builder{SetComment: new("c")}.Build()},
	"change a view":                      {Table: "v", Change: dbselectv1.TableChange_builder{SetViewQuery: new("SELECT id FROM impact.parent WHERE id > 1")}.Build()},
}

// anyEdition are the cases with statements for a gentler way on an edition that makes no change online.
var anyEdition = []string{"add a column of a constant", "add a column of now", "add a column of random UUIDs", "add a column of (max)", "add a check", "add a foreign key"}

func editionOf(t *testing.T, db *DB) int {
	t.Helper()
	var edition int
	if err := db.db.QueryRowContext(t.Context(), "SELECT CAST(SERVERPROPERTY('EngineEdition') AS INT)").Scan(&edition); err != nil {
		t.Fatal(err)
	}
	return edition
}

func runAll(t *testing.T, db *sql.DB, statements ...string) {
	t.Helper()
	for _, s := range statements {
		if _, err := db.ExecContext(context.WithoutCancel(t.Context()), s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
}

// TestImpact makes each change in a transaction and reads, before it is taken back, the lock the session holds on the
// table, the pages of it that were read, and the log it wrote, and whether another session's read and write wait for it.
// The suite's servers are Developer: for Standard or Express, set the URL to a server run with that MSSQL_PID.
func TestImpact(t *testing.T) {
	eachServer(t, func(t *testing.T, _, url string) {
		db := openAs(t, owned(t, url), "dbselect")
		runAll(t, db.db, impactSetup...)
		t.Cleanup(func() { runAll(t, db.db, append(impactDrop[:2:2], "DROP SCHEMA impact")...) })
		edition := editionOf(t, db)
		for name, c := range impactCases {
			t.Run(name, func(t *testing.T) {
				if edition != enterprise {
					c.Gentle = slices.Contains(anyEdition, name)
				}
				if c.Table == "" {
					c.Table = "t"
				}
				runAll(t, db.db, c.Setup...)
				impact := et.Judge(t, db, "impact", c.Table, c.Change).GetChanges()[0]
				stmts := et.Plan(t, db, "impact", c)
				got, lock := measureImpact(t, db, c.Table, stmts)
				if lock == shared && got.Blocking == blocksAll {
					// Once built, the index's statistics are locked, which a statement being compiled waits for:
					// TestImpactOnline measures what waits as it is built.
					got.Blocking = blocksWrites
				}
				et.CheckImpact(t, c, impact, got)
				if !c.Unknown && impact.GetLock() != lock {
					t.Errorf("the rule names %q, and the server took %q", impact.GetLock(), lock)
				}
				if statements := impact.GetGentler().GetStatements(); len(statements) > 0 {
					runAll(t, db.db, statements...)
					runAll(t, db.db, impactSetup...)
				}
			})
		}
	})
}

// tableRead is what STATISTICS IO says of a table that a statement read.
var tableRead = regexp.MustCompile(`Table '([^']+)'\. .*?logical reads (\d+)`)

// readsOf runs a statement and counts the pages it read: of the table, as STATISTICS IO names it, and in all. The latter
// has the catalog's that compiling reads, up to 30,000 for sp_rename on a server short of memory for its plans.
func readsOf(t *testing.T, tx *sql.Tx, table, statement string) (own, all int64) {
	t.Helper()
	ctx := t.Context()
	counted := "DECLARE @before BIGINT = (SELECT logical_reads FROM sys.dm_exec_requests WHERE session_id = @@SPID); " +
		"SET STATISTICS IO ON; EXEC (" + nLiteral(statement) + "); SET STATISTICS IO OFF; " +
		"SELECT logical_reads - @before FROM sys.dm_exec_requests WHERE session_id = @@SPID"
	messages := &sqlexp.ReturnMessage{}
	rows, err := tx.QueryContext(ctx, counted, messages)
	if err != nil {
		t.Fatalf("%s: %v", statement, err)
	}
	defer rows.Close()
	for active := true; active; {
		switch m := messages.Message(ctx).(type) {
		case sqlexp.MsgNotice:
			if read := tableRead.FindStringSubmatch(m.Message.String()); read != nil && read[1] == table {
				n, _ := strconv.ParseInt(read[2], 10, 64)
				own += n
			}
		case sqlexp.MsgError:
			t.Fatalf("%s: %v", statement, m.Error)
		case sqlexp.MsgNext:
			for rows.Next() {
				if err := rows.Scan(&all); err != nil {
					t.Fatal(err)
				}
			}
		case sqlexp.MsgNextResultSet:
			active = rows.NextResultSet()
		}
		if ctx.Err() != nil {
			t.Fatal(ctx.Err())
		}
	}
	return own, all
}

func measureImpact(t *testing.T, db *DB, table string, stmts []engine.Statement) (et.Measured, string) {
	t.Helper()
	ctx := t.Context()
	conn, err := db.db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	var id, pages, clustered, own, all, log int64
	const state = `
SELECT COALESCE((SELECT SUM(used_page_count) FROM sys.dm_db_partition_stats WHERE object_id = @p1 AND index_id < 2), 0),
       COALESCE((SELECT MAX(hobt_id) FROM sys.partitions WHERE object_id = @p1 AND index_id < 2), 0),
       COALESCE((SELECT SUM(d.database_transaction_log_bytes_used) FROM sys.dm_tran_database_transactions d
                 JOIN sys.dm_tran_session_transactions s ON s.transaction_id = d.transaction_id
                 WHERE s.session_id = @@SPID AND d.database_id = DB_ID()), 0)`
	rel := "impact." + table
	if err := tx.QueryRowContext(ctx, "SELECT OBJECT_ID(@p1)", rel).Scan(&id); err != nil {
		t.Fatal(err)
	}
	var before int64
	if err := tx.QueryRowContext(ctx, state, id).Scan(&pages, &before, &log); err != nil {
		t.Fatal(err)
	}
	for _, st := range stmts {
		ofTable, inAll := readsOf(t, tx, table, st.SQL)
		own, all = own+ofTable, all+inAll
	}
	var pagesAfter int64
	if err := tx.QueryRowContext(ctx, state, id).Scan(&pagesAfter, &clustered, &log); err != nil {
		t.Fatal(err)
	}
	got := et.Measured{Blocking: dbselectv1.Blocking_BLOCKING_NONE, Work: dbselectv1.TableWork_TABLE_WORK_NONE}
	switch {
	// A rewrite logs each of the 10,000 rows, and an index built on the side only its pages' allocation.
	case log > 800<<10 || clustered != before && log > 100<<10 && pagesAfter > pages:
		got.Work = rewrites
	// Some of a table's pages say where its others are, and a scan reads none of those.
	case pages > 100 && own >= pages*9/10:
		got.Work = scans
	// Dropping a clustered index reads the table by no query, and STATISTICS IO is silent: of a large table, what was read
	// in all tells.
	case pages > 2000 && all >= pages:
		got.Work = scans
	}
	t.Logf("%d pages, %d reads of them, %d in all, %d KB of log", pages, own, all, log>>10)
	var lock string
	err = tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(CASE request_mode WHEN 'Sch-M' THEN 'Sch-M' END), MAX(CASE request_mode WHEN 'S' THEN 'S' END), '')
		FROM sys.dm_tran_locks WHERE request_session_id = @@SPID AND resource_type = 'OBJECT' AND resource_database_id = DB_ID() AND resource_associated_entity_id = @p1`, id).Scan(&lock)
	if err != nil {
		t.Fatal(err)
	}
	other, err := db.db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Close() }()
	// A batch of its own: compiling a statement waits for its table's lock too.
	if _, err := other.ExecContext(ctx, "SET LOCK_TIMEOUT 40"); err != nil {
		t.Fatal(err)
	}
	waits := func(sql string) bool {
		_, err := other.ExecContext(ctx, sql)
		var refused mssql.Error
		if err != nil && (!errors.As(err, &refused) || refused.Number != 1222) {
			t.Fatalf("%s: %v", sql, err)
		}
		return err != nil
	}
	switch reads, writes := waits("SELECT TOP 1 id FROM "+rel), waits("DELETE FROM "+rel+" WHERE id = -1"); {
	case reads && writes:
		got.Blocking = blocksAll
	case writes:
		got.Blocking = blocksWrites
	case reads:
		t.Error("a read waits, and a write does not")
	}
	return got, lock
}

// TestImpactOnline builds an index as Apply does and online, on a table that takes a while, and has another session
// write to the table, or read it, meanwhile. An edition that builds none online refuses the statement, and is offered none.
func TestImpactOnline(t *testing.T) {
	eachServer(t, func(t *testing.T, _, url string) {
		db := openAs(t, url, "dbselect")
		drop := "DROP TABLE IF EXISTS dbo.impact_large"
		t.Cleanup(func() { runAll(t, db.db, drop) })
		runAll(t, db.db, drop,
			"CREATE TABLE dbo.impact_large (id INT IDENTITY(1, 1) PRIMARY KEY, touched INT, pad CHAR(200) NOT NULL DEFAULT CONVERT(CHAR(36), NEWID()))",
			"INSERT INTO dbo.impact_large (touched) SELECT TOP 400000 0 FROM sys.all_columns a CROSS JOIN sys.all_columns b")
		impact := et.Judge(t, db, "dbo", "impact_large", et.AddIndex("impact_i", false, "pad")).GetChanges()[0]
		if editionOf(t, db) != enterprise {
			if got := impact.GetGentler(); len(got.GetStatements()) > 0 || !strings.Contains(got.GetAdvice(), "needs Enterprise") {
				t.Errorf("it offers %v", got)
			}
			for _, s := range []string{
				"CREATE INDEX impact_i ON dbo.impact_large (pad) WITH (ONLINE = ON)",
				"ALTER TABLE dbo.impact_large ALTER COLUMN touched BIGINT WITH (ONLINE = ON)",
				"ALTER TABLE dbo.impact_large ADD UNIQUE (touched, id) WITH (ONLINE = ON)",
			} {
				var refused mssql.Error
				if _, err := db.db.ExecContext(t.Context(), s); !errors.As(err, &refused) || refused.Number != 1712 {
					t.Errorf("%s: %v, want it refused for the edition", s, err)
				}
			}
			return
		}
		online := impact.GetGentler().GetStatements()[0]
		plain := strings.TrimSuffix(online, " WITH (ONLINE = ON);")
		const read, write = "SELECT touched FROM dbo.impact_large WHERE id = 1", "UPDATE dbo.impact_large SET touched = 1 WHERE id = 1"
		for name, c := range map[string]struct {
			statement, other string
			waits            bool
		}{
			"plain, a read":   {statement: plain, other: read},
			"plain, a write":  {statement: plain, other: write, waits: true},
			"online, a write": {statement: online, other: write},
		} {
			t.Run(name, func(t *testing.T) {
				runAll(t, db.db, "DROP INDEX IF EXISTS impact_i ON dbo.impact_large")
				through, took := et.During(t, db.db, c.statement, c.other)
				t.Logf("%d in %v", through, took.Round(time.Millisecond))
				if (through == 0) != c.waits {
					t.Errorf("%d went through", through)
				}
			})
		}
	})
}
