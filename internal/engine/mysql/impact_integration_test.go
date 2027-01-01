package mysql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"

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

var impactDrop = []string{"DROP TABLE IF EXISTS impact_t, impact_z, impact_child, impact_keyless, impact_text, impact_old, impact_parent"}

// impactTables make each table a change is measured on, which alone is made again for the next one: every table made
// waits for the server's disk.
var impactTables = map[string][]string{
	"impact_t": {
		`CREATE TABLE impact_t (id INT PRIMARY KEY, email VARCHAR(50), tiny VARCHAR(10), byte31 VARCHAR(31), byte32 VARCHAR(32), big VARCHAR(300), note TEXT,
			latin VARCHAR(50) CHARACTER SET latin1, qty INT, nn INT NOT NULL, parent_id INT NOT NULL, mood ENUM('a', 'b'), amount DECIMAL(10, 2),
			at DATETIME, fk INT, bytes VARBINARY(20), pair_a INT, pair_b INT, KEY impact_pair (pair_a, pair_b), CONSTRAINT impact_fk FOREIGN KEY (fk) REFERENCES impact_parent (id),
			CONSTRAINT impact_check CHECK (nn > 0), KEY impact_email (email), UNIQUE KEY impact_nn (nn)) DEFAULT CHARSET = utf8mb4`,
		"INSERT INTO impact_t (id, nn, parent_id, qty, mood) VALUES (1, 1, 1, 1, 'a'), (2, 2, 2, 2, 'b')",
		"CREATE TRIGGER impact_touch BEFORE UPDATE ON impact_t FOR EACH ROW SET NEW.qty = 1",
	},
	"impact_child":   {"CREATE TABLE impact_child (id INT PRIMARY KEY, qty INT, fk INT, CONSTRAINT impact_cascade FOREIGN KEY (fk) REFERENCES impact_parent (id) ON DELETE CASCADE)"},
	"impact_keyless": {"CREATE TABLE impact_keyless (id INT NOT NULL, maybe INT)", "INSERT INTO impact_keyless VALUES (1, 1), (2, 2)"},
	"impact_text":    {"CREATE TABLE impact_text (id INT PRIMARY KEY, note TEXT, qty INT, FULLTEXT KEY (note))"},
	"impact_old":     {"CREATE TABLE impact_old (id INT PRIMARY KEY, qty INT) ENGINE = MyISAM"},
}

var impactCases = map[string]et.ImpactCase{
	"add a column":                          {Change: et.AddColumn("x", "INT", "", true)},
	"add a column of a constant":            {Change: et.AddColumn("x", "int(11)", "5", false)},
	"add a column of a string":              {Change: et.AddColumn("x", "varchar(20)", "'it''s'", false)},
	"add a column of now":                   {Change: et.AddColumn("x", "datetime", "CURRENT_TIMESTAMP", false)},
	"add an ENUM":                           {Change: et.AddColumn("x", "enum('a','b')", "'a'", false)},
	"add a column beside a full-text index": {Table: "impact_text", Change: et.AddColumn("x", "int", "", true)},
	"add a generated column":                {Change: et.AddColumn("x", "int GENERATED ALWAYS AS (qty + 1) STORED", "", true), Unknown: true},
	"add a column to MyISAM":                {Table: "impact_old", Change: et.AddColumn("x", "int", "", true), Unknown: true},
	"drop a column":                         {Change: dbselectv1.TableChange_builder{DropColumn: new("note")}.Build()},
	"drop an indexed column":                {Change: dbselectv1.TableChange_builder{DropColumn: new("email")}.Build()},
	"drop the first of two in an index":     {Change: dbselectv1.TableChange_builder{DropColumn: new("pair_a")}.Build()},
	"drop the last of two in an index":      {Change: dbselectv1.TableChange_builder{DropColumn: new("pair_b")}.Build()},
	"rename a column":                       {Change: et.RenameColumn("amount", "z")},

	"widen a varchar within a byte":   {Change: et.Retype("email", "varchar(63)")},
	"widen a varchar past 255 bytes":  {Change: et.Retype("email", "varchar(64)")},
	"widen a long varchar":            {Change: et.Retype("big", "VARCHAR (500)")},
	"widen 124 bytes past 255":        {Change: et.Retype("byte31", "varchar(100)")},
	"widen 128 bytes past 255":        {Change: et.Retype("byte32", "varchar(100)")},
	"widen a short varchar past 255":  {Change: et.Retype("tiny", "varchar(100)")},
	"narrow a varchar":                {Change: et.Retype("email", "varchar(40)")},
	"widen a varbinary":               {Change: et.Retype("bytes", "varbinary(200)")},
	"widen another character set":     {Change: et.Retype("latin", "varchar(60)")},
	"TEXT to MEDIUMTEXT":              {Change: et.Retype("note", "mediumtext")},
	"integer to BIGINT":               {Change: et.Retype("qty", "bigint")},
	"the same integer":                {Change: et.Retype("qty", "INTEGER")},
	"widen a DECIMAL":                 {Change: et.Retype("amount", "decimal(12, 2)")},
	"a finer DATETIME":                {Change: et.Retype("at", "datetime(6)")},
	"append to an ENUM":               {Change: et.Retype("mood", "enum('a', 'b', 'c')")},
	"reorder an ENUM":                 {Change: et.Retype("mood", "enum('b', 'a')")},
	"a type with an attribute":        {Change: et.Retype("qty", "int UNIQUE"), Unknown: true},
	"set NOT NULL":                    {Change: et.SetNullable("qty", false)},
	"drop NOT NULL":                   {Change: et.SetNullable("parent_id", true)},
	"set a default":                   {Change: et.SetDefault("qty", "5")},
	"drop a default":                  {Change: et.SetDefault("qty", "")},
	"a type beside a cascading key":   {Table: "impact_child", Change: et.Retype("qty", "bigint")},
	"add a primary key":               {Table: "impact_keyless", Change: et.AddKey(primaryKey, "", "id")},
	"add a primary key that may NULL": {Table: "impact_keyless", Change: et.AddKey(primaryKey, "", "maybe"), Unknown: true},
	"add a unique key":                {Change: et.AddKey(uniqueKey, "impact_uni", "parent_id")},
	"add a check":                     {Change: et.AddCheck("impact_added", "parent_id > 0")},
	"add a foreign key":               {Change: et.AddForeignKey("impact_added", "parent_id", schema, "impact_parent", "id")},
	"drop a primary key":              {Change: et.DropConstraint(primaryKey, "PRIMARY")},
	"drop a unique key":               {Change: et.DropConstraint(uniqueKey, "impact_nn")},
	"drop a foreign key":              {Change: et.DropConstraint(foreignKey, "impact_fk")},
	"drop a check":                    {Change: et.DropConstraint(checkKind, "impact_check")},
	"add an index":                    {Change: et.AddIndex("", false, "parent_id")},
	"add a unique index":              {Change: et.AddIndex("impact_uni", true, "parent_id")},
	"drop an index":                   {Change: dbselectv1.TableChange_builder{DropIndex: new("impact_email")}.Build()},
	"rename an index":                 {Change: et.RenameIndex("impact_email", "z")},
	"rename the table":                {Change: dbselectv1.TableChange_builder{RenameTable: new("impact_z")}.Build()},
	"comment on the table":            {Change: dbselectv1.TableChange_builder{SetComment: new("c")}.Build()},
	"comment on a column":             {Change: et.ColumnComment("email", "c")},
}

// asked are the ways a server may make a change, the least work and blocking first. Named, one it cannot use is
// refused, so the first it takes is the one it uses where a statement names none. NOCOPY is MariaDB's INPLACE that
// writes no table again.
var asked = []struct {
	algorithm, lock string
	got             et.Measured
}{
	{"INSTANT", "", et.Measured{Blocking: blocksNothing, Work: none}},
	{"NOCOPY", "NONE", et.Measured{Blocking: blocksNothing, Work: none}},
	{"INPLACE", "NONE", et.Measured{Blocking: blocksNothing, Work: rewrites}},
	{"INPLACE", "SHARED", et.Measured{Blocking: blocksWrites, Work: rewrites}},
	{"COPY", "NONE", et.Measured{Blocking: blocksNothing, Work: rewrites}},
	{"COPY", "SHARED", et.Measured{Blocking: blocksWrites, Work: rewrites}},
}

const none = dbselectv1.TableWork_TABLE_WORK_NONE

// TestImpact asks each server for the gentlest ALGORITHM and LOCK it takes for each change, and tells an INPLACE that
// writes the table again from one that does not by the table's id, which a rebuild changes.
func TestImpact(t *testing.T) {
	t.Parallel()
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			server.ends(t)
			t.Parallel()
			db := open(t, server.env, false)
			run := func(statements ...string) {
				t.Helper()
				for _, s := range statements {
					if _, err := db.db.ExecContext(context.WithoutCancel(t.Context()), s); err != nil {
						t.Fatalf("%s: %v", s, err)
					}
				}
			}
			t.Cleanup(func() { run(impactDrop...) })
			run(impactDrop...)
			run("CREATE TABLE impact_parent (id INT PRIMARY KEY)", "INSERT INTO impact_parent VALUES (1), (2)")
			fresh := func(table string) {
				t.Helper()
				run("DROP TABLE IF EXISTS impact_z, " + table)
				run(impactTables[table]...)
			}
			root := rootOf(t, server.env)
			for name, c := range impactCases {
				t.Run(name, func(t *testing.T) {
					if c.Table == "" {
						c.Table = "impact_t"
					}
					fresh(c.Table)
					impact := et.Judge(t, db.wrap(), schema, c.Table, c.Change).GetChanges()[0]
					c.Gentle = len(impact.GetGentler().GetStatements()) > 0
					stmts, err := db.PlanAlter(t.Context(), schema, c.Table, []*dbselectv1.TableChange{c.Change})
					if err != nil {
						t.Fatal(err)
					}
					if len(stmts) != 1 {
						t.Fatalf("%d statements", len(stmts))
					}
					et.CheckImpact(t, c, impact, measureImpact(t, db, root, c.Table, stmts[0].SQL))
					if c.Gentle {
						fresh(c.Table)
						conn, err := db.db.Conn(t.Context())
						if err != nil {
							t.Fatal(err)
						}
						defer func() { _ = conn.Close() }()
						for _, s := range impact.GetGentler().GetStatements() {
							if _, err := conn.ExecContext(t.Context(), s); err != nil {
								t.Errorf("the gentler %s: %v", s, err)
							}
						}
					}
				})
			}
		})
	}
}

// TestImpactCatalog holds the changes made by statements that take no ALGORITHM to the catalog alone: the session reads
// and writes far fewer rows than the table has, and the table stays the one it was.
func TestImpactCatalog(t *testing.T) {
	t.Parallel()
	const rows = 8192
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			server.ends(t)
			t.Parallel()
			db := open(t, server.env, false)
			conn, err := db.db.Conn(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = conn.Close() }()
			run := func(statements ...string) {
				t.Helper()
				for _, s := range statements {
					if _, err := conn.ExecContext(context.WithoutCancel(t.Context()), s); err != nil {
						t.Fatalf("%s: %v", s, err)
					}
				}
			}
			drop := []string{"DROP VIEW IF EXISTS impact_v", "DROP TABLE IF EXISTS impact_many"}
			t.Cleanup(func() {
				for _, s := range drop {
					_, _ = db.db.ExecContext(context.Background(), s)
				}
			})
			run(drop...)
			run("CREATE TABLE impact_many (id INT AUTO_INCREMENT PRIMARY KEY, pad CHAR(200))", "INSERT INTO impact_many (pad) VALUES ('x')")
			for n := 1; n < rows; n *= 2 {
				run("INSERT INTO impact_many (pad) SELECT pad FROM impact_many")
			}
			run("CREATE TRIGGER impact_seen BEFORE UPDATE ON impact_many FOR EACH ROW SET NEW.pad = 'y'", "CREATE VIEW impact_v AS SELECT id FROM impact_many")
			root := rootOf(t, server.env)
			tables := "INNODB_TABLES"
			if db.info.Engine == dbselectv1.Engine_ENGINE_MARIADB {
				tables = "INNODB_SYS_TABLES"
			}
			state := func() (table, touched int) {
				t.Helper()
				if err := root.QueryRowContext(t.Context(), "SELECT COALESCE(MAX(TABLE_ID), 0) FROM information_schema."+tables+" WHERE NAME = ?", schema+"/impact_many").Scan(&table); err != nil {
					t.Fatal(err)
				}
				counted, err := conn.QueryContext(t.Context(), "SHOW SESSION STATUS WHERE Variable_name LIKE 'Handler\\_read%' OR Variable_name IN ('Handler_write', 'Handler_update', 'Handler_delete')")
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = counted.Close() }()
				for counted.Next() {
					var name string
					var n int
					if err := counted.Scan(&name, &n); err != nil {
						t.Fatal(err)
					}
					touched += n
				}
				if err := counted.Err(); err != nil {
					t.Fatal(err)
				}
				return table, touched
			}
			_, before := state()
			run("DO (SELECT COUNT(pad) FROM impact_many)")
			if _, after := state(); after-before < rows {
				t.Fatalf("reading the whole table counts %d rows", after-before)
			}
			// In this order: the trigger added is replaced, then dropped, and the table goes last.
			for _, c := range []et.ImpactCase{
				{Table: "impact_many", Change: dbselectv1.TableChange_builder{AddTrigger: new("CREATE TRIGGER impact_z BEFORE DELETE ON impact_many FOR EACH ROW SET @x = 1")}.Build()},
				{Table: "impact_many", Change: et.ReplaceTrigger("impact_z", "CREATE TRIGGER impact_z BEFORE DELETE ON impact_many FOR EACH ROW SET @x = 2")},
				{Table: "impact_many", Change: dbselectv1.TableChange_builder{DropTrigger: new("impact_z")}.Build()},
				{Table: "impact_v", Change: dbselectv1.TableChange_builder{SetViewQuery: new("SELECT id FROM impact_many WHERE id > 1")}.Build()},
				{Table: "impact_many"},
			} {
				t.Run(engine.ChangeWords(c.Change), func(t *testing.T) {
					impact := et.Judge(t, db.wrap(), schema, c.Table, c.Change).GetChanges()[0]
					stmts := et.Plan(t, db.wrap().(engine.SchemaComparer), schema, c)
					was, before := state()
					for _, st := range stmts {
						run(st.SQL)
					}
					is, after := state()
					t.Logf("%d rows of %d", after-before, rows)
					got := et.Measured{Blocking: blocksNothing, Work: none}
					switch {
					case is != was && c.Change != nil:
						got.Work = rewrites
					case after-before > rows/2:
						got.Work = dbselectv1.TableWork_TABLE_WORK_SCAN
					}
					et.CheckImpact(t, c, impact, got)
				})
			}
		})
	}
}

// TestImpactVersions adds columns until MySQL keeps no more versions of a table's rows, and measures the next one.
func TestImpactVersions(t *testing.T) {
	t.Parallel()
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			server.ends(t)
			t.Parallel()
			db := open(t, server.env, false)
			if db.info.Engine == dbselectv1.Engine_ENGINE_MARIADB {
				t.Skip("MariaDB keeps no count of them")
			}
			run := func(statement string) {
				t.Helper()
				if _, err := db.db.ExecContext(context.WithoutCancel(t.Context()), statement); err != nil {
					t.Fatalf("%s: %v", statement, err)
				}
			}
			const table = "impact_versions"
			run("DROP TABLE IF EXISTS " + table)
			t.Cleanup(func() { run("DROP TABLE IF EXISTS " + table) })
			run("CREATE TABLE " + table + " (id INT PRIMARY KEY)")
			run("INSERT INTO " + table + " VALUES (1)")
			a := assessing{}
			_, _ = fmt.Sscanf(db.info.ServerVersion, "%d.%d.%d", &a.major, &a.minor, &a.patch)
			for i := range a.maxVersions() {
				run(fmt.Sprintf("ALTER TABLE %s ADD COLUMN c%d INT, ALGORITHM=INSTANT", table, i))
			}
			root := rootOf(t, server.env)
			if got := rowVersions(t.Context(), root, schema, table); got != a.maxVersions() {
				t.Fatalf("it counts %d versions", got)
			}
			got := measureImpact(t, db, root, table, "ALTER TABLE "+table+" ADD COLUMN last INT")
			if want := (et.Measured{Blocking: blocksNothing, Work: rewrites}); got != want {
				t.Errorf("one more column did %v", got)
			}
		})
	}
}

// rootOf reads InnoDB's own tables, which takes a privilege the suite's login lacks.
func rootOf(t *testing.T, env string) *sql.DB {
	t.Helper()
	cfg, err := config(engine.Params{URL: strings.Replace(os.Getenv(env), "//dbselect:", "//root:", 1)})
	if err != nil {
		t.Fatal(err)
	}
	connector, err := mysql.NewConnector(cfg)
	if err != nil {
		t.Fatal(err)
	}
	root := sql.OpenDB(connector)
	t.Cleanup(func() { _ = root.Close() })
	return root
}

func measureImpact(t *testing.T, db *DB, root *sql.DB, table, statement string) et.Measured {
	t.Helper()
	tables := "INNODB_TABLES"
	if db.info.Engine == dbselectv1.Engine_ENGINE_MARIADB {
		tables = "INNODB_SYS_TABLES"
	}
	state := func() (id, indexes int) {
		t.Helper()
		name := table
		if strings.Contains(statement, "RENAME TO") {
			name = "impact_z"
		}
		err := root.QueryRowContext(t.Context(), "SELECT COALESCE(MAX(TABLE_ID), 0) FROM information_schema."+tables+" WHERE NAME IN (?, ?)", schema+"/"+table, schema+"/"+name).Scan(&id)
		if err != nil {
			t.Fatal(err)
		}
		err = root.QueryRowContext(t.Context(), "SELECT COUNT(DISTINCT INDEX_NAME) FROM information_schema.STATISTICS WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ?", schema, table).Scan(&indexes)
		if err != nil {
			t.Fatal(err)
		}
		return id, indexes
	}
	id, indexesBefore := state()
	// MariaDB's DROP INDEX takes no ALGORITHM, and both servers make it this ALTER TABLE.
	if index, on, found := strings.Cut(strings.TrimPrefix(statement, "DROP INDEX "), " ON "); found && strings.HasPrefix(statement, "DROP INDEX ") {
		statement = "ALTER TABLE " + on + " DROP INDEX " + index
	}
	separator := " "
	if strings.HasPrefix(statement, "ALTER TABLE") {
		separator = ", "
	}
	for _, a := range asked {
		if a.algorithm == "NOCOPY" && db.info.Engine != dbselectv1.Engine_ENGINE_MARIADB {
			continue
		}
		asking := statement + separator + "ALGORITHM=" + a.algorithm
		if a.lock != "" {
			asking += separator + "LOCK=" + a.lock
		}
		_, err := db.db.ExecContext(t.Context(), asking)
		var refused *mysql.MySQLError
		if errors.As(err, &refused) && slices.Contains([]uint16{1845, 1846, 4092}, refused.Number) {
			continue
		}
		if err != nil {
			t.Fatalf("%s: %v", asking, err)
		}
		after, indexesAfter := state()
		got := a.got
		if a.algorithm == "INPLACE" && a.lock == "NONE" && after == id {
			got.Work = none
		}
		if got.Work == none && indexesAfter > indexesBefore {
			got.Work = dbselectv1.TableWork_TABLE_WORK_SCAN
		}
		t.Logf("%s %s", a.algorithm, a.lock)
		return got
	}
	t.Fatalf("the server takes %s in no way", statement)
	return et.Measured{}
}

// TestImpactUnasked runs a change as Apply does, naming no algorithm, on a table large enough to take a while, and
// has another session write to the table meanwhile: its writes go through, or wait, as the rule says. What it times it
// times alone, on the versions at either end.
func TestImpactUnasked(t *testing.T) {
	changes := map[string]*dbselectv1.TableChange{
		"a new type":  et.Retype("qty", "bigint"),
		"NOT NULL":    et.SetNullable("qty", false),
		"an index":    et.AddIndex("impact_uni", false, "pad"),
		"a check":     et.AddCheck("impact_large_added", "qty >= 0"),
		"foreign key": et.AddForeignKey("impact_large_added_fk", "fk", schema, "impact_large_parent", "id"),
	}
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			server.ends(t)
			t.Parallel()
			db := open(t, server.env, false)
			drop := "DROP TABLE IF EXISTS impact_large, impact_large_parent"
			t.Cleanup(func() { _, _ = db.db.ExecContext(context.Background(), drop) })
			for _, s := range []string{
				drop,
				"CREATE TABLE impact_large_parent (id INT PRIMARY KEY)",
				"INSERT INTO impact_large_parent VALUES (1)",
				"CREATE TABLE impact_large (id INT AUTO_INCREMENT PRIMARY KEY, qty INT, fk INT, touched INT, pad CHAR(200))",
				"INSERT INTO impact_large (qty, fk, pad) VALUES (1, 1, 'x')",
			} {
				if _, err := db.db.ExecContext(t.Context(), s); err != nil {
					t.Fatalf("%s: %v", s, err)
				}
			}
			for range 16 {
				if _, err := db.db.ExecContext(t.Context(), "INSERT INTO impact_large (qty, fk, pad) SELECT qty, 1, UUID() FROM impact_large"); err != nil {
					t.Fatal(err)
				}
			}
			for name, change := range changes {
				t.Run(name, func(t *testing.T) {
					impact := et.Judge(t, db.wrap(), schema, "impact_large", change).GetChanges()[0]
					stmts, err := db.PlanAlter(t.Context(), schema, "impact_large", []*dbselectv1.TableChange{change})
					if err != nil {
						t.Fatal(err)
					}
					through := writesDuring(t, db.db, stmts[0].SQL, "UPDATE impact_large SET touched = 1 WHERE id = 1")
					t.Logf("%d writes, blocking %v", through, impact.GetBlocking())
					if (through > 0) != (impact.GetBlocking() == blocksNothing) {
						t.Errorf("%d writes went through, and the rule says %v", through, impact.GetBlocking())
					}
				})
			}
		})
	}
}

// writesDuring counts another session's writes that began and ended while the server said it was copying or altering the
// table. A busy server takes long to begin and to end a statement, so time does not tell its work from its edges.
func writesDuring(t *testing.T, db *sql.DB, statement, write string) int {
	t.Helper()
	conn, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	var id int64
	if err := conn.QueryRowContext(t.Context(), "SELECT CONNECTION_ID()").Scan(&id); err != nil {
		t.Fatal(err)
	}
	working := func() bool {
		var stage string
		if err := db.QueryRowContext(t.Context(), "SELECT COALESCE(MAX(STATE), '') FROM information_schema.PROCESSLIST WHERE ID = ?", id).Scan(&stage); err != nil {
			t.Error(err)
		}
		return strings.EqualFold(stage, "copy to tmp table") || strings.EqualFold(stage, "altering table")
	}
	done, seen := make(chan error, 1), make(chan bool, 1)
	ended := make(chan struct{})
	go func() {
		_, err := conn.ExecContext(t.Context(), statement)
		close(ended)
		done <- err
	}()
	// A write kept out waits until the statement ends, so another session looks for its work.
	go func() {
		worked := false
		for {
			select {
			case <-ended:
				seen <- worked
				return
			case <-time.After(5 * time.Millisecond):
				worked = worked || working()
			}
		}
	}()
	through := 0
	for {
		before := working()
		if _, err := db.ExecContext(t.Context(), write); err != nil {
			t.Fatal(err)
		}
		if before && working() {
			through++
		}
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("%s: %v", statement, err)
			}
			if !<-seen {
				t.Errorf("%s was never seen at work", statement)
			}
			return through
		// Without a pause MySQL 8.0 hardly catches up with the writes it must repeat.
		case <-time.After(5 * time.Millisecond):
		}
	}
}
