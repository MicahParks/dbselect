package convert_test

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/prototext"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/convert"
	"github.com/MicahParks/dbselect/internal/datacompare"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
	"github.com/MicahParks/dbselect/internal/engine/files"
)

const backupSchema = "shop"

// backupFixture is what the fixture of the engine's own types lacks: each action of a key, each kind of index, a column
// added later, compressed rows, and a name of each sort.
var backupFixture = []string{
	`CREATE TABLE {s}.parent (id int NOT NULL, other int NOT NULL DEFAULT 1, name sysname NULL, CONSTRAINT parent_key PRIMARY KEY (id DESC), CONSTRAINT parent_other UNIQUE (other))`,
	`INSERT INTO {s}.parent (id, other, name) VALUES (1, 1, 'one'), (2, 2, 'two'), (3, 3, NULL)`,
	`CREATE TABLE {s}.child (id int IDENTITY(5, 5) PRIMARY KEY, a int NULL DEFAULT 1 REFERENCES {s}.parent (other) ON DELETE SET NULL, word nvarchar(40) COLLATE Latin1_General_BIN2, n int, half AS (n / 2),
		CONSTRAINT child_n CHECK (n > 0))`,
	`INSERT INTO {s}.child (a, word, n) SELECT 1 + i.value % 3, CONCAT(N'слово ', i.value), i.value FROM (SELECT TOP (3000) ROW_NUMBER() OVER (ORDER BY (SELECT 1)) AS value FROM sys.all_columns a CROSS JOIN sys.all_columns b) i`,
	`CREATE UNIQUE INDEX child_word ON {s}.child (word DESC, n) INCLUDE (a)`,
	`CREATE INDEX child_few ON {s}.child (n) WHERE n > 5`,
	`ALTER TABLE {s}.child ADD later varchar(20) NOT NULL DEFAULT 'as given'`,
	`ALTER TABLE {s}.child REBUILD WITH (DATA_COMPRESSION = PAGE)`,
	`CREATE TABLE {s}.columnar (day date NOT NULL, visits bigint NOT NULL, page varchar(200) NULL, INDEX all_of_it CLUSTERED COLUMNSTORE)`,
	`INSERT INTO {s}.columnar SELECT DATEADD(DAY, i.value % 700, '2024-01-01'), i.value, CONCAT('/page/', i.value % 40) FROM (SELECT TOP (4000) ROW_NUMBER() OVER (ORDER BY (SELECT 1)) AS value FROM sys.all_columns a CROSS JOIN sys.all_columns b) i`,
	`CREATE TABLE {s}.seldom (id int PRIMARY KEY, one int SPARSE NULL, two varchar(20) SPARSE NULL)`,
	`INSERT INTO {s}.seldom VALUES (1, 5, NULL), (2, NULL, 'x'), (3, NULL, NULL)`,
	`CREATE TABLE {s}.masked (id bigint IDENTITY(-5000000000, -7) NOT FOR REPLICATION PRIMARY KEY, a varchar(20) MASKED WITH (FUNCTION = 'default()'),
		b varchar(20) COLLATE Latin1_General_BIN2 SPARSE MASKED WITH (FUNCTION = 'partial(1, "x''y""z", 0)') NULL, c nvarchar(20) MASKED WITH (FUNCTION = 'email()') NOT NULL, d int MASKED WITH (FUNCTION = 'random(-1, 12)'),
		e money MASKED WITH (FUNCTION = 'random(1234567.8912, 12345678901.2345)'), f float MASKED WITH (FUNCTION = 'random(0.000001, 123456789.5)'), g decimal(38, 10) MASKED WITH (FUNCTION = 'random(0.1, 123456789012345.5)'),
		h bigint MASKED WITH (FUNCTION = 'random(1, 9223372036854775807)'))`,
	`INSERT INTO {s}.masked (a, b, c, d) VALUES ('seen', 'seen', N'seen@example.com', 5)`,
	`CREATE TABLE {s}.numbered (id decimal(38, 0) IDENTITY(-99999999999999999999999999999999999999, 12345678901234567890), twice AS (kept * 2) PERSISTED NOT NULL, kept int NOT NULL,
		CONSTRAINT numbered_key UNIQUE NONCLUSTERED (kept) WITH (IGNORE_DUP_KEY = ON))`,
	`INSERT INTO {s}.numbered (kept) VALUES (3), (4)`,
	`CREATE TABLE {s}.numbered_down (id numeric(9, 0) IDENTITY(7, -3), a tinyint)`,
	`CREATE TABLE {s}.held (id int CONSTRAINT held_id CHECK NOT FOR REPLICATION (id > 0), p int, CONSTRAINT held_p FOREIGN KEY (p) REFERENCES {s}.parent (other) NOT FOR REPLICATION)`,
	`ALTER TABLE {s}.held NOCHECK CONSTRAINT held_id`,
	`CREATE TRIGGER {s}.held_asleep ON {s}.held AFTER INSERT AS SELECT 1 AS one`,
	`DISABLE TRIGGER {s}.held_asleep ON {s}.held`,
	`CREATE PARTITION FUNCTION by_hundred (int) AS RANGE RIGHT FOR VALUES (100, 200)`,
	`CREATE PARTITION SCHEME hundreds AS PARTITION by_hundred ALL TO ([PRIMARY])`,
	`CREATE TABLE {s}.parted (id int NOT NULL, a int, INDEX parted_a NONCLUSTERED (a)) ON hundreds (id)`,
	`INSERT INTO {s}.parted VALUES (1, 1), (150, 2), (250, 3)`,
	`CREATE TABLE {s}.versioned (id int PRIMARY KEY, a datetime2 GENERATED ALWAYS AS ROW START HIDDEN NOT NULL, b datetime2 GENERATED ALWAYS AS ROW END NOT NULL, PERIOD FOR SYSTEM_TIME (a, b))
		WITH (SYSTEM_VERSIONING = ON (HISTORY_TABLE = {s}.versions))`,
	`INSERT INTO {s}.versioned (id) VALUES (1), (2)`,
	`DELETE {s}.versioned WHERE id = 2`,
	`CREATE TABLE {s}.shaped (id int IDENTITY PRIMARY KEY, path hierarchyid, flat geometry, round geography)`,
	`INSERT INTO {s}.shaped (path, flat, round) VALUES ('/', geometry::STGeomFromText('POINT (65.3090667724609375 -0.1)', 0), geography::Point(47.6, -122.3, 4326)),
		('/1/-3.2/', geometry::STGeomFromText('COMPOUNDCURVE ((0 0, 1 1), CIRCULARSTRING (1 1, 2 2, 3 1), (3 1, 4 1))', 3857), geography::STGeomFromText('FULLGLOBE', 4326)),
		('/5000000000/', geometry::STGeomFromText('GEOMETRYCOLLECTION (POINT EMPTY, LINESTRING (0 0 1 2, 1 1 3 4), MULTIPOLYGON (((0 0, 1 0, 1 1, 0 0))))', 0), geography::STGeomFromText('LINESTRING (1 2 3, 4 5 6, 7 8)', 4326)), (NULL, NULL, NULL)`,
	`CREATE TABLE {s}.blank (a varchar(5), b varbinary(5))`,
	`INSERT INTO {s}.blank VALUES ('', 0x)`,
	`CREATE SEQUENCE {s}.ticket AS int START WITH 5`,
	`CREATE SYNONYM {s}.parents FOR {s}.parent`,
	`CREATE PROCEDURE {s}.nothing AS SELECT 1 AS one`,
	`CREATE FUNCTION {s}.two () RETURNS int AS BEGIN RETURN 2 END`,
}

type backupFile struct {
	convert.Source
	side datacompare.Side
}

func (b backupFile) source() convert.Source { return b.Source }

func openBackup(t *testing.T, path string) backupFile {
	t.Helper()
	db, err := (files.Driver{}).Open(t.Context(), engine.Params{Engine: dbselectv1.Engine_ENGINE_FILES, Files: []*dbselectv1.DataFile{dbselectv1.DataFile_builder{Path: &path}.Build()}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	source, err := db.(engine.ConvertedDump).ConvertSource(t.Context(), backupSchema)
	if err != nil {
		t.Fatal(err)
	}
	return backupFile{convert.Source{DB: source, Schema: backupSchema}, datacompare.Side{DB: db.(engine.SchemaSource).InSchema(backupSchema), Schema: backupSchema}}
}

// TestBackup converts the backup of a SQL Server's database to every engine, and proves each table. What is read of it,
// and of an older server's, is what the server itself says.
func TestBackup(t *testing.T) {
	t.Parallel()
	for _, s := range servers {
		if s.engine != dbselectv1.Engine_ENGINE_SQLSERVER || !s.set() {
			continue
		}
		t.Run(s.name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "shop.bak")
			if !t.Run("read", func(t *testing.T) {
				turn(t, s)
				live, backUp := backedUp(t, s)
				backUp(path)
				first := openBackup(t, path)
				alike(t, live, first)
				live.run(t, "UPDATE {s}.child SET word = N'changed' WHERE id % 1000 = 0", "DELETE {s}.child WHERE id = 5", "INSERT {s}.child (a, word, n) VALUES (1, N'new', 1), (2, N'newer', 2)")
				later := filepath.Join(t.TempDir(), "later.bak")
				backUp(later)
				changed(t, first.side, openBackup(t, later).side)
			}) || s.older {
				return
			}
			targets(t, "backup"+s.name, func(t *testing.T, target place) {
				plan := converted(t, openBackup(t, path), target)
				goesOn(t, target, plan)
			})
		})
	}
}

// changed compares two backups of one database, taken before and after rows of its table child were changed.
func changed(t *testing.T, was, is datacompare.Side) {
	t.Helper()
	keyless := []string{"blank", "columnar", "loose", "held", "numbered", "numbered_down", "parted", "versions"}
	var specs []datacompare.Spec
	for _, name := range is.DB.(engine.WrittenSource).DataTables() {
		specs = append(specs, datacompare.Spec{Source: name, Target: name, Whole: slices.Contains(keyless, name)})
	}
	plan, err := datacompare.NewPlan(t.Context(), was, is, specs, true)
	if err != nil {
		t.Fatal(err)
	}
	r, err := plan.Compare(t.Context(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Tables) < 10 || len(r.Moves) > 0 {
		t.Errorf("%d tables are compared, and %q moved", len(r.Tables), r.Moves)
	}
	for i, one := range r.Tables {
		name := plan.Tables[i].Target.Name
		if one.Err != nil || plan.Tables[i].Why != "" {
			t.Errorf("%s is not compared: %v %s", name, one.Err, plan.Tables[i].Why)
			continue
		}
		got := [4]uint64{one.Count(datacompare.Insert), one.Count(datacompare.Update), one.Count(datacompare.Delete), one.Repeated}
		if want := map[string][4]uint64{"child": {1, 15, 2, 0}}[name]; got != want {
			t.Errorf("%s has %v differences, not %v", name, got, want)
		}
	}
}

// backedUp makes a database on the server, and gives what writes a backup of it to a path.
func backedUp(t *testing.T, s server) (place, func(path string)) {
	t.Helper()
	name := "dbselect_cv_backup_" + s.name
	at := func(database string) string {
		return strings.Replace(enginetest.As(t, os.Getenv(s.env), "sa", "Dbselect-sa-1"), "database=dbselect", "database="+database, 1)
	}
	admin, err := sql.Open("sqlserver", at("master"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	run := func(statement string) {
		t.Helper()
		if _, err := admin.Exec(statement); err != nil {
			t.Fatalf("%.80s: %v", statement, err)
		}
	}
	drop := fmt.Sprintf("IF DB_ID('%[1]s') IS NOT NULL BEGIN ALTER DATABASE %[1]s SET SINGLE_USER WITH ROLLBACK IMMEDIATE; DROP DATABASE %[1]s END", name)
	run(drop)
	run("CREATE DATABASE " + name)
	t.Cleanup(func() { run(drop) })
	run("ALTER DATABASE " + name + " SET RECOVERY SIMPLE")
	p := place{server: s, schema: backupSchema, url: at(name)}
	p.db = p.open(t, p.url, false)
	p.run(t, "CREATE SCHEMA {s}")
	p.fill(t)
	p.run(t, backupFixture...)
	p.run(t, "EXEC sp_addextendedproperty 'MS_Description', N'Всё here', 'SCHEMA', '"+backupSchema+"', 'TABLE', 'child'",
		"EXEC sp_addextendedproperty 'MS_Description', N'Its number', 'SCHEMA', '"+backupSchema+"', 'TABLE', 'child', 'COLUMN', 'id'")
	return p, func(path string) {
		t.Helper()
		there := "/var/opt/mssql/data/" + name + ".bak"
		run("BACKUP DATABASE " + name + " TO DISK = '" + there + "' WITH INIT, FORMAT, COMPRESSION")
		var b []byte
		if err := admin.QueryRow("SELECT BulkColumn FROM OPENROWSET(BULK '" + there + "', SINGLE_BLOB) f").Scan(&b); err != nil {
			t.Fatal(err)
		}
		run("EXEC master.sys.xp_delete_files '" + there + "'")
		if err := os.WriteFile(path, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// alike holds all that a conversion reads of the backup to what it reads of the server.
func alike(t *testing.T, live place, backup backupFile) {
	t.Helper()
	listed, err := engine.ReadSchema(t.Context(), live.db, live.schema)
	if err != nil {
		t.Fatal(err)
	}
	read, err := engine.ReadSchema(t.Context(), backup.DB, backup.Schema)
	if err != nil {
		t.Fatal(err)
	}
	tables := map[string]*dbselectv1.RelationDetails{}
	for _, r := range read.Relations {
		tables[r.GetName()] = r
	}
	for _, r := range listed.Relations {
		if r.GetKind() != dbselectv1.RelationKind_RELATION_KIND_TABLE {
			continue
		}
		own := tables[r.GetName()]
		delete(tables, r.GetName())
		if own == nil {
			t.Errorf("the backup has no table %s", r.GetName())
			continue
		}
		r.ClearSizeBytes()
		r.ClearTotalSizeBytes()
		// An index's settings are for a change that makes it again, and nothing changes a backup.
		for _, i := range r.GetIndexes() {
			i.SetSettings(nil)
		}
		for _, d := range []*dbselectv1.RelationDetails{r, own} {
			slices.SortStableFunc(d.GetConstraints(), func(a, b *dbselectv1.Constraint) int { return strings.Compare(a.GetName(), b.GetName()) })
			slices.SortStableFunc(d.GetIndexes(), func(a, b *dbselectv1.Index) int { return strings.Compare(a.GetName(), b.GetName()) })
			slices.SortStableFunc(d.GetTriggers(), func(a, b *dbselectv1.Trigger) int { return strings.Compare(a.GetName(), b.GetName()) })
		}
		want, got := said(r), said(own)
		for i := range max(len(want), len(got)) {
			if i >= len(want) || i >= len(got) || want[i] != got[i] {
				t.Errorf("%s is not the server's:\n%s\nbut\n%s", r.GetName(), strings.Join(got[max(i-6, 0):], "\n"), strings.Join(want[max(i-6, 0):], "\n"))
				break
			}
		}
		sameRows(t, live, backup, r.GetName())
	}
	for name := range tables {
		t.Errorf("the server has no table %s", name)
	}
	folded, err := live.db.Folded(t.Context(), live.schema)
	if err != nil {
		t.Fatal(err)
	}
	own, err := backup.DB.Folded(t.Context(), backup.Schema)
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(folded) != fmt.Sprint(own) {
		t.Errorf("folded are %v, not %v", own, folded)
	}
	remains, err := live.db.Remains(t.Context(), live.schema)
	if err != nil {
		t.Fatal(err)
	}
	left, err := backup.DB.Remains(t.Context(), backup.Schema)
	if err != nil {
		t.Fatal(err)
	}
	for _, list := range [][]engine.Remainder{remains, left} {
		slices.SortFunc(list, func(a, b engine.Remainder) int { return strings.Compare(a.Kind+a.Name, b.Kind+b.Name) })
	}
	if !slices.Equal(remains, left) {
		t.Errorf("what stays behind is\n%+v\nnot\n%+v", left, remains)
	}
}

var empty = regexp.MustCompile(`: +""$`)

// said are the lines of a table's details, without those that say nothing.
func said(r *dbselectv1.RelationDetails) []string {
	lines := strings.Split(strings.ReplaceAll(prototext.Format(r), ":  ", ": "), "\n")
	return slices.DeleteFunc(lines, empty.MatchString)
}

// sameRows holds a table's rows as the backup gives them to the server's own.
func sameRows(t *testing.T, live place, backup backupFile, name string) {
	t.Helper()
	served, err := live.db.DataTable(t.Context(), live.schema, name)
	if err != nil {
		t.Fatal(err)
	}
	held, err := backup.DB.DataTable(t.Context(), backup.Schema, name)
	if err != nil {
		t.Fatal(err)
	}
	var selected, names []string
	var of [2][]engine.DataColumn
	d := live.db.DataDialect()
	for i, c := range served.Columns {
		own := held.Columns[i]
		// Only the server computes a column it does not keep.
		unkept := c.Name == "half"
		if a, b := c.Type, own.Type; !unkept && (a != b || c.Base != own.Base || c.Identity != own.Identity || c.Computed != own.Computed || c.Default != own.Default || c.Numbered != own.Numbered) {
			t.Errorf("%s.%s is %+v, not %+v", name, c.Name, own, c)
		}
		if unkept || c.Type.Kind == engine.KindNone {
			continue
		}
		expr := d.Quote(c.Name)
		if c.Read != nil {
			expr = c.Read(expr)
		}
		selected, names = append(selected, expr), append(names, c.Name)
		of[0], of[1] = append(of[0], c), append(of[1], own)
		// What another engine is given in its place.
		if _, as, words, ok := live.db.Carry(c); ok {
			_, ownAs, ownWords, _ := backup.DB.Carry(own)
			if words != ownWords {
				t.Errorf("%s.%s is carried as %q, not %q", name, c.Name, ownWords, words)
			}
			expr := d.Quote(c.Name)
			if as.Read != nil {
				expr = as.Read(expr)
			}
			selected, names = append(selected, expr), append(names, c.Name)
			of[0], of[1] = append(of[0], as), append(of[1], ownAs)
		}
	}
	statement := engine.DataStatement{SQL: "SELECT " + strings.Join(selected, ", ") + " FROM " + d.Quote(live.schema, name), Rows: &engine.DataRows{Table: name, Columns: names}}
	rows := func(db engine.ConvertSource, columns []engine.DataColumn) []string {
		reader, err := db.DataReader(t.Context(), false)
		if err != nil {
			t.Fatal(err)
		}
		defer reader.Close()
		var out []string
		err = reader.ReadData(t.Context(), statement, columns, func(row [][]byte) error {
			line := ""
			for i, v := range row {
				if v == nil {
					line += "NULL|"
					continue
				}
				if kept, _, ok := datacompare.ValuesOf(columns[i].Type, columns[i].Type).Kept(nil, v); ok {
					v = kept
				}
				line += fmt.Sprintf("%q|", v)
			}
			out = append(out, line)
			return nil
		})
		if err != nil {
			t.Errorf("%s: %v", name, err)
		}
		slices.Sort(out)
		return out
	}
	want, got := rows(live.db, of[0]), rows(backup.DB, of[1])
	if len(want) != len(got) {
		t.Errorf("%s has %d rows, not %d", name, len(got), len(want))
		return
	}
	for i := range want {
		if want[i] != got[i] {
			t.Errorf("%s has the row\n%.600s\nnot\n%.600s", name, got[i], want[i])
			return
		}
	}
}
