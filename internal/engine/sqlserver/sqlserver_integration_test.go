package sqlserver

import (
	"context"
	"errors"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// servers names each SQL Server the suites run against by its year, with the variable that holds its URL: the
// newest, and the older versions most servers run.
var servers = map[string]string{
	"2025": "DBSELECT_TEST_SQLSERVER_URL",
	"2022": "DBSELECT_TEST_SQLSERVER2022_URL",
	"2019": "DBSELECT_TEST_SQLSERVER2019_URL",
}

// eachServer runs test against each server whose URL is set.
func eachServer(t *testing.T, test func(t *testing.T, year, url string)) {
	for year, env := range servers {
		t.Run(year, func(t *testing.T) {
			t.Parallel()
			url := os.Getenv(env)
			if url == "" {
				t.Skipf("%s is not set", env)
			}
			test(t, year, url)
		})
	}
}

// eachOwned runs test, beside the other tests, against a database of its own on each server whose URL is set: a schema
// change holds up every other session's read of its database's catalog.
func eachOwned(t *testing.T, test func(t *testing.T, year, url string)) {
	t.Parallel()
	eachServer(t, func(t *testing.T, year, url string) { test(t, year, owned(t, url)) })
}

// eachAlone is eachOwned with no other test beside it. An index report gives up after a second, and the tests beside it
// take the server's memory for compiling: one that waits for some of it holds a system view locked in every database.
func eachAlone(t *testing.T, test func(t *testing.T, year, url string)) {
	eachServer(t, func(t *testing.T, year, url string) { test(t, year, owned(t, url)) })
}

// owned makes the test's own database as dev/sqlserver-init.sql makes the suite's, and returns its URL. Its log waits for
// no disk.
func owned(t *testing.T, raw string) string {
	t.Helper()
	name, _, _ := strings.Cut(t.Name(), "/")
	name = "dbselect_" + strings.ToLower(name)
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	query := u.Query()
	query.Set("database", name)
	u.RawQuery = query.Encode()
	if enginetest.FillsAgain() {
		return u.String()
	}
	admin := enginetest.OpenURL(t, Driver{}, enginetest.As(t, raw, "sa", "Dbselect-sa-1"))
	drop := "IF DB_ID('" + name + "') IS NOT NULL BEGIN ALTER DATABASE " + name + " SET SINGLE_USER WITH ROLLBACK IMMEDIATE DROP DATABASE " + name + " END"
	t.Cleanup(func() { enginetest.Exec(t, admin, drop) })
	enginetest.Exec(t, admin, drop, "CREATE DATABASE "+name,
		"ALTER DATABASE "+name+" SET DELAYED_DURABILITY = FORCED",
		"ALTER DATABASE "+name+" SET READ_COMMITTED_SNAPSHOT ON",
	)
	own := enginetest.OpenURL(t, Driver{}, enginetest.As(t, u.String(), "sa", "Dbselect-sa-1"))
	enginetest.Exec(t, own, "CREATE USER dbselect FOR LOGIN dbselect", "ALTER ROLE db_owner ADD MEMBER dbselect", "CREATE USER dbselect_plain FOR LOGIN dbselect_plain")
	own.Close()
	return u.String()
}

// Each statement is a batch of its own: a trigger, a view, and a procedure must each begin one.
var setup = []string{
	"DROP VIEW IF EXISTS grown",
	"DROP PROCEDURE IF EXISTS greet",
	"DROP SEQUENCE IF EXISTS tickets",
	"DROP PROCEDURE IF EXISTS twice",
	// The browser specs make it on the same server.
	"DROP PROCEDURE IF EXISTS e2e_routine",
	"DROP TABLE IF EXISTS pets, people, nokey, codes, audit, imported, altered, renamed, made, console_rows, docs",
	`CREATE TABLE people (
		id INT IDENTITY(1, 1) CONSTRAINT people_pk PRIMARY KEY,
		name NVARCHAR(100) NOT NULL CONSTRAINT people_name UNIQUE,
		score DECIMAL(5, 2) CONSTRAINT people_score_default DEFAULT 1.50,
		born DATE,
		photo VARBINARY(8),
		active BIT NOT NULL CONSTRAINT people_active_default DEFAULT 1,
		seen DATETIME2(3),
		doubled AS (score * 2),
		CONSTRAINT people_score CHECK (score >= 0)
	)`,
	"CREATE INDEX people_born ON people (born)",
	`CREATE TABLE pets (
		id INT IDENTITY PRIMARY KEY,
		owner_id INT NOT NULL,
		name NVARCHAR(50),
		CONSTRAINT pets_owner FOREIGN KEY (owner_id) REFERENCES people (id) ON DELETE CASCADE
	)`,
	"CREATE TABLE nokey (v NVARCHAR(20))",
	// A nullable key and a filtered one come first by name; the key of fewest columns is the row key.
	`CREATE TABLE codes (
		code NVARCHAR(10) NOT NULL, region NVARCHAR(10) NOT NULL, alt NVARCHAR(10), note NVARCHAR(20),
		CONSTRAINT codes_a_alt UNIQUE (alt), CONSTRAINT codes_b_pair UNIQUE (region, code), CONSTRAINT codes_c_code UNIQUE (code)
	)`,
	"CREATE UNIQUE INDEX codes_0_filtered ON codes (region) WHERE region = 'x'",
	"INSERT INTO codes (code, region, alt) VALUES (N'a', N'x', N'p'), (N'b', N'y', N'q')",
	"CREATE TABLE imported (id INT IDENTITY PRIMARY KEY, name NVARCHAR(100) NOT NULL UNIQUE, score DECIMAL(5, 2))",
	"CREATE TABLE audit (id INT IDENTITY PRIMARY KEY, note NVARCHAR(100))",
	"CREATE TABLE console_rows (v NVARCHAR(50))",
	"CREATE TRIGGER people_audit ON people AFTER DELETE AS INSERT INTO audit (note) SELECT name FROM deleted",
	"CREATE VIEW grown AS SELECT id, name FROM people WHERE born < '2000-01-01'",
	"CREATE PROCEDURE greet @who NVARCHAR(50) AS SELECT N'hi ' + @who AS greeting",
	"CREATE SEQUENCE tickets AS BIGINT START WITH 1",
	`INSERT INTO people (name, score, born, photo, seen) VALUES
		(N'Ada', 9.50, '1815-12-10', 0x00ff10, '2024-01-15 10:30:00.123'),
		(N'Grace', 8.25, '1906-12-09', NULL, NULL),
		(N'alan', 7.00, '1912-06-23', NULL, NULL),
		(N'Linus', 3.00, '1969-12-28', NULL, NULL),
		(N'Margaret', NULL, '1936-08-17', NULL, NULL),
		(N'100%_done', 0.50, '2001-01-01', NULL, NULL)`,
	"INSERT INTO pets (owner_id, name) VALUES (1, N'Byron')",
}

// openAs opens the test database at url as login, which init.sql makes: dbselect, or dbselect_plain.
func openAs(t *testing.T, url, login string) *DB {
	t.Helper()
	url = strings.Replace(url, "//dbselect:", "//"+login+":", 1)
	db, err := Driver{}.Open(t.Context(), engine.Params{URL: url, PoolSize: 4, ConnectTimeout: 10 * time.Second, ApplicationName: "dbselect/test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	return db.(*DB)
}

func prepared(t *testing.T, url string) *DB {
	t.Helper()
	db := openAs(t, url, "dbselect")
	for _, statement := range setup {
		if _, err := db.db.ExecContext(t.Context(), statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	return db
}

func cell(text string) *dbselectv1.Cell {
	return dbselectv1.Cell_builder{Text: proto.String(text)}.Build()
}

func key(text string) *dbselectv1.RowKey {
	return dbselectv1.RowKey_builder{Cells: []*dbselectv1.Cell{cell(text)}}.Build()
}

func change(column string, value *dbselectv1.Cell) *dbselectv1.CellChange {
	return dbselectv1.CellChange_builder{Column: proto.String(column), Value: value}.Build()
}

// commit plans a table's changes and applies them, as the service does.
func commit(ctx context.Context, db *DB, name string, c engine.Changes) error {
	stmts, err := db.Plan(ctx, "dbo", name, c)
	if err != nil {
		return err
	}
	return db.Apply(ctx, stmts)
}

// alter plans a table's structure changes and applies them, as the service does.
func alter(ctx context.Context, db *DB, name string, changes ...*dbselectv1.TableChange) (int, error) {
	stmts, err := db.PlanAlter(ctx, "dbo", name, changes)
	if err != nil {
		return 0, err
	}
	return db.ApplyDDL(ctx, stmts)
}

type events []*dbselectv1.ExecuteQueryResponse

func (e events) kinds() string {
	kinds := make([]string, len(e))
	for i, ev := range e {
		switch {
		case ev.HasStarted():
			kinds[i] = "started"
		case ev.HasColumns():
			kinds[i] = "columns"
		case ev.HasRows():
			kinds[i] = "rows"
		case ev.HasResultDone():
			kinds[i] = "result_done"
		case ev.HasDone():
			kinds[i] = "done"
		case ev.HasFailed():
			kinds[i] = "failed"
		case ev.HasFinished():
			kinds[i] = "finished"
		}
	}
	return strings.Join(kinds, " ")
}

func (e events) failed() *dbselectv1.QueryError {
	for _, ev := range e {
		if ev.HasFailed() {
			return ev.GetFailed().GetError()
		}
	}
	return nil
}

// results is each result set's number, in the order the events give them.
func (e events) results() []uint32 {
	var out []uint32
	for _, ev := range e {
		if ev.HasColumns() {
			out = append(out, ev.GetColumns().GetResult())
		}
	}
	return out
}

func (e events) resultDone() []*dbselectv1.ResultDone {
	var out []*dbselectv1.ResultDone
	for _, ev := range e {
		if ev.HasResultDone() {
			out = append(out, ev.GetResultDone())
		}
	}
	return out
}

func (e events) done() []*dbselectv1.StatementDone {
	var out []*dbselectv1.StatementDone
	for _, ev := range e {
		if ev.HasDone() {
			out = append(out, ev.GetDone())
		}
	}
	return out
}

func run(ctx context.Context, db *DB, p engine.ExecParams) (events, error) {
	var out events
	err := engine.Run(ctx, db, p, func(e *dbselectv1.ExecuteQueryResponse) error {
		out = append(out, e)
		return nil
	})
	return out, err
}

func count(t *testing.T, db *DB, table, where string) uint64 {
	t.Helper()
	n, err := db.Count(t.Context(), "dbo", table, nil, where)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// manyRows is a read of more rows than a socket's buffers hold, so the server is still sending them when the
// read ends.
var manyRows = enginetest.Reads{SQL: "SELECT TOP 200000 a.object_id FROM sys.all_columns a CROSS JOIN sys.all_columns b", Rows: 200000}

func TestServer(t *testing.T) {
	eachOwned(t, testServer)
}

func testServer(t *testing.T, year, url string) {
	db := prepared(t, url)
	const own = "dbselect_testserver"
	ctx := t.Context()

	t.Run("info names the server", func(t *testing.T) {
		info := db.Info()
		if info.Engine != dbselectv1.Engine_ENGINE_SQLSERVER || !strings.HasPrefix(info.ServerVersion, year+" (") ||
			info.Database != own || info.DefaultSchema != "dbo" || info.Username != "dbselect" || info.Port == 0 {
			t.Errorf("info = %+v", info)
		}
		enginetest.Holds(t, Driver{}, db)
	})

	t.Run("a read-only session is refused", func(t *testing.T) {
		_, err := Driver{}.Open(ctx, engine.Params{URL: url, ReadOnly: true})
		if !errors.Is(err, engine.ErrUnsupported) {
			t.Errorf("err = %v", err)
		}
	})

	t.Run("databases, and another opened", func(t *testing.T) {
		databases, err := db.Databases(ctx)
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]*dbselectv1.Database{}
		for _, d := range databases {
			got[d.GetName()] = d
		}
		if d := got[own]; !d.GetCurrent() || !d.GetAllowConnections() || d.GetOwner() != "sa" {
			t.Errorf("%s = %v", own, d)
		}
		if d := got["master"]; d.GetCurrent() || !d.GetAllowConnections() {
			t.Errorf("master = %v", d)
		}
		clone, err := db.Clone(ctx, "master")
		if err != nil {
			t.Fatal(err)
		}
		defer clone.Close()
		if info := clone.Info(); info.Database != "master" || info.Username != "dbselect" {
			t.Errorf("clone info = %+v", info)
		}
	})

	t.Run("the catalog names what a star leaves out", func(t *testing.T) {
		if _, err := db.db.ExecContext(ctx, `CREATE TABLE veiled (id INT PRIMARY KEY,
			since DATETIME2 GENERATED ALWAYS AS ROW START HIDDEN NOT NULL, until DATETIME2 GENERATED ALWAYS AS ROW END HIDDEN NOT NULL,
			PERIOD FOR SYSTEM_TIME (since, until))`); err != nil {
			t.Fatal(err)
		}
		defer func() { _, _ = db.db.ExecContext(ctx, "DROP TABLE veiled") }()
		schemas, err := db.Catalog(ctx, false)
		if err != nil {
			t.Fatal(err)
		}
		omits := map[string][]string{}
		for _, s := range schemas {
			for _, r := range s.GetRelations() {
				if s.GetName() == "dbo" {
					omits[r.GetName()] = r.GetStarOmits()
				}
			}
		}
		if !slices.Equal(omits["veiled"], []string{"since", "until"}) || len(omits["people"]) != 0 {
			t.Errorf("a star leaves out %v", omits)
		}
	})

	t.Run("catalog", func(t *testing.T) {
		schemas, err := db.Catalog(ctx, false)
		if err != nil {
			t.Fatal(err)
		}
		var dbo *dbselectv1.Schema
		for _, s := range schemas {
			if s.GetSystem() {
				t.Errorf("system schema %s listed", s.GetName())
			}
			if s.GetName() == "dbo" {
				dbo = s
			}
		}
		if dbo == nil {
			t.Fatalf("no dbo in %v", schemas)
		}
		relations := map[string]*dbselectv1.Relation{}
		for _, r := range dbo.GetRelations() {
			relations[r.GetName()] = r
		}
		people, grown := relations["people"], relations["grown"]
		if people.GetKind() != dbselectv1.RelationKind_RELATION_KIND_TABLE || people.GetEstimatedRows() != 6 ||
			!slices.Equal(people.GetColumns(), []string{"id", "name", "score", "born", "photo", "active", "seen", "doubled"}) {
			t.Errorf("people = %v", people)
		}
		if grown.GetKind() != dbselectv1.RelationKind_RELATION_KIND_VIEW || grown.GetEstimatedRows() != -1 {
			t.Errorf("grown = %v", grown)
		}
		routines := dbo.GetRoutines()
		if len(routines) != 1 || routines[0].GetName() != "greet" || routines[0].GetKind() != dbselectv1.RoutineKind_ROUTINE_KIND_PROCEDURE || routines[0].GetArguments() != "@who nvarchar" {
			t.Errorf("routines = %v", routines)
		}
		if seqs := dbo.GetSequences(); len(seqs) != 1 || seqs[0].GetName() != "tickets" || seqs[0].GetDataType() != "bigint" {
			t.Errorf("sequences = %v", seqs)
		}

		all, err := db.Catalog(ctx, true)
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(all, func(s *dbselectv1.Schema) bool { return s.GetName() == "sys" })
		if i < 0 || !all[i].GetSystem() || len(all[i].GetRelations()) == 0 {
			t.Errorf("sys is not listed as the system's")
		}
	})

	t.Run("relation", func(t *testing.T) {
		r, err := db.Relation(ctx, "dbo", "people")
		if err != nil {
			t.Fatal(err)
		}
		columns := map[string]*dbselectv1.ColumnDetails{}
		for _, c := range r.GetColumns() {
			columns[c.GetName()] = c
		}
		checks := map[string]bool{
			"id is the identity key":    columns["id"].GetDataType() == "int" && columns["id"].GetIdentity() == "identity" && columns["id"].GetPrimaryKey(),
			"name takes no NULL":        columns["name"].GetDataType() == "nvarchar(100)" && !columns["name"].GetNullable(),
			"score keeps its default":   columns["score"].GetDataType() == "decimal(5,2)" && columns["score"].GetDefaultValue() == "((1.50))",
			"seen has its precision":    columns["seen"].GetDataType() == "datetime2(3)" && columns["seen"].GetCategory() == dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME,
			"photo is binary":           columns["photo"].GetDataType() == "varbinary(8)" && columns["photo"].GetCategory() == dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY,
			"doubled is computed":       columns["doubled"].GetGenerated() == "([score]*(2))",
			"the primary key":           slices.Equal(r.GetPrimaryKey(), []string{"id"}) && slices.Equal(r.GetRowKey(), []string{"id"}),
			"a trigger":                 len(r.GetTriggers()) == 1 && r.GetTriggers()[0].GetName() == "people_audit" && r.GetTriggers()[0].GetEnabled(),
			"an estimate and its sizes": r.GetEstimatedRows() == 6 && r.GetSizeBytes() > 0 && r.GetTotalSizeBytes() >= r.GetSizeBytes(),
		}
		for name, ok := range checks {
			if !ok {
				t.Errorf("%s: %v", name, r)
			}
		}
		definitions := map[string]string{}
		for _, c := range r.GetConstraints() {
			definitions[c.GetName()] = c.GetDefinition()
			if c.GetName() == "people_score" && !slices.Equal(c.GetColumns(), []string{"score"}) {
				t.Errorf("the check's columns = %q", c.GetColumns())
			}
		}
		for name, want := range map[string]string{
			"people_pk":    "PRIMARY KEY ([id])",
			"people_name":  "UNIQUE ([name])",
			"people_score": "CHECK (([score]>=(0)))",
		} {
			if definitions[name] != want {
				t.Errorf("%s = %q, want %q", name, definitions[name], want)
			}
		}
		indexes := map[string]string{}
		for _, i := range r.GetIndexes() {
			indexes[i.GetName()] = i.GetDefinition()
		}
		if indexes["people_born"] != "CREATE NONCLUSTERED INDEX [people_born] ON [dbo].[people] ([born])" || indexes["people_pk"] != "PRIMARY KEY CLUSTERED ([id])" {
			t.Errorf("indexes = %v", indexes)
		}

		pets, err := db.Relation(ctx, "dbo", "pets")
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(pets.GetConstraints(), func(c *dbselectv1.Constraint) bool { return c.GetName() == "pets_owner" })
		if i < 0 || pets.GetConstraints()[i].GetDefinition() != "FOREIGN KEY ([owner_id]) REFERENCES [dbo].[people] ([id]) ON DELETE CASCADE" {
			t.Errorf("pets constraints = %v", pets.GetConstraints())
		}

		grown, err := db.Relation(ctx, "dbo", "grown")
		if err != nil || grown.GetKind() != dbselectv1.RelationKind_RELATION_KIND_VIEW || !strings.HasPrefix(grown.GetDefinition(), "CREATE VIEW grown") {
			t.Errorf("grown = %v, %v", grown, err)
		}
		if _, err := db.Relation(ctx, "dbo", "nothere"); !errors.Is(err, engine.ErrRelationNotFound) {
			t.Errorf("an unknown relation: %v", err)
		}
	})

	t.Run("row key", func(t *testing.T) {
		tests := map[string]struct {
			table string
			want  []string
		}{
			"the primary key":                {table: "people", want: []string{"id"}},
			"the unique key of fewest parts": {table: "codes", want: []string{"code"}},
			"none":                           {table: "nokey"},
		}
		for name, tt := range tests {
			t.Run(name, func(t *testing.T) {
				r, err := db.Relation(ctx, "dbo", tt.table)
				if err != nil || !slices.Equal(r.GetRowKey(), tt.want) {
					t.Errorf("row key = %v, %v", r.GetRowKey(), err)
				}
			})
		}
	})

	t.Run("rows", func(t *testing.T) {
		byName := []*dbselectv1.SortKey{dbselectv1.SortKey_builder{Column: proto.String("name")}.Build()}
		result, rowCount, err := db.Rows(ctx, engine.RowsParams{Schema: "dbo", Name: "people", Limit: 2, Offset: 1, Sort: byName, ExactCountThreshold: 100})
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, row := range result.GetRows() {
			got = append(got, row.GetCells()[1].GetText())
		}
		if !slices.Equal(got, []string{"Ada", "alan"}) || rowCount.GetValue() != 6 || !rowCount.GetExact() {
			t.Errorf("page = %v, count = %v", got, rowCount)
		}

		_, estimated, err := db.Rows(ctx, engine.RowsParams{Schema: "dbo", Name: "people", Limit: 1})
		if err != nil || estimated.GetValue() != 6 || estimated.GetExact() {
			t.Errorf("estimate = %v, %v", estimated, err)
		}

		t.Run("pages in the row key's order", func(t *testing.T) {
			enginetest.KeyOrder(t, enginetest.Ordered{
				DB: db, Schema: "dbo", Name: "paged", Table: "paged",
				Create: "CREATE TABLE paged (code NVARCHAR(10) NOT NULL PRIMARY KEY NONCLUSTERED, n INT NOT NULL, kind NVARCHAR(10) NOT NULL)",
			})
		})

		contains := []*dbselectv1.ColumnFilter{dbselectv1.ColumnFilter_builder{Column: proto.String("name"), Contains: proto.String("%_D")}.Build()}
		result, rowCount, err = db.Rows(ctx, engine.RowsParams{Schema: "dbo", Name: "people", Limit: 10, Filters: contains})
		if err != nil || len(result.GetRows()) != 1 || result.GetRows()[0].GetCells()[1].GetText() != "100%_done" || rowCount.GetValue() != 1 {
			t.Errorf("contains %%_D = %v, %v, %v", result.GetRows(), rowCount, err)
		}

		result, _, err = db.Rows(ctx, engine.RowsParams{Schema: "dbo", Name: "people", Limit: 1, Where: "name = 'Ada'"})
		if err != nil {
			t.Fatal(err)
		}
		texts := map[string]string{}
		for i, c := range result.GetColumns() {
			texts[c.GetName()] = result.GetRows()[0].GetCells()[i].GetText()
		}
		want := map[string]string{"score": "9.50", "born": "1815-12-10", "photo": `\x00ff10`, "active": "1", "seen": "2024-01-15 10:30:00.123", "doubled": "19.00"}
		for column, text := range want {
			if texts[column] != text {
				t.Errorf("%s = %q, want %q", column, texts[column], text)
			}
		}

		values, truncated, err := db.DistinctValues(ctx, "dbo", "people", "active", 5)
		if err != nil || truncated || len(values) != 1 || values[0].GetValue().GetText() != "1" || values[0].GetCount() != 6 {
			t.Errorf("distinct = %v, %v, %v", values, truncated, err)
		}
	})

	t.Run("edits by row key", func(t *testing.T) {
		err := commit(ctx, db, "people", engine.Changes{
			Updates: []*dbselectv1.RowUpdate{dbselectv1.RowUpdate_builder{Key: key("2"), Changes: []*dbselectv1.CellChange{change("score", cell("8.75"))}}.Build()},
			Deletes: []*dbselectv1.RowKey{key("4")},
			Inserts: []*dbselectv1.NewRow{dbselectv1.NewRow_builder{Values: []*dbselectv1.CellChange{change("name", cell("Barbara"))}}.Build()},
		})
		if err != nil {
			t.Fatal(err)
		}
		if count(t, db, "people", "score = 8.75 AND name = 'Grace'") != 1 || count(t, db, "people", "name = 'Linus'") != 0 ||
			count(t, db, "people", "name = 'Barbara' AND score = 1.50") != 1 || count(t, db, "audit", "note = 'Linus'") != 1 {
			t.Error("the commit did not land")
		}
		if err := commit(ctx, db, "audit", engine.Changes{Inserts: []*dbselectv1.NewRow{dbselectv1.NewRow_builder{}.Build()}}); err != nil {
			t.Errorf("a row of defaults: %v", err)
		}
		if err := commit(ctx, db, "codes", engine.Changes{Updates: []*dbselectv1.RowUpdate{dbselectv1.RowUpdate_builder{Key: key("b"), Changes: []*dbselectv1.CellChange{change("note", cell("by code"))}}.Build()}}); err != nil || count(t, db, "codes", "note = 'by code'") != 1 {
			t.Errorf("an edit by the unique key: %v", err)
		}
		if err := commit(ctx, db, "nokey", engine.Changes{Deletes: []*dbselectv1.RowKey{key("x")}}); !errors.Is(err, engine.ErrNoRowKey) {
			t.Errorf("a table without a row key: %v", err)
		}
		err = commit(ctx, db, "people", engine.Changes{Deletes: []*dbselectv1.RowKey{key("999")}})
		if err == nil || !strings.Contains(err.Error(), "matched 0 rows") {
			t.Errorf("a row that is gone: %v", err)
		}
	})

	t.Run("import", func(t *testing.T) {
		row := func(name, score string) *dbselectv1.Row {
			return dbselectv1.Row_builder{Cells: []*dbselectv1.Cell{cell(name), cell(score)}}.Build()
		}
		imp, err := db.BeginImport(ctx, "dbo", "imported", []string{"name", "score"})
		if err != nil {
			t.Fatal(err)
		}
		if err := imp.Insert(ctx, []*dbselectv1.Row{row("one", "1"), row("two", "2")}); err != nil {
			t.Fatal(err)
		}
		if err := imp.Commit(ctx); err != nil || count(t, db, "imported", "") != 2 {
			t.Fatalf("commit: %v", err)
		}

		imp, err = db.BeginImport(ctx, "dbo", "imported", []string{"name", "score"})
		if err != nil {
			t.Fatal(err)
		}
		err = imp.Insert(ctx, []*dbselectv1.Row{row("three", "3"), row("four", "4"), row("three", "5")})
		var refused *engine.RowError
		if !errors.As(err, &refused) || refused.Row != 3 || db.Describe(refused.Err).GetCode() != "2627" {
			t.Errorf("a repeated name: %v", err)
		}
		if n := count(t, db, "imported", ""); n != 2 {
			t.Errorf("%d rows after the refusal, want the first import's 2", n)
		}
	})

	t.Run("the json type", func(t *testing.T) {
		// SQL Server 2025 is version 17, the first with the type.
		if v := db.Info().ServerVersion; !strings.Contains(v, "(17.") && !strings.Contains(v, "(18.") {
			t.Skipf("%s has no json type", v)
		}
		for _, statement := range []string{
			"DROP TABLE IF EXISTS docs",
			"CREATE TABLE docs (id INT PRIMARY KEY, body JSON)",
			`INSERT INTO docs VALUES (1, N'{"n": 9007199254740993, "tag": "alpha"}'), (2, N'{"tag": "beta"}'), (3, NULL)`,
		} {
			if _, err := db.db.ExecContext(ctx, statement); err != nil {
				t.Fatalf("%s: %v", statement, err)
			}
		}
		body := func(where string) string {
			t.Helper()
			result, _, err := db.Rows(ctx, engine.RowsParams{Schema: "dbo", Name: "docs", Limit: 1, Where: where})
			if err != nil || len(result.GetRows()) != 1 {
				t.Fatalf("%s: %v, %v", where, result, err)
			}
			if c := result.GetColumns()[1]; c.GetCategory() != dbselectv1.TypeCategory_TYPE_CATEGORY_JSON {
				t.Errorf("body is %s %s, want the JSON category, which opens the JSON editor", c.GetDataType(), c.GetCategory())
			}
			return result.GetRows()[0].GetCells()[1].GetText()
		}
		if got := body("id = 1"); got != `{"n":9007199254740993,"tag":"alpha"}` {
			t.Errorf("browsed = %s", got)
		}

		err := commit(ctx, db, "docs", engine.Changes{Updates: []*dbselectv1.RowUpdate{dbselectv1.RowUpdate_builder{Key: key("1"), Changes: []*dbselectv1.CellChange{change("body", cell(`{"n": 9007199254740993, "tag": "gamma"}`))}}.Build()}})
		if err != nil {
			t.Fatal(err)
		}
		if got := body("id = 1"); got != `{"n":9007199254740993,"tag":"gamma"}` {
			t.Errorf("committed = %s, want the 64-bit number whole", got)
		}
		err = commit(ctx, db, "docs", engine.Changes{Updates: []*dbselectv1.RowUpdate{dbselectv1.RowUpdate_builder{Key: key("2"), Changes: []*dbselectv1.CellChange{change("body", cell(`{"tag":`))}}.Build()}})
		if err == nil {
			t.Error("text that is not JSON was committed")
		}

		contains := []*dbselectv1.ColumnFilter{dbselectv1.ColumnFilter_builder{Column: proto.String("body"), Contains: proto.String("GAMMA")}.Build()}
		result, rowCount, err := db.Rows(ctx, engine.RowsParams{Schema: "dbo", Name: "docs", Limit: 10, Filters: contains})
		if err != nil || len(result.GetRows()) != 1 || result.GetRows()[0].GetCells()[0].GetText() != "1" || rowCount.GetValue() != 1 {
			t.Errorf("contains GAMMA = %v, %v, %v", result.GetRows(), rowCount, err)
		}

		values, truncated, err := db.DistinctValues(ctx, "dbo", "docs", "body", 5)
		var texts []string
		for _, v := range values {
			texts = append(texts, v.GetValue().GetText())
		}
		if err != nil || truncated || !slices.Contains(texts, `{"tag":"beta"}`) || len(values) != 3 {
			t.Errorf("distinct = %v, %v, %v", values, truncated, err)
		}

		imp, err := db.BeginImport(ctx, "dbo", "docs", []string{"id", "body"})
		if err != nil {
			t.Fatal(err)
		}
		if err := imp.Insert(ctx, []*dbselectv1.Row{dbselectv1.Row_builder{Cells: []*dbselectv1.Cell{cell("4"), cell(`{"list": [1, 2], "big": 18446744073709551615}`)}}.Build()}); err != nil {
			t.Fatal(err)
		}
		if err := imp.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		if got := body("id = 4"); got != `{"list":[1,2],"big":18446744073709551615}` {
			t.Errorf("imported = %s", got)
		}
	})

	t.Run("schema changes in one transaction", func(t *testing.T) {
		for _, statement := range []string{
			"DROP TABLE IF EXISTS altered, renamed",
			"CREATE TABLE altered (id INT CONSTRAINT altered_pk PRIMARY KEY, a NVARCHAR(10), b INT CONSTRAINT altered_b_default DEFAULT 5)",
			"INSERT INTO altered (id, a) VALUES (1, N'x')",
		} {
			if _, err := db.db.ExecContext(ctx, statement); err != nil {
				t.Fatal(err)
			}
		}
		add := func(name, dataType string) *dbselectv1.TableChange {
			return dbselectv1.TableChange_builder{AddColumn: dbselectv1.ColumnSpec_builder{Name: proto.String(name), DataType: proto.String(dataType), Nullable: proto.Bool(true)}.Build()}.Build()
		}
		n, err := alter(ctx, db, "altered",
			add("c", "INT"),
			dbselectv1.TableChange_builder{RenameColumn: dbselectv1.RenameColumn_builder{Name: proto.String("a"), NewName: proto.String("aa")}.Build()}.Build(),
			dbselectv1.TableChange_builder{AlterColumn: dbselectv1.AlterColumn_builder{Name: proto.String("b"), DataType: proto.String("BIGINT"), Nullable: proto.Bool(false)}.Build()}.Build(),
			dbselectv1.TableChange_builder{AddConstraint: dbselectv1.ConstraintSpec_builder{Name: proto.String("altered_c"), Kind: dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE.Enum(), Columns: []string{"c"}}.Build()}.Build(),
			dbselectv1.TableChange_builder{AddIndex: dbselectv1.IndexSpec_builder{Name: proto.String("altered_aa"), Columns: []string{"aa"}}.Build()}.Build(),
		)
		if err != nil {
			t.Fatalf("%d applied: %v", n, err)
		}
		r, err := db.Relation(ctx, "dbo", "altered")
		if err != nil {
			t.Fatal(err)
		}
		columns := map[string]*dbselectv1.ColumnDetails{}
		for _, c := range r.GetColumns() {
			columns[c.GetName()] = c
		}
		if columns["aa"] == nil || columns["a"] != nil || columns["c"] == nil || columns["b"].GetDataType() != "bigint" ||
			columns["b"].GetNullable() || columns["b"].GetDefaultValue() != "((5))" {
			t.Errorf("columns = %v", r.GetColumns())
		}
		if !slices.ContainsFunc(r.GetIndexes(), func(i *dbselectv1.Index) bool { return i.GetName() == "altered_aa" }) ||
			!slices.ContainsFunc(r.GetConstraints(), func(c *dbselectv1.Constraint) bool { return c.GetName() == "altered_c" }) {
			t.Errorf("indexes = %v, constraints = %v", r.GetIndexes(), r.GetConstraints())
		}

		defaults := dbselectv1.TableChange_builder{AlterColumn: dbselectv1.AlterColumn_builder{Name: proto.String("b"), DefaultValue: proto.String("7")}.Build()}.Build()
		drops := []*dbselectv1.TableChange{
			dbselectv1.TableChange_builder{DropConstraint: dbselectv1.DropConstraint_builder{Name: proto.String("altered_c"), Kind: dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE.Enum()}.Build()}.Build(),
			dbselectv1.TableChange_builder{DropIndex: proto.String("altered_aa")}.Build(),
			dbselectv1.TableChange_builder{DropColumn: proto.String("c")}.Build(),
			defaults,
			dbselectv1.TableChange_builder{RenameTable: proto.String("renamed")}.Build(),
		}
		if n, err := alter(ctx, db, "altered", drops...); err != nil {
			t.Fatalf("%d applied: %v", n, err)
		}
		r, err = db.Relation(ctx, "dbo", "renamed")
		if err != nil || len(r.GetColumns()) != 3 || r.GetColumns()[2].GetDefaultValue() != "((7))" || len(r.GetIndexes()) != 1 {
			t.Errorf("renamed = %v, %v", r, err)
		}

		// The second change is refused: the first is taken back with it.
		n, err = alter(ctx, db, "renamed", add("z", "INT"), add("z", "INT"))
		if err == nil || n != 0 || db.Describe(err) == nil {
			t.Errorf("a refused change: %d applied, %v", n, err)
		}
		if r, _ := db.Relation(ctx, "dbo", "renamed"); len(r.GetColumns()) != 3 {
			t.Errorf("the change before the refused one stayed: %v", r.GetColumns())
		}
	})

	t.Run("create and drop a table", func(t *testing.T) {
		stmts, err := db.PlanCreate("dbo", "made", dbselectv1.TableSpec_builder{
			Columns: []*dbselectv1.ColumnSpec{
				dbselectv1.ColumnSpec_builder{Name: proto.String("id"), DataType: proto.String("int IDENTITY(1,1)")}.Build(),
				dbselectv1.ColumnSpec_builder{Name: proto.String("label"), DataType: proto.String("nvarchar(20)"), Nullable: proto.Bool(true)}.Build(),
			},
			PrimaryKey: []string{"id"},
		}.Build())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.ApplyDDL(ctx, stmts); err != nil {
			t.Fatal(err)
		}
		if r, err := db.Relation(ctx, "dbo", "made"); err != nil || !slices.Equal(r.GetRowKey(), []string{"id"}) {
			t.Errorf("made = %v, %v", r, err)
		}
		stmts, _ = db.PlanDrop("dbo", "made")
		if _, err := db.ApplyDDL(ctx, stmts); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Relation(ctx, "dbo", "made"); !errors.Is(err, engine.ErrRelationNotFound) {
			t.Errorf("after the drop: %v", err)
		}
	})

	t.Run("parameters", func(t *testing.T) {
		enginetest.BindsParameters(t, enginetest.Parameters{
			DB:       db,
			Table:    "nokey",
			Decimal:  "12345678901234567890.123456789",
			Exponent: "1500",
			True:     "1",
			Date:     "2026-01-31",
			DateTime: "2026-01-31 14:30:00",
			Zoned:    "2026-01-31 14:30:00.25 +02:00",
			Explains: true,
			Limit:    "SELECT v FROM nokey ORDER BY v OFFSET 0 ROWS FETCH NEXT :n ROWS ONLY",
		})
	})

	t.Run("a console", func(t *testing.T) {
		enginetest.Console(t, enginetest.Consoles{
			DB:        db,
			Schema:    "dbo",
			Name:      "console_rows",
			Table:     "[dbo].[console_rows]",
			Begin:     "BEGIN TRANSACTION",
			Sleep:     "WAITFOR DELAY '00:00:30'",
			Cancelled: dbselectv1.TransactionState_TRANSACTION_STATE_OPEN,
			Many:      manyRows,
			Returning: "INSERT INTO [dbo].[console_rows] (v) OUTPUT inserted.v SELECT TOP 10 'console' FROM sys.all_columns",
		})
	})

	t.Run("cascade", func(t *testing.T) {
		proxied, trips := enginetest.RoundTrips(t, url)
		enginetest.Cascade(t, enginetest.Cascades{DB: openAs(t, proxied, "dbselect"), RoundTrips: trips})
	})

	t.Run("explain", func(t *testing.T) {
		got, err := run(ctx, db, engine.ExecParams{SQL: "SELECT p.name FROM people p JOIN pets x ON x.owner_id = p.id WHERE p.id = 1 ORDER BY x.name", MaxRows: 10, Explain: dbselectv1.ExplainMode_EXPLAIN_MODE_PLAN})
		if err != nil || got.kinds() != "started done finished" {
			t.Fatalf("events = %s: %v %v", got.kinds(), got, err)
		}
		plan := got[1].GetDone().GetPlan()
		var reads []*dbselectv1.PlanNode
		for _, n := range enginetest.PlanNodes(plan.GetRoot()) {
			if len(n.GetMeasures()) > 0 || len(n.GetWarnings()) > 0 {
				t.Errorf("a plan not run measured %v", n)
			}
			if n.GetRelation() != "" {
				reads = append(reads, n)
			}
		}
		seeks := 0
		for _, n := range reads {
			if !n.HasEstimatedRows() || !n.HasCost() || n.HasActualRows() {
				t.Errorf("read = %v", n)
			}
			for _, p := range n.GetProperties() {
				if p.GetName() == "Seek" && strings.Contains(p.GetValue(), "p.id = (1)") {
					seeks++
				}
			}
		}
		if plan.GetRoot().GetOperation() != "SELECT" || len(reads) < 2 || seeks != 1 || plan.HasExecutionMillis() ||
			!strings.HasPrefix(plan.GetRaw(), "<ShowPlanXML") {
			t.Errorf("plan = %v", plan)
		}

		// STATISTICS XML runs a write and takes it back; inside a transaction, only the write.
		console, err := db.Console(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer console.Close()
		enginetest.Run(t, console, "BEGIN TRANSACTION")
		enginetest.Run(t, console, "INSERT INTO nokey VALUES ('kept')")
		var analyzed events
		if err := console.Execute(ctx, engine.ExecParams{SQL: "INSERT INTO nokey VALUES ('analyzed')", MaxRows: 10, Explain: dbselectv1.ExplainMode_EXPLAIN_MODE_ANALYZE}, func(e *dbselectv1.ExecuteQueryResponse) error {
			analyzed = append(analyzed, e)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if analyzed.kinds() != "started done finished" || !analyzed[1].GetDone().GetPlan().HasExecutionMillis() ||
			!analyzed[1].GetDone().GetPlan().GetRoot().GetChildren()[0].HasActualRows() ||
			analyzed[2].GetFinished().GetTransaction() != dbselectv1.TransactionState_TRANSACTION_STATE_OPEN {
			t.Fatalf("events = %s: %v", analyzed.kinds(), analyzed)
		}
		if n, err := db.Count(ctx, "dbo", "nokey", nil, "v = 'analyzed'"); err != nil || n != 0 {
			t.Errorf("analyze kept %d rows: %v", n, err)
		}
		if err := console.(engine.Transactor).Commit(ctx); err != nil {
			t.Fatal(err)
		}
		if n := count(t, db, "nokey", "v IN ('kept', 'analyzed')"); n != 1 {
			t.Errorf("after commit: %d rows", n)
		}
	})

	t.Run("explain analyze measures a sort that spills", func(t *testing.T) {
		console, err := db.Console(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer console.Close()
		enginetest.Run(t, console, "CREATE TABLE #sorted (id INT IDENTITY PRIMARY KEY, v NVARCHAR(200))")
		enginetest.Run(t, console, "INSERT INTO #sorted (v) SELECT TOP 20000 REPLICATE(CONVERT(NVARCHAR(36), NEWID()), 3) FROM sys.all_objects a CROSS JOIN sys.all_objects b")
		var analyzed events
		if err := console.Execute(ctx, engine.ExecParams{
			SQL:     "SELECT COUNT(*) FROM (SELECT v, ROW_NUMBER() OVER (ORDER BY v) rn FROM #sorted) x WHERE rn % 7 = 0 OPTION (MAX_GRANT_PERCENT = 0.0001, MAXDOP 1, USE HINT('DISALLOW_BATCH_MODE'))",
			MaxRows: 10,
			Explain: dbselectv1.ExplainMode_EXPLAIN_MODE_ANALYZE,
		}, func(e *dbselectv1.ExecuteQueryResponse) error {
			analyzed = append(analyzed, e)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if analyzed.kinds() != "started done finished" {
			t.Fatalf("events = %s: %v", analyzed.kinds(), analyzed)
		}
		var sort, scan *dbselectv1.PlanNode
		for _, n := range enginetest.PlanNodes(analyzed[1].GetDone().GetPlan().GetRoot()) {
			switch {
			case n.GetOperation() == "Sort":
				sort = n
			case strings.HasSuffix(n.GetRelation(), "#sorted"):
				scan = n
			}
		}
		if sort == nil || !slices.Contains(sort.GetWarnings(), dbselectv1.PlanWarning_PLAN_WARNING_SPILL) ||
			engine.MeasureOf(sort, engine.MeasureDisk).GetValue() <= 0 || engine.MeasureOf(sort, engine.MeasureMemory).GetValue() <= 0 {
			t.Errorf("sort = %v", sort)
		}
		if read := engine.MeasureOf(scan, engine.MeasureRead).GetValue(); read <= 0 || int(read)%pageSize != 0 {
			t.Errorf("scan = %v", scan)
		}
	})

	t.Run("activity, and a session it cannot end", func(t *testing.T) {
		console, err := db.Console(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer console.Close()
		runCtx, stop := context.WithCancel(ctx)
		defer stop()
		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = console.Execute(runCtx, engine.ExecParams{SQL: "WAITFOR DELAY '00:00:20' /* dbselect_activity */", MaxRows: 1}, func(*dbselectv1.ExecuteQueryResponse) error { return nil })
		}()
		var waiter *dbselectv1.BackendActivity
		for deadline := time.Now().Add(5 * time.Second); waiter == nil && time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
			listed, err := db.Activity(ctx)
			backends := listed.Backends
			if err != nil {
				t.Fatal(err)
			}
			for _, b := range backends {
				if strings.Contains(b.GetQuery(), "dbselect_activity") && !strings.Contains(b.GetQuery(), "dm_exec_sessions") {
					waiter = b
				}
			}
		}
		if waiter == nil {
			t.Fatal("the waiting statement is not listed")
		}
		if waiter.GetState() != "active" || !waiter.GetIsSelf() || !waiter.GetClient() || waiter.GetUsername() != "dbselect" ||
			waiter.GetDatabase() != own || waiter.GetWaitEvent() != "WAITFOR" || !waiter.HasQueryStartTime() {
			t.Errorf("waiter = %v", waiter)
		}
		// KILL needs ALTER ANY CONNECTION, which the test login does not hold.
		if err := db.Terminate(ctx, engine.Session{PID: waiter.GetPid()}); describe(err) == nil {
			t.Errorf("terminate: %v", err)
		}
		stop()
		<-done

		plain := openAs(t, url, "dbselect_plain")
		listed, err := plain.Activity(ctx)
		backends := listed.Backends
		if err != nil {
			t.Fatal(err)
		}
		if len(backends) == 0 {
			t.Fatal("a plain login sees no session")
		}
		for _, b := range backends {
			if b.GetUsername() != "dbselect_plain" || b.GetQuery() != "" {
				t.Errorf("a plain login sees %v", b)
			}
		}
	})

	t.Run("statements, batches, and a procedure", func(t *testing.T) {
		got, err := run(ctx, db, engine.ExecParams{MaxRows: 10, SQL: "SELECT 1 AS one; SELECT 2 AS two\nGO\nCREATE OR ALTER PROCEDURE greet AS\nBEGIN\n  SELECT 1;\n  SELECT 2;\nEND\nGO\nEXEC greet"})
		if err != nil {
			t.Fatal(err)
		}
		done := got.done()
		if got.failed() != nil || len(done) != 4 || done[0].GetCommandTag() != "SELECT 1" || done[2].GetCommandTag() != "CREATE" {
			t.Errorf("%s: %v", got.kinds(), got)
		}
	})

	t.Run("every result set", func(t *testing.T) {
		got, err := run(ctx, db, engine.ExecParams{MaxRows: 10, SQL: "SELECT 1 AS a SELECT 2 AS b UNION ALL SELECT 3"})
		if err != nil {
			t.Fatal(err)
		}
		done, ended := got.done(), got.resultDone()
		if got.kinds() != "started columns rows result_done columns rows done finished" || !slices.Equal(got.results(), []uint32{0, 1}) ||
			len(ended) != 1 || ended[0].GetResult() != 0 || ended[0].GetRowCount() != 1 ||
			done[0].GetRowCount() != 2 || done[0].GetCommandTag() != "SELECT 3" {
			t.Errorf("a batch: %s: %v", got.kinds(), got)
		}

		// The UPDATE's count is a result set of no columns, between none.
		_, err = db.db.ExecContext(ctx, "CREATE OR ALTER PROCEDURE twice AS\nBEGIN\n  UPDATE audit SET note = note WHERE 1 = 0;\n  SELECT name FROM people WHERE id = 1;\n  SELECT id, owner_id FROM pets;\nEND")
		if err != nil {
			t.Fatal(err)
		}
		// The server is every session's: a procedure left behind is a routine the next run's catalog finds.
		t.Cleanup(func() {
			if _, err := db.db.ExecContext(context.WithoutCancel(ctx), "DROP PROCEDURE IF EXISTS twice"); err != nil {
				t.Errorf("failed to drop twice: %v", err)
			}
		})
		got, err = run(ctx, db, engine.ExecParams{MaxRows: 10, SQL: "EXEC twice"})
		if err != nil {
			t.Fatal(err)
		}
		var widths []int
		for _, ev := range got {
			if ev.HasColumns() {
				widths = append(widths, len(ev.GetColumns().GetColumns()))
			}
		}
		if got.failed() != nil || !slices.Equal(got.results(), []uint32{0, 1}) || !slices.Equal(widths, []int{1, 2}) || got.done()[0].GetRowCount() != 1 {
			t.Errorf("a procedure: %s: %v", got.kinds(), got)
		}

		got, err = run(ctx, db, engine.ExecParams{MaxRows: 2, SQL: "SELECT TOP 3 object_id FROM sys.all_objects SELECT TOP 4 object_id FROM sys.all_objects"})
		if err != nil {
			t.Fatal(err)
		}
		done, ended = got.done(), got.resultDone()
		if got.kinds() != "started columns rows result_done columns rows done finished" || ended[0].GetRowCount() != 3 || !ended[0].GetTruncated() ||
			done[0].GetRowCount() != 4 || !done[0].GetTruncated() || done[0].GetCommandTag() != "SELECT 7" {
			t.Errorf("max rows a result set: %s: %v", got.kinds(), got)
		}

		got, err = run(ctx, db, engine.ExecParams{MaxRows: 10, SQL: "SELECT 1 AS a SELECT 1 / 0 AS b"})
		if err != nil {
			t.Fatal(err)
		}
		ended = got.resultDone()
		if failed := got.failed(); failed.GetCode() != "8134" || len(ended) != 1 || ended[0].GetRowCount() != 1 || len(got.done()) != 0 {
			t.Errorf("a failure after a result set: %s: %v", got.kinds(), got)
		}
	})

	t.Run("a refusal is marked on its line", func(t *testing.T) {
		got, err := run(ctx, db, engine.ExecParams{MaxRows: 10, SQL: "SELECT 1\n  SELECT * FROM nothere"})
		if err != nil {
			t.Fatal(err)
		}
		if failed := got.failed(); failed.GetCode() != "208" || failed.GetPosition() != 12 || !strings.Contains(failed.GetDetail(), "line 2") {
			t.Errorf("failed = %v", failed)
		}
	})

	t.Run("no read-only query", func(t *testing.T) {
		if _, err := run(ctx, db, engine.ExecParams{SQL: "SELECT 1", ReadOnly: true}); !errors.Is(err, engine.ErrUnsupported) {
			t.Errorf("err = %v", err)
		}
	})

	t.Run("a count limit", func(t *testing.T) {
		got, err := run(ctx, db, engine.ExecParams{MaxRows: 5, CountLimit: 10, SQL: "SELECT a.object_id FROM sys.all_objects a CROSS JOIN sys.all_objects b"})
		if err != nil {
			t.Fatal(err)
		}
		done := got.done()
		if len(done) != 1 || !done[0].GetRowCountCapped() || done[0].GetRowCount() != 10 || done[0].GetCommandTag() != "" {
			t.Errorf("%s: %v", got.kinds(), done)
		}
	})

	t.Run("a read past the rows kept", func(t *testing.T) {
		const two = "SELECT TOP 20 object_id FROM sys.all_columns\nSELECT TOP 30 object_id FROM sys.all_columns"
		tests := map[string]struct {
			before string
			sql    string
			kinds  string
			count  uint64
			capped bool
			state  dbselectv1.TransactionState
		}{
			"stops": {
				sql: manyRows.SQL, kinds: "started columns rows done finished", count: 5, capped: true,
				state: dbselectv1.TransactionState_TRANSACTION_STATE_NONE,
			},
			"stops in a transaction": {
				before: "BEGIN TRANSACTION", sql: manyRows.SQL, kinds: "started columns rows done finished", count: 5, capped: true,
				state: dbselectv1.TransactionState_TRANSACTION_STATE_OPEN,
			},
			"is read to its end in a transaction that stopping would roll back": {
				before: "SET XACT_ABORT ON; BEGIN TRANSACTION", sql: manyRows.SQL, kinds: "started columns rows done finished", count: manyRows.Rows,
				state: dbselectv1.TransactionState_TRANSACTION_STATE_OPEN,
			},
			"is read to its end in a batch of two": {
				sql: two, kinds: "started columns rows result_done columns rows done finished", count: 30,
				state: dbselectv1.TransactionState_TRANSACTION_STATE_NONE,
			},
			"is read to its end before the COMMIT in its batch, which runs": {
				before: "BEGIN TRANSACTION", sql: manyRows.SQL + "\nCOMMIT", kinds: "started columns rows done finished", count: manyRows.Rows,
				state: dbselectv1.TransactionState_TRANSACTION_STATE_NONE,
			},
		}
		for name, tt := range tests {
			t.Run(name, func(t *testing.T) {
				console, err := db.Console(ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer console.Close()
				if tt.before != "" {
					enginetest.Run(t, console, tt.before)
				}
				var got events
				err = console.Execute(ctx, engine.ExecParams{SQL: tt.sql, MaxRows: 5}, func(e *dbselectv1.ExecuteQueryResponse) error {
					got = append(got, e)
					return nil
				})
				if err != nil {
					t.Fatal(err)
				}
				done := got.done()
				if got.kinds() != tt.kinds || len(done) != 1 || done[0].GetRowCount() != tt.count || done[0].GetRowCountCapped() != tt.capped || !done[0].GetTruncated() {
					t.Fatalf("%s: %v", got.kinds(), done)
				}
				if state := console.(engine.Transactor).Transaction(); state != tt.state {
					t.Errorf("transaction = %s, want %s", state, tt.state)
				}
			})
		}
	})

	t.Run("a statement is stopped on the server when its context ends", func(t *testing.T) {
		short, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		_, _ = run(short, db, engine.ExecParams{MaxRows: 1, SQL: "WAITFOR DELAY '00:00:03'\nINSERT INTO audit (note) VALUES (N'late')"})
		time.Sleep(4 * time.Second)
		if n := count(t, db, "audit", "note = 'late'"); n != 0 {
			t.Errorf("the write landed after its context ended: %d rows", n)
		}
	})
}
