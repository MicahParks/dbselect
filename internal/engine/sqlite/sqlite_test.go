package sqlite

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

var setup = []string{
	`CREATE TABLE people (
		id INTEGER PRIMARY KEY,
		name VARCHAR(100) NOT NULL UNIQUE,
		mood TEXT,
		score NUMERIC DEFAULT 1.5 CHECK (score >= 0),
		born DATE,
		seen DATETIME,
		photo BLOB,
		extra JSON,
		loud TEXT GENERATED ALWAYS AS (upper(name)) VIRTUAL
	)`,
	"CREATE INDEX people_born ON people (born)",
	"CREATE TABLE pets (id INTEGER PRIMARY KEY, owner_id INTEGER NOT NULL REFERENCES people ON DELETE CASCADE, name TEXT)",
	"CREATE TABLE nokey (v)",
	"CREATE TABLE audit (id INTEGER PRIMARY KEY AUTOINCREMENT, note TEXT)",
	"CREATE TABLE pairs (a TEXT, b INTEGER, note TEXT, PRIMARY KEY (b, a)) WITHOUT ROWID",
	"CREATE TRIGGER people_audit AFTER DELETE ON people BEGIN INSERT INTO audit (note) VALUES (OLD.name); END",
	"CREATE VIEW grown AS SELECT id, name FROM people WHERE born < '2000-01-01'",
	`INSERT INTO people (name, mood, score, born, seen, photo, extra) VALUES
		('Ada', 'glad', 9.5, '1815-12-10', '2024-01-15 10:30:00', x'00ff10', '{"a": 1}'),
		('Grace', NULL, 8.25, '1906-12-09', '2024-01-15T10:30:00.000Z', NULL, NULL),
		('alan', 'it''s fine', 7.0, '1912-06-23', 1705314600, NULL, NULL),
		('Linus', 'glad', 3, '1969-12-28', NULL, NULL, NULL),
		('Margaret', NULL, NULL, '1936-08-17', NULL, NULL, NULL),
		('100%_done', 'glad', 0.5, '2001-01-01', NULL, NULL, NULL)`,
	"INSERT INTO pets (owner_id, name) VALUES (1, 'Byron')",
	"INSERT INTO pairs VALUES ('x', 1, 'first'), ('y', 1, 'second')",
}

func open(t *testing.T, file string, readOnly bool) *DB {
	t.Helper()
	p := engine.Params{File: file, PoolSize: 4, ReadOnly: readOnly}
	if shell := os.Getenv(shellEnv); shell != "" {
		return openShellOn(t, p, shell)
	}
	db, err := Driver{}.Open(t.Context(), p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	return db.(*DB)
}

// prepared opens a new file holding the test's tables. An empty file is an empty database.
func prepared(t *testing.T) (*DB, string) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "test.db")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	db := open(t, file, false)
	for _, statement := range setup {
		if _, err := db.db.ExecContext(t.Context(), statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	return db, file
}

func cell(text string) *dbselectv1.Cell {
	return dbselectv1.Cell_builder{Text: proto.String(text)}.Build()
}

func key(texts ...string) *dbselectv1.RowKey {
	cells := make([]*dbselectv1.Cell, len(texts))
	for i, text := range texts {
		cells[i] = cell(text)
	}
	return dbselectv1.RowKey_builder{Cells: cells}.Build()
}

func change(column string, value *dbselectv1.Cell) *dbselectv1.CellChange {
	return dbselectv1.CellChange_builder{Column: proto.String(column), Value: value}.Build()
}

// commit plans a table's changes and applies them, as the service does.
func commit(ctx context.Context, db *DB, name string, c engine.Changes) (int, string, error) {
	stmts, err := db.Plan(ctx, Schema, name, c)
	if err != nil {
		return 0, "", err
	}
	if err := db.Apply(ctx, stmts); err != nil {
		return 0, "", err
	}
	return len(stmts), strings.Join(engine.Displays(stmts), "\n"), nil
}

func texts(result *dbselectv1.ResultSet, index int) []string {
	out := make([]string, len(result.GetRows()))
	for i, row := range result.GetRows() {
		out[i] = row.GetCells()[index].GetText()
	}
	return out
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

func run(t *testing.T, db *DB, p engine.ExecParams) events {
	t.Helper()
	var out events
	err := engine.Run(t.Context(), db, p, func(e *dbselectv1.ExecuteQueryResponse) error {
		out = append(out, e)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func runOn(t *testing.T, console engine.Console, p engine.ExecParams) events {
	t.Helper()
	var out events
	if err := console.Execute(t.Context(), p, func(e *dbselectv1.ExecuteQueryResponse) error {
		out = append(out, e)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestInfo(t *testing.T) {
	db, file := prepared(t)
	info := db.Info()
	if info.Engine != dbselectv1.Engine_ENGINE_SQLITE || info.ServerVersion == "" || info.File != file || info.Database != "test.db" || info.DefaultSchema != "main" {
		t.Errorf("info = %+v", info)
	}
	enginetest.Holds(t, Driver{}, db)
}

func TestCatalog(t *testing.T) {
	db, _ := prepared(t)
	tests := map[string]struct {
		includeSystem bool
		want          []string
	}{
		"the file's relations": {want: []string{"audit", "grown", "nokey", "pairs", "people", "pets"}},
		"with SQLite's own":    {includeSystem: true, want: []string{"audit", "grown", "nokey", "pairs", "people", "pets", "sqlite_sequence"}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			schemas, err := db.Catalog(t.Context(), tt.includeSystem)
			if err != nil {
				t.Fatal(err)
			}
			if len(schemas) != 1 || schemas[0].GetName() != Schema {
				t.Fatalf("schemas = %v", schemas)
			}
			var got []string
			for _, r := range schemas[0].GetRelations() {
				got = append(got, r.GetName())
				switch r.GetName() {
				case "grown":
					if r.GetKind() != dbselectv1.RelationKind_RELATION_KIND_VIEW || !slices.Equal(r.GetColumns(), []string{"id", "name"}) {
						t.Errorf("view = %v", r)
					}
				case "people":
					if r.GetKind() != dbselectv1.RelationKind_RELATION_KIND_TABLE || !slices.Contains(r.GetColumns(), "loud") {
						t.Errorf("table = %v", r)
					}
				}
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("relations = %v, want %v", got, tt.want)
			}
		})
	}

	t.Run("a view over a dropped table is still listed", func(t *testing.T) {
		for _, statement := range []string{"CREATE TABLE gone (v)", "CREATE VIEW broken AS SELECT v FROM gone", "DROP TABLE gone"} {
			if _, err := db.db.ExecContext(t.Context(), statement); err != nil {
				t.Fatal(err)
			}
		}
		schemas, err := db.Catalog(t.Context(), false)
		if err != nil {
			t.Fatal(err)
		}
		found := slices.ContainsFunc(schemas[0].GetRelations(), func(r *dbselectv1.Relation) bool { return r.GetName() == "broken" })
		if !found {
			t.Error("the view is missing")
		}
	})
}

func TestRelation(t *testing.T) {
	db, _ := prepared(t)
	ctx := t.Context()

	t.Run("a table", func(t *testing.T) {
		r, err := db.Relation(ctx, Schema, "people")
		if err != nil {
			t.Fatal(err)
		}
		if r.GetKind() != dbselectv1.RelationKind_RELATION_KIND_TABLE || !slices.Equal(r.GetPrimaryKey(), []string{"id"}) {
			t.Errorf("kind = %v, primary key = %v", r.GetKind(), r.GetPrimaryKey())
		}
		if !strings.HasPrefix(r.GetDefinition(), "CREATE TABLE people") || !strings.HasSuffix(r.GetDefinition(), ";") {
			t.Errorf("definition = %q", r.GetDefinition())
		}
		columns := map[string]*dbselectv1.ColumnDetails{}
		for _, c := range r.GetColumns() {
			columns[c.GetName()] = c
		}
		if c := columns["id"]; !c.GetPrimaryKey() || c.GetIdentity() != "rowid" || c.GetCategory() != dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER {
			t.Errorf("id = %v", c)
		}
		if c := columns["name"]; c.GetNullable() || c.GetDataType() != "VARCHAR(100)" || c.GetCategory() != dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT {
			t.Errorf("name = %v", c)
		}
		if c := columns["score"]; c.GetDefaultValue() != "1.5" || !c.GetNullable() {
			t.Errorf("score = %v", c)
		}
		if c := columns["loud"]; c.GetGenerated() != "virtual" || c.GetOrdinal() != 9 {
			t.Errorf("loud = %v", c)
		}
		categories := map[string]dbselectv1.TypeCategory{
			"born":  dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME,
			"seen":  dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME,
			"photo": dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY,
			"extra": dbselectv1.TypeCategory_TYPE_CATEGORY_JSON,
		}
		for name, want := range categories {
			if got := columns[name].GetCategory(); got != want {
				t.Errorf("%s is %v, want %v", name, got, want)
			}
		}

		var constraints []string
		for _, c := range r.GetConstraints() {
			constraints = append(constraints, c.GetName()+": "+c.GetDefinition())
		}
		wantConstraints := []string{`sqlite_autoindex_people_1: UNIQUE ("name")`, `people_pkey: PRIMARY KEY ("id")`, `people_score_check: CHECK (score >= 0)`}
		if !slices.Equal(constraints, wantConstraints) {
			t.Errorf("constraints = %q, want %q", constraints, wantConstraints)
		}
		var indexes []string
		for _, i := range r.GetIndexes() {
			indexes = append(indexes, i.GetName()+": "+i.GetDefinition())
		}
		wantIndexes := []string{"people_born: CREATE INDEX people_born ON people (born)", `sqlite_autoindex_people_1: UNIQUE ("name")`}
		if !slices.Equal(indexes, wantIndexes) {
			t.Errorf("indexes = %q, want %q", indexes, wantIndexes)
		}
		if len(r.GetTriggers()) != 1 || r.GetTriggers()[0].GetName() != "people_audit" || !strings.Contains(r.GetTriggers()[0].GetDefinition(), "AFTER DELETE") {
			t.Errorf("triggers = %v", r.GetTriggers())
		}
	})

	t.Run("a foreign key to the other table's primary key", func(t *testing.T) {
		r, err := db.Relation(ctx, Schema, "pets")
		if err != nil {
			t.Fatal(err)
		}
		var foreign *dbselectv1.Constraint
		for _, c := range r.GetConstraints() {
			if c.GetKind() == dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY {
				foreign = c
			}
		}
		want := `FOREIGN KEY ("owner_id") REFERENCES "main"."people" ("id") ON DELETE CASCADE`
		if foreign.GetDefinition() != want || foreign.GetReferencedTable() != "people" || foreign.GetName() != "pets_owner_id_fkey" {
			t.Errorf("foreign key = %v", foreign)
		}
	})

	t.Run("a composite key without a row id", func(t *testing.T) {
		r, err := db.Relation(ctx, Schema, "pairs")
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(r.GetPrimaryKey(), []string{"b", "a"}) {
			t.Errorf("primary key = %v", r.GetPrimaryKey())
		}
		if len(r.GetIndexes()) != 1 || !r.GetIndexes()[0].GetPrimary() {
			t.Errorf("indexes = %v", r.GetIndexes())
		}
		for _, c := range r.GetColumns() {
			if c.GetIdentity() != "" {
				t.Errorf("%s has identity %q", c.GetName(), c.GetIdentity())
			}
		}
	})

	t.Run("a view", func(t *testing.T) {
		r, err := db.Relation(ctx, Schema, "grown")
		if err != nil {
			t.Fatal(err)
		}
		if r.GetKind() != dbselectv1.RelationKind_RELATION_KIND_VIEW || len(r.GetColumns()) != 2 || len(r.GetPrimaryKey()) != 0 {
			t.Errorf("view = %v", r)
		}
	})

	missing := map[string][2]string{
		"no such relation": {Schema, "nobody"},
		"no such schema":   {"other", "people"},
		"an index":         {Schema, "people_born"},
	}
	for name, target := range missing {
		t.Run(name, func(t *testing.T) {
			if _, err := db.Relation(ctx, target[0], target[1]); !errors.Is(err, engine.ErrRelationNotFound) {
				t.Errorf("err = %v", err)
			}
		})
	}
}

func TestRows(t *testing.T) {
	db, _ := prepared(t)
	ctx := t.Context()
	filter := func(b dbselectv1.ColumnFilter_builder) []*dbselectv1.ColumnFilter {
		return []*dbselectv1.ColumnFilter{b.Build()}
	}
	sorted := []*dbselectv1.SortKey{dbselectv1.SortKey_builder{Column: proto.String("id")}.Build()}
	tests := map[string]struct {
		params engine.RowsParams
		want   []string
		count  uint64
	}{
		"a page, sorted": {
			params: engine.RowsParams{Limit: 2, Offset: 1, Sort: sorted},
			want:   []string{"Grace", "alan"},
			count:  6,
		},
		"sorted descending": {
			params: engine.RowsParams{Limit: 1, Sort: []*dbselectv1.SortKey{dbselectv1.SortKey_builder{Column: proto.String("score"), Descending: proto.Bool(true)}.Build()}},
			want:   []string{"Ada"},
			count:  6,
		},
		"contains ignores case": {
			params: engine.RowsParams{Limit: 10, Sort: sorted, Filters: filter(dbselectv1.ColumnFilter_builder{Column: proto.String("name"), Contains: proto.String("A")})},
			want:   []string{"Ada", "Grace", "alan", "Margaret"},
			count:  4,
		},
		"contains takes the pattern's characters literally": {
			params: engine.RowsParams{Limit: 10, Filters: filter(dbselectv1.ColumnFilter_builder{Column: proto.String("name"), Contains: proto.String("0%_d")})},
			want:   []string{"100%_done"},
			count:  1,
		},
		"equals compares a number as one": {
			params: engine.RowsParams{Limit: 10, Filters: filter(dbselectv1.ColumnFilter_builder{Column: proto.String("id"), Equals: proto.String("4")})},
			want:   []string{"Linus"},
			count:  1,
		},
		"number range": {
			params: engine.RowsParams{Limit: 10, Sort: sorted, Filters: filter(dbselectv1.ColumnFilter_builder{
				Column: proto.String("score"), NumberRange: dbselectv1.NumberRange_builder{Min: proto.String("7"), Max: proto.String("9")}.Build(),
			})},
			want:  []string{"Grace", "alan"},
			count: 2,
		},
		"date range includes its last day": {
			params: engine.RowsParams{Limit: 10, Sort: sorted, Filters: filter(dbselectv1.ColumnFilter_builder{
				Column: proto.String("born"), DateRange: dbselectv1.DateRange_builder{From: proto.String("1906-12-09"), To: proto.String("1912-06-23")}.Build(),
			})},
			want:  []string{"Grace", "alan"},
			count: 2,
		},
		"a set with null": {
			params: engine.RowsParams{Limit: 10, Sort: sorted, Filters: filter(dbselectv1.ColumnFilter_builder{
				Column: proto.String("mood"), In: dbselectv1.ValueSet_builder{Values: []string{"it's fine"}, IncludeNull: proto.Bool(true)}.Build(),
			})},
			want:  []string{"Grace", "alan", "Margaret"},
			count: 3,
		},
		"a raw condition": {
			params: engine.RowsParams{Limit: 10, Where: "score IS NULL"},
			want:   []string{"Margaret"},
			count:  1,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			tt.params.Schema, tt.params.Name = Schema, "people"
			result, count, err := db.Rows(ctx, tt.params)
			if err != nil {
				t.Fatal(err)
			}
			if got := texts(result, 1); !slices.Equal(got, tt.want) {
				t.Errorf("got %v, want %v", got, tt.want)
			}
			if !count.GetExact() || count.GetValue() != tt.count {
				t.Errorf("count = %v, want exactly %d", count, tt.count)
			}
		})
	}

	t.Run("pages in the row key's order", func(t *testing.T) {
		enginetest.KeyOrder(t, enginetest.Ordered{
			DB: db, Schema: Schema, Name: "paged", Table: "paged",
			Create: "CREATE TABLE paged (code TEXT PRIMARY KEY, n INTEGER NOT NULL, kind TEXT NOT NULL)",
		})
	})

	t.Run("values are text as SQLite renders them", func(t *testing.T) {
		result, _, err := db.Rows(ctx, engine.RowsParams{Schema: Schema, Name: "people", Limit: 10, Sort: sorted})
		if err != nil {
			t.Fatal(err)
		}
		want := map[int][]string{
			3: {"9.5", "8.25", "7", "3", "", "0.5"},
			4: {"1815-12-10", "1906-12-09", "1912-06-23", "1969-12-28", "1936-08-17", "2001-01-01"},
			5: {"2024-01-15 10:30:00", "2024-01-15T10:30:00.000Z", "1705314600", "", "", ""},
			6: {`\x00ff10`, "", "", "", "", ""},
			8: {"ADA", "GRACE", "ALAN", "LINUS", "MARGARET", "100%_DONE"},
		}
		for index, cells := range want {
			if got := texts(result, index); !slices.Equal(got, cells) {
				t.Errorf("column %d = %q, want %q", index, got, cells)
			}
		}
		if !result.GetRows()[4].GetCells()[3].GetIsNull() {
			t.Error("a NULL is not a NULL cell")
		}
		wantTypes := []string{"integer", "varchar(100)", "text", "numeric", "date", "datetime", "blob", "json", "text"}
		var types []string
		for _, c := range result.GetColumns() {
			types = append(types, c.GetDataType())
		}
		if !slices.Equal(types, wantTypes) {
			t.Errorf("types = %v, want the declared %v", types, wantTypes)
		}
	})

	t.Run("a result is typed by its first row", func(t *testing.T) {
		got := run(t, db, engine.ExecParams{SQL: "SELECT seen, 1.0, 2, photo, NULL, extra FROM people ORDER BY id", MaxRows: 10})
		if got.kinds() != "started columns rows done finished" {
			t.Fatalf("events = %s", got.kinds())
		}
		var types []string
		for _, c := range got[1].GetColumns().GetColumns() {
			types = append(types, c.GetDataType())
		}
		if want := []string{"text", "real", "integer", "blob", "", "text"}; !slices.Equal(types, want) {
			t.Errorf("types = %q, want %q", types, want)
		}
		cells := got[2].GetRows().GetRows()[0].GetCells()
		if cells[0].GetText() != "2024-01-15 10:30:00" || cells[1].GetText() != "1.0" || cells[3].GetText() != `\x00ff10` || !cells[4].GetIsNull() {
			t.Errorf("cells = %v", cells)
		}
	})

	n, err := db.Count(ctx, Schema, "people", nil, "mood = 'glad'")
	if err != nil || n != 3 {
		t.Errorf("count = %d, %v", n, err)
	}
	values, truncated, err := db.DistinctValues(ctx, Schema, "people", "mood", 1)
	if err != nil {
		t.Fatal(err)
	}
	if !truncated || len(values) != 1 || values[0].GetValue().GetText() != "glad" || values[0].GetCount() != 3 {
		t.Errorf("distinct = %v, truncated = %t", values, truncated)
	}
	if _, _, err := db.Rows(ctx, engine.RowsParams{Schema: "other", Name: "people", Limit: 1}); !errors.Is(err, engine.ErrRelationNotFound) {
		t.Errorf("another schema: err = %v", err)
	}
}

func TestEdit(t *testing.T) {
	db, _ := prepared(t)
	ctx := t.Context()
	read := func(t *testing.T, sql string) []string {
		t.Helper()
		got := run(t, db, engine.ExecParams{SQL: sql, MaxRows: 100})
		if got.kinds() != "started columns rows done finished" && got.kinds() != "started columns done finished" {
			t.Fatalf("%s: %s", sql, got.kinds())
		}
		var out []string
		for _, e := range got {
			for _, row := range e.GetRows().GetRows() {
				out = append(out, row.GetCells()[0].GetText())
			}
		}
		return out
	}

	t.Run("update by primary key", func(t *testing.T) {
		null := dbselectv1.Cell_builder{IsNull: proto.Bool(true)}.Build()
		n, shown, err := commit(ctx, db, "people", engine.Changes{Updates: []*dbselectv1.RowUpdate{
			dbselectv1.RowUpdate_builder{Key: key("1"), Changes: []*dbselectv1.CellChange{change("score", cell("9.75")), change("mood", null)}}.Build(),
		}})
		if err != nil || n != 1 {
			t.Fatalf("n = %d, err = %v", n, err)
		}
		if want := `UPDATE "main"."people" SET "score" = 9.75, "mood" = NULL WHERE "id" = 1;`; shown != want {
			t.Errorf("shown = %s", shown)
		}
		if got := read(t, "SELECT typeof(score) || ' ' || score || ' ' || COALESCE(mood, 'none') FROM people WHERE id = 1"); !slices.Equal(got, []string{"real 9.75 none"}) {
			t.Errorf("after the update: %v", got)
		}
	})

	t.Run("a key that matches nothing changes nothing", func(t *testing.T) {
		_, _, err := commit(ctx, db, "people", engine.Changes{Updates: []*dbselectv1.RowUpdate{
			dbselectv1.RowUpdate_builder{Key: key("2"), Changes: []*dbselectv1.CellChange{change("mood", cell("changed"))}}.Build(),
			dbselectv1.RowUpdate_builder{Key: key("999"), Changes: []*dbselectv1.CellChange{change("mood", cell("changed"))}}.Build(),
		}})
		if err == nil || !strings.Contains(err.Error(), "matched 0 rows") {
			t.Fatalf("err = %v", err)
		}
		if got := read(t, "SELECT COUNT(*) FROM people WHERE mood = 'changed'"); !slices.Equal(got, []string{"0"}) {
			t.Errorf("rows changed: %v", got)
		}
	})

	t.Run("a composite key", func(t *testing.T) {
		n, _, err := commit(ctx, db, "pairs", engine.Changes{Updates: []*dbselectv1.RowUpdate{
			dbselectv1.RowUpdate_builder{Key: key("1", "y"), Changes: []*dbselectv1.CellChange{change("note", cell("edited"))}}.Build(),
		}})
		if err != nil || n != 1 {
			t.Fatalf("n = %d, err = %v", n, err)
		}
		if got := read(t, "SELECT note FROM pairs ORDER BY a"); !slices.Equal(got, []string{"first", "edited"}) {
			t.Errorf("after the update: %v", got)
		}
	})

	t.Run("insert", func(t *testing.T) {
		n, shown, err := commit(ctx, db, "people", engine.Changes{Inserts: []*dbselectv1.NewRow{
			dbselectv1.NewRow_builder{Values: []*dbselectv1.CellChange{change("name", cell("Edsger")), change("score", cell("6"))}}.Build(),
		}})
		if err != nil || n != 1 {
			t.Fatalf("n = %d, err = %v", n, err)
		}
		if want := `INSERT INTO "main"."people" ("name", "score") VALUES ('Edsger', 6);`; shown != want {
			t.Errorf("shown = %s", shown)
		}
		if got := read(t, "SELECT id || ' ' || typeof(score) FROM people WHERE name = 'Edsger'"); !slices.Equal(got, []string{"7 integer"}) {
			t.Errorf("after the insert: %v", got)
		}
		n, shown, err = commit(ctx, db, "audit", engine.Changes{Inserts: []*dbselectv1.NewRow{{}}})
		if err != nil || n != 1 || shown != `INSERT INTO "main"."audit" DEFAULT VALUES;` {
			t.Errorf("a row of defaults: n = %d, shown = %s, err = %v", n, shown, err)
		}
	})

	t.Run("a foreign key is enforced", func(t *testing.T) {
		_, _, err := commit(ctx, db, "pets", engine.Changes{Inserts: []*dbselectv1.NewRow{
			dbselectv1.NewRow_builder{Values: []*dbselectv1.CellChange{change("owner_id", cell("999")), change("name", cell("Stray"))}}.Build(),
		}})
		refused := db.Describe(err)
		if refused == nil || refused.GetCode() != "SQLITE_CONSTRAINT_FOREIGNKEY" || refused.GetMessage() != "FOREIGN KEY constraint failed" {
			t.Errorf("err = %v, described as %v", err, refused)
		}
	})

	t.Run("delete follows the schema's cascade and trigger", func(t *testing.T) {
		n, shown, err := commit(ctx, db, "people", engine.Changes{Deletes: []*dbselectv1.RowKey{key("1")}})
		if err != nil || n != 1 {
			t.Fatalf("n = %d, err = %v", n, err)
		}
		if want := `DELETE FROM "main"."people" WHERE "id" = 1;`; shown != want {
			t.Errorf("shown = %s", shown)
		}
		if got := read(t, "SELECT (SELECT COUNT(*) FROM pets) || ' ' || (SELECT note FROM audit WHERE note IS NOT NULL)"); !slices.Equal(got, []string{"0 Ada"}) {
			t.Errorf("after the delete: %v", got)
		}
	})

	t.Run("every kind in one transaction, in the order that frees a unique value", func(t *testing.T) {
		n, shown, err := commit(ctx, db, "people", engine.Changes{
			Inserts: []*dbselectv1.NewRow{dbselectv1.NewRow_builder{Values: []*dbselectv1.CellChange{change("name", cell("Margaret"))}}.Build()},
			Updates: []*dbselectv1.RowUpdate{dbselectv1.RowUpdate_builder{Key: key("5"), Changes: []*dbselectv1.CellChange{change("name", cell("Linus"))}}.Build()},
			Deletes: []*dbselectv1.RowKey{key("4")},
		})
		if err != nil || n != 3 {
			t.Fatalf("n = %d, err = %v", n, err)
		}
		want := `DELETE FROM "main"."people" WHERE "id" = 4;
UPDATE "main"."people" SET "name" = 'Linus' WHERE "id" = 5;
INSERT INTO "main"."people" ("name") VALUES ('Margaret');`
		if shown != want {
			t.Errorf("shown = %s", shown)
		}
		if got := read(t, "SELECT name FROM people WHERE name IN ('Linus', 'Margaret') ORDER BY id"); !slices.Equal(got, []string{"Linus", "Margaret"}) {
			t.Errorf("after the commit: %v", got)
		}
	})

	t.Run("one refusal keeps none of a commit", func(t *testing.T) {
		before := read(t, "SELECT COUNT(*) || ' ' || (SELECT name FROM people WHERE id = 2) FROM people")
		_, _, err := commit(ctx, db, "people", engine.Changes{
			Deletes: []*dbselectv1.RowKey{key("3")},
			Updates: []*dbselectv1.RowUpdate{dbselectv1.RowUpdate_builder{Key: key("2"), Changes: []*dbselectv1.CellChange{change("name", cell("Hopper"))}}.Build()},
			Inserts: []*dbselectv1.NewRow{dbselectv1.NewRow_builder{Values: []*dbselectv1.CellChange{change("name", cell("Hopper"))}}.Build()},
		})
		if db.Describe(err) == nil {
			t.Fatalf("err = %v", err)
		}
		if got := read(t, "SELECT COUNT(*) || ' ' || (SELECT name FROM people WHERE id = 2) FROM people"); !slices.Equal(got, before) {
			t.Errorf("after the refusal: %v, before it: %v", got, before)
		}
	})

	t.Run("a plan changes nothing", func(t *testing.T) {
		stmts, err := db.Plan(ctx, Schema, "people", engine.Changes{Deletes: []*dbselectv1.RowKey{key("2")}})
		if err != nil || len(stmts) != 1 {
			t.Fatalf("stmts = %v, err = %v", stmts, err)
		}
		if got := read(t, "SELECT COUNT(*) FROM people WHERE id = 2"); !slices.Equal(got, []string{"1"}) {
			t.Errorf("after the plan: %v", got)
		}
		if err := db.Apply(ctx, nil); err == nil {
			t.Error("an empty commit was applied")
		}
	})

	t.Run("no key but the row id", func(t *testing.T) {
		result, _, err := db.Rows(ctx, engine.RowsParams{Schema: Schema, Name: "nokey", Limit: 10, Where: "v = 'by row id'"})
		if err != nil || len(result.GetRows()) != 0 {
			t.Fatalf("before: %v, %v", result, err)
		}
		if _, _, err := commit(ctx, db, "nokey", engine.Changes{Inserts: []*dbselectv1.NewRow{dbselectv1.NewRow_builder{Values: []*dbselectv1.CellChange{change("v", cell("by row id"))}}.Build()}}); err != nil {
			t.Fatal(err)
		}
		result, _, err = db.Rows(ctx, engine.RowsParams{Schema: Schema, Name: "nokey", Limit: 10, Where: "v = 'by row id'"})
		if err != nil || len(result.GetColumns()) != 1 || len(result.GetRows()) != 1 || len(result.GetRows()[0].GetCells()) != 2 {
			t.Fatalf("a row ends with its row id: %v, %v", result, err)
		}
		rowID := dbselectv1.RowKey_builder{Cells: result.GetRows()[0].GetCells()[1:]}.Build()
		if n, sql, err := commit(ctx, db, "nokey", engine.Changes{Deletes: []*dbselectv1.RowKey{rowID}}); err != nil || n != 1 || !strings.Contains(sql, `WHERE "rowid" = `) {
			t.Fatalf("delete by row id = %d, %q, %v", n, sql, err)
		}
		if n, err := db.Count(ctx, Schema, "nokey", nil, "v = 'by row id'"); err != nil || n != 0 {
			t.Errorf("after the delete: %d, %v", n, err)
		}
	})
}

func TestRowKey(t *testing.T) {
	ctx := t.Context()
	cases := map[string]struct {
		create []string
		want   []string
	}{
		"the primary key": {create: []string{"CREATE TABLE k (a INT, b INT, PRIMARY KEY (b, a))"}, want: []string{"b", "a"}},
		"the unique key of fewest columns that cannot be NULL": {create: []string{
			"CREATE TABLE k (code TEXT NOT NULL, region TEXT NOT NULL, alt TEXT, UNIQUE (region, code), UNIQUE (code))",
			"CREATE UNIQUE INDEX a_alt ON k (alt)",
			"CREATE UNIQUE INDEX a_lower ON k (lower(region))",
			"CREATE UNIQUE INDEX a_partial ON k (region) WHERE region <> ''",
		}, want: []string{"code"}},
		"the row id":                          {create: []string{"CREATE TABLE k (v)"}, want: []string{"rowid"}},
		"the row id when a column is rowid":   {create: []string{"CREATE TABLE k (rowid TEXT, oid TEXT)"}, want: []string{"_rowid_"}},
		"none when every row id name is used": {create: []string{"CREATE TABLE k (ROWID TEXT, oid TEXT, _rowid_ TEXT)"}},
		"none on a view":                      {create: []string{"CREATE TABLE base (v)", "CREATE VIEW k AS SELECT v FROM base"}},
	}
	for name, tt := range cases {
		t.Run(name, func(t *testing.T) {
			db, _ := prepared(t)
			for _, statement := range tt.create {
				if _, err := db.db.ExecContext(ctx, statement); err != nil {
					t.Fatalf("%s: %v", statement, err)
				}
			}
			r, err := db.Relation(ctx, Schema, "k")
			if err != nil || !slices.Equal(r.GetRowKey(), tt.want) {
				t.Fatalf("row key = %v, want %v, %v", r.GetRowKey(), tt.want, err)
			}
			_, _, err = commit(ctx, db, "k", engine.Changes{Deletes: []*dbselectv1.RowKey{key(make([]string, max(len(tt.want), 1))...)}})
			if len(tt.want) == 0 && !errors.Is(err, engine.ErrNoRowKey) {
				t.Errorf("a delete with no row key: %v", err)
			}
		})
	}
}

func row(texts ...string) *dbselectv1.Row {
	cells := make([]*dbselectv1.Cell, len(texts))
	for i, text := range texts {
		cells[i] = cell(text)
	}
	return dbselectv1.Row_builder{Cells: cells}.Build()
}

// numbered is n rows of a name and a score, the names name-1 on.
func numbered(n int) []*dbselectv1.Row {
	rows := make([]*dbselectv1.Row, n)
	for i := range rows {
		rows[i] = row(fmt.Sprintf("name-%d", i+1), "1")
	}
	return rows
}

func TestImport(t *testing.T) {
	ctx := t.Context()
	columns := []string{"name", "score"}
	count := func(t *testing.T, db *DB) uint64 {
		t.Helper()
		n, err := db.Count(ctx, Schema, "people", nil, "")
		if err != nil {
			t.Fatal(err)
		}
		return n
	}

	t.Run("rows sent in several requests are kept by the commit, and not before", func(t *testing.T) {
		db, _ := prepared(t)
		before := count(t, db)
		imp, err := db.BeginImport(ctx, Schema, "people", columns)
		if err != nil {
			t.Fatal(err)
		}
		// More than one statement's worth, and a statement that is not full.
		rows := numbered(1200)
		for _, part := range [][]*dbselectv1.Row{rows[:700], rows[700:]} {
			if err := imp.Insert(ctx, part); err != nil {
				t.Fatal(err)
			}
		}
		if err := imp.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		if got := count(t, db); got != before+1200 {
			t.Errorf("count = %d, want %d", got, before+1200)
		}
		if err := imp.Insert(ctx, numbered(1)); !errors.Is(err, engine.ErrImportEnded) {
			t.Errorf("an insert after the commit: %v", err)
		}
		imp.Rollback()
		if got := count(t, db); got != before+1200 {
			t.Errorf("a rollback after the commit took rows back: %d", got)
		}
	})

	t.Run("a refused row is named and nothing is kept", func(t *testing.T) {
		db, _ := prepared(t)
		before := count(t, db)
		imp, err := db.BeginImport(ctx, Schema, "people", columns)
		if err != nil {
			t.Fatal(err)
		}
		if err := imp.Insert(ctx, numbered(600)); err != nil {
			t.Fatal(err)
		}
		// The 777th row of the import repeats the name of its third.
		rows := numbered(400)
		for i := range rows {
			rows[i] = row(fmt.Sprintf("more-%d", i), "1")
		}
		rows[176] = row("name-3", "1")
		err = imp.Insert(ctx, rows)
		var refused *engine.RowError
		if !errors.As(err, &refused) || refused.Row != 777 || db.Describe(refused.Err).GetCode() != uniqueCode(db) {
			t.Fatalf("err = %v", err)
		}
		if got := count(t, db); got != before {
			t.Errorf("count = %d, want %d", got, before)
		}
		if err := imp.Commit(ctx); !errors.Is(err, engine.ErrImportEnded) {
			t.Errorf("a commit after the refusal: %v", err)
		}
	})

	t.Run("a rollback keeps nothing", func(t *testing.T) {
		db, _ := prepared(t)
		before := count(t, db)
		imp, err := db.BeginImport(ctx, Schema, "people", columns)
		if err != nil {
			t.Fatal(err)
		}
		if err := imp.Insert(ctx, numbered(3)); err != nil {
			t.Fatal(err)
		}
		imp.Rollback()
		imp.Rollback()
		if got := count(t, db); got != before {
			t.Errorf("count = %d, want %d", got, before)
		}
	})

	t.Run("a row without a value per column ends the import", func(t *testing.T) {
		db, _ := prepared(t)
		imp, err := db.BeginImport(ctx, Schema, "people", columns)
		if err != nil {
			t.Fatal(err)
		}
		err = imp.Insert(ctx, []*dbselectv1.Row{row("a", "1"), row("b")})
		var refused *engine.RowError
		if !errors.As(err, &refused) || refused.Row != 2 {
			t.Fatalf("err = %v", err)
		}
		if err := imp.Insert(ctx, numbered(1)); !errors.Is(err, engine.ErrImportEnded) {
			t.Errorf("an insert after it: %v", err)
		}
	})

	t.Run("what cannot begin", func(t *testing.T) {
		db, file := prepared(t)
		if _, err := db.BeginImport(ctx, "other", "people", columns); !errors.Is(err, engine.ErrRelationNotFound) {
			t.Errorf("another schema: %v", err)
		}
		if _, err := db.BeginImport(ctx, Schema, "people", nil); !errors.Is(err, engine.ErrNoImportColumns) {
			t.Errorf("no columns: %v", err)
		}
		locked := open(t, file, true)
		imp, err := locked.BeginImport(ctx, Schema, "people", columns)
		if err == nil {
			err = imp.Insert(ctx, numbered(1))
		}
		if locked.Describe(err).GetCode() != "SQLITE_READONLY" {
			t.Errorf("a read-only file: %v", err)
		}
	})
}

// alter plans changes to a table and applies them, as the service does.
func alter(ctx context.Context, db *DB, table string, changes ...*dbselectv1.TableChange) (int, error) {
	stmts, err := db.PlanAlter(ctx, Schema, table, changes)
	if err != nil {
		return 0, err
	}
	return db.ApplyDDL(ctx, stmts)
}

func TestAlter(t *testing.T) {
	db, _ := prepared(t)
	ctx := t.Context()
	columns := func(t *testing.T, table string) []string {
		t.Helper()
		r, err := db.Relation(ctx, Schema, table)
		if err != nil {
			t.Fatal(err)
		}
		out := make([]string, len(r.GetColumns()))
		for i, c := range r.GetColumns() {
			out[i] = c.GetName() + " " + c.GetDataType()
		}
		return out
	}
	indexes := func(t *testing.T, table string) []string {
		t.Helper()
		r, err := db.Relation(ctx, Schema, table)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, i := range r.GetIndexes() {
			if strings.HasPrefix(i.GetName(), "pets_") {
				out = append(out, fmt.Sprintf("%s %t %v", i.GetName(), i.GetUnique(), i.GetColumns()))
			}
		}
		return out
	}
	addColumn := func(name, dataType string) *dbselectv1.TableChange {
		return dbselectv1.TableChange_builder{AddColumn: dbselectv1.ColumnSpec_builder{
			Name: proto.String(name), DataType: proto.String(dataType), Nullable: proto.Bool(true),
		}.Build()}.Build()
	}
	addIndex := func(unique bool, columns ...string) *dbselectv1.TableChange {
		return dbselectv1.TableChange_builder{AddIndex: dbselectv1.IndexSpec_builder{Columns: columns, Unique: proto.Bool(unique)}.Build()}.Build()
	}

	t.Run("columns, indexes, and the table's name change in one transaction", func(t *testing.T) {
		n, err := alter(ctx, db, "pets",
			addColumn("chip", "TEXT"),
			dbselectv1.TableChange_builder{RenameColumn: dbselectv1.RenameColumn_builder{Name: proto.String("name"), NewName: proto.String("called")}.Build()}.Build(),
			addIndex(true, "chip"),
			addIndex(false, "owner_id", "called"),
		)
		if err != nil || n != 4 {
			t.Fatalf("n = %d, err = %v", n, err)
		}
		if got := columns(t, "pets"); !slices.Equal(got, []string{"id INTEGER", "owner_id INTEGER", "called TEXT", "chip TEXT"}) {
			t.Errorf("columns = %v", got)
		}
		if got := indexes(t, "pets"); !slices.Equal(got, []string{"pets_chip_idx true [chip]", "pets_owner_id_called_idx false [owner_id called]"}) {
			t.Errorf("indexes = %v", got)
		}

		needs(t, db, 35, "drops no column")
		n, err = alter(ctx, db, "pets",
			dbselectv1.TableChange_builder{DropIndex: proto.String("pets_chip_idx")}.Build(),
			dbselectv1.TableChange_builder{DropColumn: proto.String("chip")}.Build(),
			dbselectv1.TableChange_builder{RenameTable: proto.String("animals")}.Build(),
		)
		if err != nil || n != 3 {
			t.Fatalf("n = %d, err = %v", n, err)
		}
		if got := columns(t, "animals"); !slices.Equal(got, []string{"id INTEGER", "owner_id INTEGER", "called TEXT"}) {
			t.Errorf("columns = %v", got)
		}
	})

	t.Run("a refused statement keeps none of the change", func(t *testing.T) {
		n, err := alter(ctx, db, "audit", addColumn("kept", "TEXT"), addIndex(false, "no_such_column"))
		if db.Describe(err) == nil || n != 0 {
			t.Fatalf("n = %d, err = %v", n, err)
		}
		if got := columns(t, "audit"); !slices.Equal(got, []string{"id INTEGER", "note TEXT"}) {
			t.Errorf("columns = %v", got)
		}
	})

	t.Run("another schema", func(t *testing.T) {
		if _, err := db.PlanAlter(ctx, "other", "audit", []*dbselectv1.TableChange{addColumn("a", "TEXT")}); !errors.Is(err, engine.ErrRelationNotFound) {
			t.Errorf("another schema: %v", err)
		}
	})

	t.Run("a table is made and dropped", func(t *testing.T) {
		stmts, err := db.PlanCreate(Schema, "made", dbselectv1.TableSpec_builder{
			Columns: []*dbselectv1.ColumnSpec{
				dbselectv1.ColumnSpec_builder{Name: proto.String("id"), DataType: proto.String("INTEGER")}.Build(),
				dbselectv1.ColumnSpec_builder{Name: proto.String("label"), DataType: proto.String("TEXT"), Nullable: proto.Bool(true), DefaultValue: proto.String("'new'")}.Build(),
			},
			PrimaryKey: []string{"id"},
		}.Build())
		if err != nil {
			t.Fatal(err)
		}
		if n, err := db.ApplyDDL(ctx, stmts); err != nil || n != 1 {
			t.Fatalf("n = %d, err = %v", n, err)
		}
		r, err := db.Relation(ctx, Schema, "made")
		if err != nil || len(r.GetColumns()) != 2 || !r.GetColumns()[0].GetPrimaryKey() || r.GetColumns()[0].GetIdentity() != "rowid" || r.GetColumns()[1].GetDefaultValue() != "'new'" {
			t.Fatalf("made = %v, %v", r, err)
		}
		stmts, err = db.PlanDrop(Schema, "made")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.ApplyDDL(ctx, stmts); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Relation(ctx, Schema, "made"); !errors.Is(err, engine.ErrRelationNotFound) {
			t.Errorf("after the drop: %v", err)
		}
		if _, err := db.ApplyDDL(ctx, nil); err == nil {
			t.Error("an empty change was applied")
		}
	})
}

func TestExecute(t *testing.T) {
	db, _ := prepared(t)
	ctx := t.Context()

	got := run(t, db, engine.ExecParams{SQL: "SELECT id FROM people ORDER BY id LIMIT 3; INSERT INTO nokey VALUES ('x'), ('y'); CREATE TABLE IF NOT EXISTS nokey (v INT)", MaxRows: 10})
	if got.kinds() != "started columns rows done started done started done finished" {
		t.Fatalf("events = %s", got.kinds())
	}
	if tag := got[3].GetDone().GetCommandTag(); tag != "SELECT 3" {
		t.Errorf("select tag = %q", tag)
	}
	if done := got[5].GetDone(); done.GetCommandTag() != "INSERT 2" || done.GetRowsAffected() != 2 {
		t.Errorf("insert done = %v", done)
	}
	if done := got[7].GetDone(); done.GetCommandTag() != "CREATE" || done.GetRowsAffected() != 0 {
		t.Errorf("create done = %v", done)
	}
	if finished := got[8].GetFinished(); finished.GetStatementCount() != 3 || finished.GetCancelled() {
		t.Errorf("finished = %v", finished)
	}

	got = run(t, db, engine.ExecParams{SQL: "SELECT * FROM people", MaxRows: 2})
	if done := got[3].GetDone(); !done.GetTruncated() || done.GetRowCount() != 2 || !done.GetRowCountCapped() || len(got[2].GetRows().GetRows()) != 2 {
		t.Errorf("stopped run = %v", done)
	}
	got = run(t, db, engine.ExecParams{SQL: "SELECT * FROM people", MaxRows: 2, CountAll: true})
	if done := got[3].GetDone(); !done.GetTruncated() || done.GetRowCount() != 6 || done.GetCommandTag() != "SELECT 6" || len(got[2].GetRows().GetRows()) != 2 {
		t.Errorf("counted run = %v", done)
	}

	got = run(t, db, engine.ExecParams{SQL: "SELECT 1;\nSELECT 'é' FORM people;\nSELECT 2", MaxRows: 10})
	if got.kinds() != "started columns rows done started failed finished" {
		t.Fatalf("events = %s", got.kinds())
	}
	failed := got[5].GetFailed()
	if failed.GetIndex() != 1 || failed.GetError().GetCode() != "SQLITE_ERROR" || failed.GetError().GetMessage() != `near "people": syntax error` || failed.GetError().GetPosition() != 17 {
		t.Errorf("failed = %v", failed)
	}

	got = run(t, db, engine.ExecParams{SQL: "INSERT INTO people (name) VALUES ('Ada')", MaxRows: 10})
	if failed := got[1].GetFailed().GetError(); failed.GetCode() != uniqueCode(db) || failed.GetMessage() != "UNIQUE constraint failed: people.name" {
		t.Errorf("a duplicate: %v", failed)
	}

	body := "CREATE TRIGGER nokey_audit AFTER INSERT ON nokey BEGIN INSERT INTO audit (note) VALUES ('one'); INSERT INTO audit (note) VALUES ('two'); END"
	got = run(t, db, engine.ExecParams{SQL: body + "; INSERT INTO nokey VALUES (1); SELECT COUNT(*) FROM audit", MaxRows: 10})
	if got.kinds() != "started done started done started columns rows done finished" {
		t.Fatalf("trigger events = %s: %v", got.kinds(), got)
	}
	if text := got[6].GetRows().GetRows()[0].GetCells()[0].GetText(); text != "2" {
		t.Errorf("rows the trigger wrote = %q", text)
	}

	got = run(t, db, engine.ExecParams{SQL: `SELECT "nobody"`, MaxRows: 10})
	if failed := got[1].GetFailed().GetError(); !strings.HasPrefix(strings.ReplaceAll(failed.GetMessage(), `"`, ""), "no such column: nobody") {
		t.Errorf("a double-quoted name is a name: %v", failed)
	}

	err := engine.Run(ctx, db, engine.ExecParams{SQL: "-- nothing", MaxRows: 10}, func(*dbselectv1.ExecuteQueryResponse) error { return nil })
	if !errors.Is(err, engine.ErrEmptyQuery) {
		t.Errorf("an empty query: err = %v", err)
	}
}

func TestCascade(t *testing.T) {
	db, _ := prepared(t)
	enginetest.Cascade(t, enginetest.Cascades{DB: db})
}

func TestExplain(t *testing.T) {
	db, _ := prepared(t)
	ctx := t.Context()

	got := run(t, db, engine.ExecParams{SQL: "SELECT p.name FROM people p JOIN pets x ON x.owner_id = p.id WHERE p.born > '1900-01-01' ORDER BY x.name", MaxRows: 10, Explain: dbselectv1.ExplainMode_EXPLAIN_MODE_PLAN})
	if got.kinds() != "started done finished" {
		t.Fatalf("events = %s: %v", got.kinds(), got)
	}
	plan := got[1].GetDone().GetPlan()
	root := plan.GetRoot()
	relations := map[string]string{}
	for _, step := range root.GetChildren() {
		relations[step.GetRelation()] = step.GetOperation()
	}
	if root.GetOperation() != "SELECT" || relations["x"] != "SCAN" || relations["p"] != "SEARCH" ||
		!strings.HasPrefix(plan.GetRaw(), "QUERY PLAN\n--") || plan.HasExecutionMillis() {
		t.Errorf("plan = %v", plan)
	}

	// A refusal is marked where the query has it.
	got = run(t, db, engine.ExecParams{SQL: "SELECT nope FROM people", MaxRows: 10, Explain: dbselectv1.ExplainMode_EXPLAIN_MODE_PLAN})
	if at := got[1].GetFailed().GetError().GetPosition(); at != 8 {
		t.Errorf("the unknown column is at %d: %v", at, got)
	}

	// ANALYZE runs a write and takes it back; inside a transaction, only the write.
	console, err := db.Console(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer console.Close()
	enginetest.Run(t, console, "BEGIN")
	enginetest.Run(t, console, "INSERT INTO nokey VALUES ('kept')")
	got = runOn(t, console, engine.ExecParams{SQL: "INSERT INTO nokey VALUES ('analyzed')", MaxRows: 10, Explain: dbselectv1.ExplainMode_EXPLAIN_MODE_ANALYZE})
	if done := got[1].GetDone(); !done.GetPlan().HasExecutionMillis() || got[2].GetFinished().GetTransaction() != dbselectv1.TransactionState_TRANSACTION_STATE_OPEN {
		t.Fatalf("events = %s: %v", got.kinds(), got)
	}
	rows := runOn(t, console, engine.ExecParams{SQL: "SELECT group_concat(v) FROM nokey", MaxRows: 1})
	if text := rows[2].GetRows().GetRows()[0].GetCells()[0].GetText(); text != "kept" {
		t.Errorf("in the transaction: %q", text)
	}
	enginetest.Run(t, console, "ROLLBACK")
	runOn(t, console, engine.ExecParams{SQL: "INSERT INTO nokey VALUES ('analyzed')", MaxRows: 10, Explain: dbselectv1.ExplainMode_EXPLAIN_MODE_ANALYZE})
	if n, err := db.Count(ctx, "main", "nokey", nil, ""); err != nil || n != 0 {
		t.Errorf("analyze kept %d rows: %v", n, err)
	}
}

func TestCancel(t *testing.T) {
	db, _ := prepared(t)
	if db.Cancel("nothing") {
		t.Error("cancelled a query that is not running")
	}
	const forever = "WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n) SELECT COUNT(*) FROM n"
	started := make(chan struct{})
	done := make(chan events, 1)
	go func() {
		var got events
		_ = engine.Run(t.Context(), db, engine.ExecParams{QueryID: "q1", SQL: forever + "; SELECT 1", MaxRows: 10}, func(e *dbselectv1.ExecuteQueryResponse) error {
			if e.HasStarted() && e.GetStarted().GetIndex() == 0 {
				close(started)
			}
			got = append(got, e)
			return nil
		})
		done <- got
	}()
	<-started
	time.Sleep(200 * time.Millisecond)
	begin := time.Now()
	if !db.Cancel("q1") {
		t.Fatal("the running query was not found")
	}
	select {
	case got := <-done:
		last := got[len(got)-1].GetFinished()
		if !last.GetCancelled() || time.Since(begin) > 5*time.Second || got.kinds() != "started failed finished" {
			t.Errorf("finished = %v after %v: %s", last, time.Since(begin), got.kinds())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the query did not stop")
	}
	if got := run(t, db, engine.ExecParams{SQL: "SELECT 1", MaxRows: 1}); got.kinds() != "started columns rows done finished" {
		t.Errorf("after a cancel: %s", got.kinds())
	}
}

func TestReadOnly(t *testing.T) {
	_, file := prepared(t)
	db := open(t, file, true)
	if !db.Info().ReadOnly {
		t.Error("info does not say read-only")
	}
	got := run(t, db, engine.ExecParams{SQL: "INSERT INTO nokey VALUES ('no')", MaxRows: 1})
	if got.kinds() != "started failed finished" || got[1].GetFailed().GetError().GetCode() != "SQLITE_READONLY" {
		t.Errorf("events = %s: %v", got.kinds(), got)
	}
	_, _, err := commit(t.Context(), db, "people", engine.Changes{Deletes: []*dbselectv1.RowKey{key("1")}})
	if db.Describe(err) == nil {
		t.Errorf("an edit: err = %v", err)
	}
	if _, _, err := db.Rows(t.Context(), engine.RowsParams{Schema: Schema, Name: "people", Limit: 1}); err != nil {
		t.Errorf("reading: %v", err)
	}
}

// A read-only query must not write on a file opened for writing, which is where an AI client's query tool runs
// when its connection may also execute.
func TestReadOnlyQuery(t *testing.T) {
	db, file := prepared(t)
	ctx := t.Context()
	count := func() uint64 {
		t.Helper()
		n, err := db.Count(ctx, Schema, "nokey", nil, "")
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := count()
	copied := filepath.Join(filepath.Dir(file), "copy.db")
	// Another database on the same disk, which a query of this one has no business reading.
	_, other := prepared(t)

	refused := map[string]string{
		"a write":                       "INSERT INTO nokey VALUES ('no')",
		"a table":                       "CREATE TABLE made (v)",
		"another file attached":         "ATTACH DATABASE '" + other + "' AS other",
		"the database copied to a file": "VACUUM INTO '" + copied + "'",
	}
	for name, sql := range refused {
		t.Run(name, func(t *testing.T) {
			got := run(t, db, engine.ExecParams{SQL: sql, MaxRows: 10, ReadOnly: true})
			if got.kinds() != "started failed finished" {
				t.Errorf("events = %s: %v", got.kinds(), got)
			}
		})
	}
	if _, err := os.Stat(copied); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a read-only query wrote %s: %v", copied, err)
	}

	t.Run("more than one statement", func(t *testing.T) {
		err := engine.Run(ctx, db, engine.ExecParams{SQL: "SELECT 1; INSERT INTO nokey VALUES ('no')", MaxRows: 10, ReadOnly: true}, func(*dbselectv1.ExecuteQueryResponse) error { return nil })
		if !errors.Is(err, engine.ErrManyStatements) {
			t.Errorf("err = %v", err)
		}
	})

	// One console runs each statement after it, as a console a tab holds would.
	console, err := db.Console(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(console.Close)
	on := func(t *testing.T, p engine.ExecParams) events {
		t.Helper()
		var out events
		if err := console.Execute(ctx, p, func(e *dbselectv1.ExecuteQueryResponse) error {
			out = append(out, e)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		return out
	}

	t.Run("what a statement sets does not reach the next", func(t *testing.T) {
		needsReadOnly(t, db)
		on(t, engine.ExecParams{SQL: "PRAGMA query_only = OFF", MaxRows: 10, ReadOnly: true})
		if got := on(t, engine.ExecParams{SQL: "INSERT INTO nokey VALUES ('no')", MaxRows: 10, ReadOnly: true}); got.kinds() != "started failed finished" {
			t.Fatalf("a write afterwards: %s", got.kinds())
		}
	})

	t.Run("a read", func(t *testing.T) {
		needsReadOnly(t, db)
		got := run(t, db, engine.ExecParams{SQL: "SELECT name FROM people ORDER BY id", MaxRows: 2, ReadOnly: true, CountAll: true})
		if got.kinds() != "started columns rows done finished" {
			t.Fatalf("events = %s: %v", got.kinds(), got)
		}
		if done := got[3].GetDone(); !done.GetTruncated() || done.GetRowCount() != 6 || len(got[2].GetRows().GetRows()) != 2 {
			t.Errorf("done = %v", done)
		}
	})

	if after := count(); after != before {
		t.Errorf("read-only queries changed nokey from %d rows to %d", before, after)
	}
	t.Run("the connection writes again afterwards", func(t *testing.T) {
		if got := on(t, engine.ExecParams{SQL: "INSERT INTO nokey VALUES ('yes')", MaxRows: 1}); got.kinds() != "started done finished" {
			t.Fatalf("events = %s: %v", got.kinds(), got)
		}
	})
}

// A transaction a call left open would hold the file's lock and swallow the next call's write: engine.Run closes
// the console it ran on.
func TestRun(t *testing.T) {
	db, _ := prepared(t)
	needsReadOnly(t, db)
	if got := run(t, db, engine.ExecParams{SQL: "BEGIN", MaxRows: 1, ReadOnly: true}); got.kinds() != "started done finished" {
		t.Fatalf("BEGIN: %s: %v", got.kinds(), got)
	}
	if got := run(t, db, engine.ExecParams{SQL: "INSERT INTO nokey VALUES ('kept')", MaxRows: 1}); got.kinds() != "started done finished" {
		t.Fatalf("INSERT: %s: %v", got.kinds(), got)
	}
	if n, err := db.Count(t.Context(), Schema, "nokey", nil, "v = 'kept'"); err != nil || n != 1 {
		t.Errorf("rows another connection sees = %d: %v", n, err)
	}
	if got := run(t, db, engine.ExecParams{SQL: "INSERT INTO nokey VALUES ('free')", MaxRows: 1}); got.kinds() != "started done finished" {
		t.Errorf("another connection's write: %s: %v", got.kinds(), got)
	}
}

func TestParameters(t *testing.T) {
	db, _ := prepared(t)
	enginetest.BindsParameters(t, enginetest.Parameters{
		DB:       db,
		Table:    "nokey",
		Decimal:  "1.2345678901234567e+19",
		Exponent: "1500.0",
		True:     "1",
		Date:     "2026-01-31",
		DateTime: "2026-01-31 14:30:00",
		Zoned:    "2026-01-31 14:30:00.25+02:00",
		Explains: true,
		Limit:    "SELECT v FROM nokey LIMIT :n",
	})
}

func TestConsole(t *testing.T) {
	db, _ := prepared(t)
	returning := "WITH RECURSIVE n (i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 10) INSERT INTO nokey (v) SELECT 'console' FROM n RETURNING v"
	if db.minor < 35 {
		returning = ""
	}
	enginetest.Console(t, enginetest.Consoles{
		DB:        db,
		Schema:    Schema,
		Name:      "nokey",
		Table:     "nokey",
		Sleep:     "WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n) SELECT COUNT(*) FROM n",
		Cancelled: dbselectv1.TransactionState_TRANSACTION_STATE_OPEN,
		// The sqlite3 shell leaves with the statement it is interrupted in.
		CancelLoses: db.far,
		Many:        enginetest.Reads{SQL: "WITH RECURSIVE n (i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 200000) SELECT i FROM n", Rows: 200000},
		Returning:   returning,
	})
}

func TestCountLimit(t *testing.T) {
	db, _ := prepared(t)
	const many = "SELECT a.id FROM people a, people b, people c, people d"
	tests := map[string]struct {
		params engine.ExecParams
		rows   int
		count  uint64
		capped bool
	}{
		"stops a longer result":           {params: engine.ExecParams{SQL: many, MaxRows: 7, CountLimit: 50}, rows: 7, count: 50, capped: true},
		"stops a longer read-only result": {params: engine.ExecParams{SQL: many, MaxRows: 7, CountLimit: 50, ReadOnly: true}, rows: 7, count: 50, capped: true},
		"at the rows kept":                {params: engine.ExecParams{SQL: many, MaxRows: 50, CountLimit: 50}, rows: 50, count: 50, capped: true},
		"leaves a result of its own size": {params: engine.ExecParams{SQL: "SELECT id FROM people", MaxRows: 2, CountLimit: 6}, rows: 2, count: 6},
		"stops a read that counts all":    {params: engine.ExecParams{SQL: many, MaxRows: 7, CountLimit: 50, CountAll: true}, rows: 7, count: 50, capped: true},
		"is the rows kept without one":    {params: engine.ExecParams{SQL: many, MaxRows: 2}, rows: 2, count: 2, capped: true},
		"is the rows kept, read-only":     {params: engine.ExecParams{SQL: many, MaxRows: 2, ReadOnly: true}, rows: 2, count: 2, capped: true},
		"is none for a run that asks":     {params: engine.ExecParams{SQL: many, MaxRows: 2, CountAll: true}, rows: 2, count: 1296},
		"is none for a write":             {params: engine.ExecParams{SQL: "UPDATE people SET name = name RETURNING id", MaxRows: 2}, rows: 2, count: 6},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if strings.Contains(tt.params.SQL, "RETURNING") {
				needs(t, db, 35, "has no RETURNING")
			}
			if tt.params.ReadOnly {
				needsReadOnly(t, db)
			}
			got := run(t, db, tt.params)
			if got.kinds() != "started columns rows done finished" {
				t.Fatalf("events = %s: %v", got.kinds(), got)
			}
			done := got[3].GetDone()
			if len(got[2].GetRows().GetRows()) != tt.rows || done.GetRowCount() != tt.count || done.GetRowCountCapped() != tt.capped || !done.GetTruncated() || done.HasCommandTag() == tt.capped {
				t.Errorf("rows = %d, done = %v", len(got[2].GetRows().GetRows()), done)
			}
		})
	}
	// The connection a statement was stopped on runs the next.
	if got := run(t, db, engine.ExecParams{SQL: "SELECT 1", MaxRows: 1}); got.kinds() != "started columns rows done finished" {
		t.Errorf("a statement afterwards: %s: %v", got.kinds(), got)
	}
}

func TestOpenRefusals(t *testing.T) {
	dir := t.TempDir()
	notes := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(notes, []byte(strings.Repeat("not a database\n", 400)), 0o600); err != nil {
		t.Fatal(err)
	}
	empty := filepath.Join(dir, "empty.db")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	tests := map[string]struct {
		params   engine.Params
		wantErr  error
		wantCode string
	}{
		"no file":             {params: engine.Params{}, wantErr: engine.ErrNoTarget},
		"a file that is not":  {params: engine.Params{File: filepath.Join(dir, "typo.db")}, wantErr: errFile},
		"a directory":         {params: engine.Params{File: dir}, wantErr: errFile},
		"not a database":      {params: engine.Params{File: notes}, wantCode: "SQLITE_NOTADB"},
		"not a database, URL": {params: engine.Params{URL: "sqlite://" + notes}, wantCode: "SQLITE_NOTADB"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := Driver{}.Open(context.Background(), tt.params)
			if err == nil || (tt.wantErr != nil && !errors.Is(err, tt.wantErr)) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			described := (Driver{}).Describe(err)
			if tt.wantErr != engine.ErrNoTarget && described == nil {
				t.Fatalf("%v is not described as the caller's", err)
			}
			if described.GetCode() != tt.wantCode {
				t.Errorf("code = %q, want %q", described.GetCode(), tt.wantCode)
			}
		})
	}
	if _, err := os.Stat(filepath.Join(dir, "typo.db")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a mistyped path made a file: %v", err)
	}
}

func TestPath(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	here, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	tests := map[string]struct {
		params engine.Params
		want   string
	}{
		"an absolute path":        {params: engine.Params{File: "/data/app.db"}, want: "/data/app.db"},
		"a path under home":       {params: engine.Params{File: "~/data/app.db"}, want: filepath.Join(home, "data/app.db")},
		"a relative path":         {params: engine.Params{File: "app.db"}, want: filepath.Join(here, "app.db")},
		"a URL":                   {params: engine.Params{URL: "sqlite:/data/app.db"}, want: "/data/app.db"},
		"a URL with an authority": {params: engine.Params{URL: "sqlite:///data/app.db"}, want: "/data/app.db"},
		"a URL wins":              {params: engine.Params{URL: "sqlite:/data/app.db", File: "/other.db"}, want: "/data/app.db"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := path(tt.params)
			if err != nil || got != tt.want {
				t.Errorf("got %q, %v, want %q", got, err, tt.want)
			}
		})
	}
}

func TestSchemaDiagram(t *testing.T) {
	db, _ := prepared(t)
	ctx := t.Context()
	diagram, err := db.SchemaDiagram(ctx, Schema)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, table := range diagram.GetTables() {
		names = append(names, table.GetName())
	}
	if !slices.Equal(names, []string{"audit", "nokey", "pairs", "people", "pets"}) {
		t.Errorf("tables = %v", names)
	}
	keys := diagram.GetForeignKeys()
	if len(keys) != 1 || keys[0].GetTable() != "pets" || !slices.Equal(keys[0].GetColumns(), []string{"owner_id"}) ||
		keys[0].GetReferencedTable() != "people" || !slices.Equal(keys[0].GetReferencedColumns(), []string{"id"}) || keys[0].GetReferencedSchema() != "" {
		t.Errorf("foreign keys = %v", keys)
	}
	for _, table := range diagram.GetTables() {
		if table.GetName() != "pairs" {
			continue
		}
		var key []string
		for _, c := range table.GetColumns() {
			if c.GetPrimaryKey() {
				key = append(key, c.GetName())
			}
		}
		if !slices.Equal(key, []string{"a", "b"}) || len(table.GetColumns()) != 3 {
			t.Errorf("pairs = %v", table)
		}
	}

	t.Run("read a table at a time, the same", func(t *testing.T) {
		byRelation, err := engine.DiagramByRelation(ctx, db, Schema, 100)
		if err != nil {
			t.Fatal(err)
		}
		if !proto.Equal(byRelation, diagram) {
			t.Errorf("by relation = %v\nwant %v", byRelation, diagram)
		}
	})

	t.Run("cut at the limit", func(t *testing.T) {
		cut, err := engine.DiagramByRelation(ctx, db, Schema, 2)
		if err != nil {
			t.Fatal(err)
		}
		if len(cut.GetTables()) != 2 || !cut.GetTruncated() {
			t.Errorf("cut = %v", cut)
		}
	})

	t.Run("another schema has none", func(t *testing.T) {
		other, err := db.SchemaDiagram(ctx, "temp")
		if err != nil || len(other.GetTables()) != 0 {
			t.Errorf("other = %v, %v", other, err)
		}
	})
}
