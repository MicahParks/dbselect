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

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// One suite, run against each server whose URL is set: MySQL and MariaDB share this engine, and the compose profile
// versions has their older releases, of which some are between the newest and the oldest.
//
// A test that makes what it reads under names of its own runs beside the others (t.Parallel). Alone run those that read
// the whole server or the suite's database, and those that time a lock.
var servers = map[string]server{
	"MySQL":         {env: "DBSELECT_TEST_MYSQL_URL", want: dbselectv1.Engine_ENGINE_MYSQL},
	"MySQL 8.0":     {env: "DBSELECT_TEST_MYSQL80_URL", want: dbselectv1.Engine_ENGINE_MYSQL},
	"MariaDB":       {env: "DBSELECT_TEST_MARIADB_URL", want: dbselectv1.Engine_ENGINE_MARIADB},
	"MariaDB 10.6":  {env: "DBSELECT_TEST_MARIADB106_URL", want: dbselectv1.Engine_ENGINE_MARIADB},
	"MariaDB 10.11": {env: "DBSELECT_TEST_MARIADB1011_URL", want: dbselectv1.Engine_ENGINE_MARIADB, between: true},
	"MariaDB 11.4":  {env: "DBSELECT_TEST_MARIADB114_URL", want: dbselectv1.Engine_ENGINE_MARIADB, between: true},
}

type server struct {
	env     string
	want    dbselectv1.Engine
	between bool
}

// ends leaves a test to the newest and the oldest of the servers, unless every version is asked for.
func (s server) ends(t *testing.T) {
	t.Helper()
	if s.between {
		enginetest.EveryVersion(t)
	}
}

const schema = "dbselect"

var setup = []string{
	"DROP VIEW IF EXISTS grown",
	"DROP TABLE IF EXISTS pets, people, nokey, codes, audit, fresh, imported, altered, renamed, made",
	`CREATE TABLE people (
		id INT AUTO_INCREMENT PRIMARY KEY,
		name VARCHAR(100) NOT NULL,
		mood ENUM('glad', 'it''s fine') NULL,
		score DECIMAL(5, 2) DEFAULT 1.50,
		born DATE,
		photo VARBINARY(8),
		extra JSON,
		CONSTRAINT people_name UNIQUE (name),
		CONSTRAINT people_score CHECK (score >= 0)
	) COMMENT = 'who is who'`,
	"CREATE INDEX people_born ON people (born)",
	`CREATE TABLE pets (
		id INT AUTO_INCREMENT PRIMARY KEY,
		owner_id INT NOT NULL,
		name VARCHAR(50),
		CONSTRAINT pets_owner FOREIGN KEY (owner_id) REFERENCES people (id) ON DELETE CASCADE
	)`,
	"CREATE TABLE nokey (v VARCHAR(20))",
	// A nullable key comes first by name; the key of fewest columns is the row key.
	`CREATE TABLE codes (
		code VARCHAR(10) NOT NULL, region VARCHAR(10) NOT NULL, alt VARCHAR(10), note VARCHAR(20),
		UNIQUE KEY codes_a_alt (alt), UNIQUE KEY codes_b_pair (region, code), UNIQUE KEY codes_c_code (code)
	)`,
	"INSERT INTO codes (code, region) VALUES ('a', 'x'), ('b', 'y')",
	// The import's own table: other tests count the rows of people.
	"CREATE TABLE imported (id INT AUTO_INCREMENT PRIMARY KEY, name VARCHAR(100) NOT NULL UNIQUE, score DECIMAL(5, 2))",
	"CREATE TABLE audit (id INT AUTO_INCREMENT PRIMARY KEY, note VARCHAR(100))",
	"CREATE TRIGGER people_audit AFTER DELETE ON people FOR EACH ROW INSERT INTO audit (note) VALUES (OLD.name)",
	"CREATE VIEW grown AS SELECT id, name FROM people WHERE born < '2000-01-01'",
	`INSERT INTO people (name, mood, score, born, photo, extra) VALUES
		('Ada', 'glad', 9.50, '1815-12-10', x'00ff10', '{"a": 1}'),
		('Grace', NULL, 8.25, '1906-12-09', NULL, NULL),
		('alan', 'it''s fine', 7.00, '1912-06-23', NULL, NULL),
		('Linus', 'glad', 3.00, '1969-12-28', NULL, NULL),
		('Margaret', NULL, NULL, '1936-08-17', NULL, NULL),
		('100%_done', 'glad', 0.50, '2001-01-01', NULL, NULL)`,
	"INSERT INTO pets (owner_id, name) VALUES (1, 'Byron')",
}

func open(t *testing.T, env string, readOnly bool) *DB {
	t.Helper()
	return openWith(t, env, engine.Params{ReadOnly: readOnly})
}

func openWith(t *testing.T, env string, p engine.Params) *DB {
	t.Helper()
	p.URL = os.Getenv(env)
	if p.URL == "" {
		t.Skipf("%s is not set", env)
	}
	p.PoolSize, p.ConnectTimeout = 4, 10*time.Second
	db, err := Driver{}.Open(t.Context(), p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	switch opened := db.(type) {
	case *MySQL:
		return opened.DB
	case *MariaDB:
		return opened.DB
	}
	t.Fatalf("opened %T", db)
	return nil
}

func prepared(t *testing.T, env string) *DB {
	t.Helper()
	db := open(t, env, false)
	for _, statement := range setup {
		if _, err := db.db.ExecContext(t.Context(), statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	return db
}

// released fails unless a named lock is free within 5 seconds: the server ends a closed connection's session, and
// frees its locks, after the close returns.
func released(t *testing.T, db *DB, lock string) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		var holder sql.NullInt64
		if err := db.db.QueryRowContext(t.Context(), "SELECT IS_USED_LOCK(?)", lock).Scan(&holder); err != nil {
			t.Fatal(err)
		}
		if !holder.Valid {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the lock %s outlived its connection", lock)
		}
	}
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
func commit(ctx context.Context, db *DB, schema, name string, c engine.Changes) (int, string, error) {
	stmts, err := db.Plan(ctx, schema, name, c)
	if err != nil {
		return 0, "", err
	}
	if err := db.Apply(ctx, stmts); err != nil {
		return 0, "", err
	}
	return len(stmts), strings.Join(engine.Displays(stmts), "\n"), nil
}

func names(result *dbselectv1.ResultSet) []string {
	out := make([]string, len(result.GetRows()))
	for i, row := range result.GetRows() {
		out[i] = row.GetCells()[1].GetText()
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

func run(t *testing.T, db *DB, p engine.ExecParams) events {
	t.Helper()
	var out events
	err := engine.Run(t.Context(), db.wrap(), p, func(e *dbselectv1.ExecuteQueryResponse) error {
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

func TestServers(t *testing.T) {
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			db := prepared(t, server.env)
			ctx := t.Context()

			t.Run("info names the server", func(t *testing.T) {
				info := db.Info()
				if info.Engine != server.want || info.ServerVersion == "" || strings.Contains(info.ServerVersion, "MariaDB") {
					t.Errorf("engine = %v, version = %q", info.Engine, info.ServerVersion)
				}
				// The test user holds no privilege over the server's files or other sessions.
				if info.Database != schema || info.DefaultSchema != schema || info.Username != "dbselect" || info.Host == "" || info.Port == 0 || info.Privileged {
					t.Errorf("info = %+v", info)
				}
				enginetest.Holds(t, Driver{}, db.wrap())
			})

			t.Run("catalog", func(t *testing.T) {
				schemas, err := db.Catalog(ctx, false)
				if err != nil {
					t.Fatal(err)
				}
				var own *dbselectv1.Schema
				for _, s := range schemas {
					if s.GetSystem() {
						t.Errorf("system schema %q listed", s.GetName())
					}
					if s.GetName() == schema {
						own = s
					}
				}
				if own == nil {
					t.Fatalf("schema %q is missing from %v", schema, schemas)
				}
				kinds := map[string]dbselectv1.RelationKind{}
				for _, r := range own.GetRelations() {
					kinds[r.GetName()] = r.GetKind()
					if r.GetName() == "pets" && !slices.Equal(r.GetColumns(), []string{"id", "owner_id", "name"}) {
						t.Errorf("pets columns = %v", r.GetColumns())
					}
				}
				if kinds["people"] != dbselectv1.RelationKind_RELATION_KIND_TABLE || kinds["grown"] != dbselectv1.RelationKind_RELATION_KIND_VIEW {
					t.Errorf("kinds = %v", kinds)
				}
				all, err := db.Catalog(ctx, true)
				if err != nil {
					t.Fatal(err)
				}
				if !slices.ContainsFunc(all, func(s *dbselectv1.Schema) bool { return s.GetName() == "information_schema" && s.GetSystem() }) {
					t.Error("information_schema is missing when system schemas are asked for")
				}
			})

			t.Run("the catalog names what a star leaves out", func(t *testing.T) {
				if _, err := db.db.ExecContext(ctx, "CREATE TABLE veiled (id INT PRIMARY KEY, secret INT INVISIBLE, name INT)"); err != nil {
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
						if s.GetName() == schema {
							omits[r.GetName()] = r.GetStarOmits()
						}
					}
				}
				if !slices.Equal(omits["veiled"], []string{"secret"}) || len(omits["people"]) != 0 {
					t.Errorf("a star leaves out %v", omits)
				}
			})

			t.Run("an estimate is current", func(t *testing.T) {
				// MySQL caches the statistics a session with the default expiry reads, here those of an empty table.
				for _, statement := range []string{
					"CREATE TABLE fresh (id INT PRIMARY KEY)",
					"SELECT TABLE_ROWS FROM information_schema.TABLES WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = 'fresh'",
					"INSERT INTO fresh VALUES (1), (2), (3), (4), (5)",
				} {
					if _, err := db.db.ExecContext(ctx, statement); err != nil {
						t.Fatalf("%s: %v", statement, err)
					}
				}
				schemas, err := db.Catalog(ctx, false)
				if err != nil {
					t.Fatal(err)
				}
				for _, s := range schemas {
					for _, r := range s.GetRelations() {
						if s.GetName() == schema && r.GetName() == "fresh" && r.GetEstimatedRows() != 5 {
							t.Errorf("catalog estimate = %v", r.GetEstimatedRows())
						}
					}
				}
				r, err := db.Relation(ctx, schema, "fresh")
				if err != nil {
					t.Fatal(err)
				}
				if r.GetEstimatedRows() != 5 {
					t.Errorf("relation estimate = %v", r.GetEstimatedRows())
				}
			})

			t.Run("relation", func(t *testing.T) {
				r, err := db.Relation(ctx, schema, "people")
				if err != nil {
					t.Fatal(err)
				}
				if r.GetKind() != dbselectv1.RelationKind_RELATION_KIND_TABLE || r.GetComment() != "who is who" || !slices.Equal(r.GetPrimaryKey(), []string{"id"}) {
					t.Errorf("relation = %v %q %v", r.GetKind(), r.GetComment(), r.GetPrimaryKey())
				}
				columns := map[string]*dbselectv1.ColumnDetails{}
				for _, c := range r.GetColumns() {
					columns[c.GetName()] = c
				}
				if c := columns["id"]; !c.GetPrimaryKey() || c.GetIdentity() != "auto_increment" || c.GetCategory() != dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER || c.GetNullable() {
					t.Errorf("id = %v", c)
				}
				if c := columns["mood"]; !slices.Equal(c.GetEnumLabels(), []string{"glad", "it's fine"}) || !c.GetNullable() || c.GetCategory() != dbselectv1.TypeCategory_TYPE_CATEGORY_ENUM {
					t.Errorf("mood = %v", c)
				}
				if c := columns["score"]; !strings.HasPrefix(c.GetDefaultValue(), "1.5") || c.GetDataType() != "decimal(5,2)" {
					t.Errorf("score = %v", c)
				}
				if c := columns["born"]; c.GetCategory() != dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME {
					t.Errorf("born = %v", c)
				}
				if c := columns["photo"]; c.GetCategory() != dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY {
					t.Errorf("photo = %v", c)
				}
				constraints := map[string]*dbselectv1.Constraint{}
				for _, c := range r.GetConstraints() {
					constraints[c.GetName()] = c
				}
				if c := constraints["PRIMARY"]; c.GetKind() != dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY || c.GetDefinition() != "PRIMARY KEY (`id`)" {
					t.Errorf("primary = %v", c)
				}
				if c := constraints["people_name"]; c.GetKind() != dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE || !slices.Equal(c.GetColumns(), []string{"name"}) {
					t.Errorf("unique = %v", c)
				}
				if c := constraints["people_score"]; c.GetKind() != dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK || !strings.Contains(c.GetDefinition(), "score") || !slices.Equal(c.GetColumns(), []string{"score"}) {
					t.Errorf("check = %v", c)
				}
				if !slices.ContainsFunc(r.GetIndexes(), func(i *dbselectv1.Index) bool {
					return i.GetName() == "people_born" && !i.GetUnique() && slices.Equal(i.GetColumns(), []string{"born"})
				}) {
					t.Errorf("indexes = %v", r.GetIndexes())
				}
				if len(r.GetTriggers()) != 1 || !strings.HasPrefix(r.GetTriggers()[0].GetDefinition(), "CREATE TRIGGER `dbselect`.`people_audit` AFTER DELETE ON `dbselect`.`people` FOR EACH ROW") {
					t.Errorf("triggers = %v", r.GetTriggers())
				}
				if !strings.HasPrefix(r.GetDefinition(), "CREATE TABLE `people`") {
					t.Errorf("definition = %q", r.GetDefinition())
				}

				pets, err := db.Relation(ctx, schema, "pets")
				if err != nil {
					t.Fatal(err)
				}
				if !slices.ContainsFunc(pets.GetConstraints(), func(c *dbselectv1.Constraint) bool {
					return c.GetKind() == dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY && c.GetReferencedTable() == "people" &&
						slices.Equal(c.GetReferencedColumns(), []string{"id"}) && strings.HasSuffix(c.GetDefinition(), "ON DELETE CASCADE")
				}) {
					t.Errorf("pets constraints = %v", pets.GetConstraints())
				}

				view, err := db.Relation(ctx, schema, "grown")
				if err != nil {
					t.Fatal(err)
				}
				if view.GetKind() != dbselectv1.RelationKind_RELATION_KIND_VIEW || len(view.GetPrimaryKey()) != 0 || !strings.Contains(view.GetDefinition(), "VIEW") {
					t.Errorf("view = %v", view)
				}
				if _, err := db.Relation(ctx, schema, "missing"); !errors.Is(err, engine.ErrRelationNotFound) {
					t.Errorf("missing relation: err = %v", err)
				}
			})

			t.Run("rows", func(t *testing.T) {
				filter := func(b dbselectv1.ColumnFilter_builder) []*dbselectv1.ColumnFilter {
					return []*dbselectv1.ColumnFilter{b.Build()}
				}
				sorted := []*dbselectv1.SortKey{dbselectv1.SortKey_builder{Column: proto.String("id")}.Build()}
				tests := map[string]struct {
					params engine.RowsParams
					want   []string
				}{
					"a page, sorted": {
						params: engine.RowsParams{Limit: 2, Offset: 1, Sort: sorted},
						want:   []string{"Grace", "alan"},
					},
					"sorted descending": {
						params: engine.RowsParams{Limit: 1, Sort: []*dbselectv1.SortKey{dbselectv1.SortKey_builder{Column: proto.String("score"), Descending: proto.Bool(true)}.Build()}},
						want:   []string{"Ada"},
					},
					"contains ignores case": {
						params: engine.RowsParams{Limit: 10, Sort: sorted, Filters: filter(dbselectv1.ColumnFilter_builder{Column: proto.String("name"), Contains: proto.String("A")})},
						want:   []string{"Ada", "Grace", "alan", "Margaret"},
					},
					"contains takes the pattern's characters literally": {
						params: engine.RowsParams{Limit: 10, Filters: filter(dbselectv1.ColumnFilter_builder{Column: proto.String("name"), Contains: proto.String("0%_d")})},
						want:   []string{"100%_done"},
					},
					"equals": {
						params: engine.RowsParams{Limit: 10, Filters: filter(dbselectv1.ColumnFilter_builder{Column: proto.String("id"), Equals: proto.String("4")})},
						want:   []string{"Linus"},
					},
					"number range": {
						params: engine.RowsParams{Limit: 10, Sort: sorted, Filters: filter(dbselectv1.ColumnFilter_builder{
							Column: proto.String("score"), NumberRange: dbselectv1.NumberRange_builder{Min: proto.String("7"), Max: proto.String("9")}.Build(),
						})},
						want: []string{"Grace", "alan"},
					},
					"date range includes its last day": {
						params: engine.RowsParams{Limit: 10, Sort: sorted, Filters: filter(dbselectv1.ColumnFilter_builder{
							Column: proto.String("born"), DateRange: dbselectv1.DateRange_builder{From: proto.String("1906-12-09"), To: proto.String("1912-06-23")}.Build(),
						})},
						want: []string{"Grace", "alan"},
					},
					"a set with null": {
						params: engine.RowsParams{Limit: 10, Sort: sorted, Filters: filter(dbselectv1.ColumnFilter_builder{
							Column: proto.String("mood"), In: dbselectv1.ValueSet_builder{Values: []string{"it's fine"}, IncludeNull: proto.Bool(true)}.Build(),
						})},
						want: []string{"Grace", "alan", "Margaret"},
					},
					"a raw condition": {
						params: engine.RowsParams{Limit: 10, Where: "score IS NULL"},
						want:   []string{"Margaret"},
					},
				}
				for name, tt := range tests {
					t.Run(name, func(t *testing.T) {
						tt.params.Schema, tt.params.Name = schema, "people"
						tt.params.ExactCountThreshold = 1000
						result, count, err := db.Rows(ctx, tt.params)
						if err != nil {
							t.Fatal(err)
						}
						if got := names(result); !slices.Equal(got, tt.want) {
							t.Errorf("got %v, want %v", got, tt.want)
						}
						if !count.GetExact() {
							t.Errorf("count = %v, want an exact one under the threshold", count)
						}
					})
				}

				// An unsorted read walks the index on n, which holds every column.
				t.Run("pages in the row key's order", func(t *testing.T) {
					enginetest.KeyOrder(t, enginetest.Ordered{
						DB: db.wrap(), Schema: schema, Name: "paged", Table: "paged",
						Create: "CREATE TABLE paged (code VARCHAR(10) PRIMARY KEY, n INT NOT NULL, kind VARCHAR(10) NOT NULL, UNIQUE KEY paged_n (n, kind))",
					})
				})

				result, count, err := db.Rows(ctx, engine.RowsParams{Schema: schema, Name: "people", Limit: 1, Sort: sorted})
				if err != nil {
					t.Fatal(err)
				}
				if count.GetExact() || count.GetValue() == 0 {
					t.Errorf("count = %v, want an estimate over a threshold of zero", count)
				}
				cells := result.GetRows()[0].GetCells()
				if got := cells[5].GetText(); got != `\x00ff10` {
					t.Errorf("binary cell = %q", got)
				}
				if got := cells[4].GetText(); got != "1815-12-10" {
					t.Errorf("date cell = %q", got)
				}
				if got := result.GetColumns()[6]; got.GetCategory() != dbselectv1.TypeCategory_TYPE_CATEGORY_JSON && server.want == dbselectv1.Engine_ENGINE_MYSQL {
					t.Errorf("json column = %v", got)
				}

				n, err := db.Count(ctx, schema, "people", nil, "mood = 'glad'")
				if err != nil || n != 3 {
					t.Errorf("count = %d, %v", n, err)
				}
				values, truncated, err := db.DistinctValues(ctx, schema, "people", "mood", 1)
				if err != nil {
					t.Fatal(err)
				}
				if !truncated || len(values) != 1 || values[0].GetValue().GetText() != "glad" || values[0].GetCount() != 3 {
					t.Errorf("distinct = %v, truncated = %t", values, truncated)
				}
			})

			t.Run("edit", func(t *testing.T) {
				rowKey := func(name string) *dbselectv1.RowKey {
					t.Helper()
					found, _, err := db.Rows(ctx, engine.RowsParams{Schema: schema, Name: "people", Limit: 2, Where: "name = " + engine.Literal(name), ExactCountThreshold: 1000})
					if err != nil || len(found.GetRows()) != 1 {
						t.Fatalf("%s: found = %v, %v", name, found, err)
					}
					return dbselectv1.RowKey_builder{Cells: found.GetRows()[0].GetCells()[:1]}.Build()
				}
				named := func(name string) *dbselectv1.NewRow {
					return dbselectv1.NewRow_builder{Values: []*dbselectv1.CellChange{change("name", cell(name))}}.Build()
				}
				set := func(key *dbselectv1.RowKey, column, value string) *dbselectv1.RowUpdate {
					return dbselectv1.RowUpdate_builder{Key: key, Changes: []*dbselectv1.CellChange{change(column, cell(value))}}.Build()
				}

				inserted, shown, err := commit(ctx, db, schema, "people", engine.Changes{Inserts: []*dbselectv1.NewRow{
					dbselectv1.NewRow_builder{Values: []*dbselectv1.CellChange{
						change("name", cell("it's new")),
						change("mood", dbselectv1.Cell_builder{IsNull: proto.Bool(true)}.Build()),
					}}.Build(),
				}})
				if err != nil {
					t.Fatal(err)
				}
				if inserted != 1 || !strings.Contains(shown, "VALUES ('it''s new', NULL)") {
					t.Errorf("inserted = %d, shown = %q", inserted, shown)
				}
				id := rowKey("it's new")

				affected, _, err := commit(ctx, db, schema, "people", engine.Changes{Updates: []*dbselectv1.RowUpdate{set(id, "score", "9.25")}})
				if err != nil || affected != 1 {
					t.Fatalf("update: %d, %v", affected, err)
				}
				same, _, err := commit(ctx, db, schema, "people", engine.Changes{Updates: []*dbselectv1.RowUpdate{set(id, "score", "9.25")}})
				if err != nil || same != 1 {
					t.Errorf("an update that changes nothing still matches its row: %d, %v", same, err)
				}
				if _, _, err := commit(ctx, db, schema, "people", engine.Changes{Updates: []*dbselectv1.RowUpdate{set(key("999999"), "score", "1")}}); err == nil || !strings.Contains(err.Error(), "matched 0 rows") {
					t.Errorf("update of a missing row: err = %v", err)
				}

				// The name is unique: only the deletes, then the updates, then the inserts fit in one transaction.
				if _, _, err := commit(ctx, db, schema, "people", engine.Changes{Inserts: []*dbselectv1.NewRow{named("first"), named("second")}}); err != nil {
					t.Fatal(err)
				}
				every, shown, err := commit(ctx, db, schema, "people", engine.Changes{
					Inserts: []*dbselectv1.NewRow{named("second")},
					Updates: []*dbselectv1.RowUpdate{set(rowKey("second"), "name", "first")},
					Deletes: []*dbselectv1.RowKey{rowKey("first")},
				})
				if err != nil || every != 3 {
					t.Fatalf("every kind: %d, %v", every, err)
				}
				if lines := strings.Split(shown, "\n"); len(lines) != 3 || !strings.HasPrefix(lines[0], "DELETE") || !strings.HasPrefix(lines[1], "UPDATE") || !strings.HasPrefix(lines[2], "INSERT") {
					t.Errorf("shown = %q", shown)
				}
				if _, _, err := commit(ctx, db, schema, "people", engine.Changes{
					Deletes: []*dbselectv1.RowKey{rowKey("first")},
					Inserts: []*dbselectv1.NewRow{named("Ada")},
				}); db.Describe(err).GetCode() != "23000" {
					t.Errorf("a duplicate name: err = %v, described as %v", err, db.Describe(err))
				}
				kept := rowKey("first")

				deleted, _, err := commit(ctx, db, schema, "people", engine.Changes{Deletes: []*dbselectv1.RowKey{id, kept, rowKey("second")}})
				if err != nil || deleted != 3 {
					t.Fatalf("delete: %d, %v", deleted, err)
				}
				if _, _, err := commit(ctx, db, schema, "nokey", engine.Changes{Deletes: []*dbselectv1.RowKey{key("1")}}); !errors.Is(err, engine.ErrNoRowKey) {
					t.Errorf("delete without a key: err = %v", err)
				}
				codes, err := db.Relation(ctx, schema, "codes")
				if err != nil || !slices.Equal(codes.GetRowKey(), []string{"code"}) || len(codes.GetPrimaryKey()) != 0 {
					t.Fatalf("codes row key = %v, primary key = %v, %v", codes.GetRowKey(), codes.GetPrimaryKey(), err)
				}
				byCode := dbselectv1.RowUpdate_builder{Key: key("b"), Changes: []*dbselectv1.CellChange{change("note", cell("by code"))}}.Build()
				if n, _, err := commit(ctx, db, schema, "codes", engine.Changes{Updates: []*dbselectv1.RowUpdate{byCode}}); err != nil || n != 1 {
					t.Errorf("update by a unique key = %d, %v", n, err)
				}
				defaults, _, err := commit(ctx, db, schema, "audit", engine.Changes{Inserts: []*dbselectv1.NewRow{{}}})
				if err != nil || defaults != 1 {
					t.Errorf("a row of defaults: %d, %v", defaults, err)
				}
			})

			t.Run("import", func(t *testing.T) {
				columns := []string{"name", "score"}
				people := func(prefix string, n int) []*dbselectv1.Row {
					rows := make([]*dbselectv1.Row, n)
					for i := range rows {
						rows[i] = dbselectv1.Row_builder{Cells: []*dbselectv1.Cell{cell(fmt.Sprintf("%s-%d", prefix, i+1)), cell("1")}}.Build()
					}
					return rows
				}
				count := func() uint64 {
					t.Helper()
					n, err := db.Count(ctx, schema, "imported", nil, "")
					if err != nil {
						t.Fatal(err)
					}
					return n
				}
				before := count()

				// More rows than one statement holds, in two requests.
				imp, err := db.BeginImport(ctx, schema, "imported", columns)
				if err != nil {
					t.Fatal(err)
				}
				rows := people("kept", 1200)
				for _, part := range [][]*dbselectv1.Row{rows[:700], rows[700:]} {
					if err := imp.Insert(ctx, part); err != nil {
						t.Fatal(err)
					}
				}
				if got := count(); got != before {
					t.Fatalf("rows are seen before the commit: %d", got)
				}
				if err := imp.Commit(ctx); err != nil {
					t.Fatal(err)
				}
				if got := count(); got != before+1200 {
					t.Fatalf("count after the commit = %d", got)
				}

				// The 777th row repeats the name of the import's third.
				imp, err = db.BeginImport(ctx, schema, "imported", columns)
				if err != nil {
					t.Fatal(err)
				}
				if err := imp.Insert(ctx, people("lost", 600)); err != nil {
					t.Fatal(err)
				}
				rows = people("more", 400)
				rows[176].GetCells()[0].SetText("lost-3")
				err = imp.Insert(ctx, rows)
				var refused *engine.RowError
				if !errors.As(err, &refused) || refused.Row != 777 || db.Describe(refused.Err).GetCode() != "23000" {
					t.Fatalf("err = %v", err)
				}
				if err := imp.Commit(ctx); !errors.Is(err, engine.ErrImportEnded) {
					t.Errorf("a commit after the refusal: %v", err)
				}

				imp, err = db.BeginImport(ctx, schema, "imported", columns)
				if err != nil {
					t.Fatal(err)
				}
				if err := imp.Insert(ctx, people("dropped", 3)); err != nil {
					t.Fatal(err)
				}
				imp.Rollback()
				if got := count(); got != before+1200 {
					t.Errorf("count after a refusal and a rollback = %d", got)
				}
			})

			t.Run("alter", func(t *testing.T) {
				alter := func(table string, changes ...*dbselectv1.TableChange) (int, error) {
					stmts, err := db.PlanAlter(ctx, schema, table, changes)
					if err != nil {
						return 0, err
					}
					return db.ApplyDDL(ctx, stmts)
				}
				// declared is a table as the server declares it, where every attribute of a column shows.
				declared := func(table string) string {
					t.Helper()
					var name, text string
					if err := db.db.QueryRowContext(ctx, "SHOW CREATE TABLE "+quote(schema, table)).Scan(&name, &text); err != nil {
						t.Fatal(err)
					}
					return text
				}
				column := func(table, name string) string {
					t.Helper()
					definition, ok := columnDefinition(declared(table), name)
					if !ok {
						t.Fatalf("%s has no column %s:\n%s", table, name, declared(table))
					}
					return strings.ToLower(definition)
				}
				add := func(name, dataType string) *dbselectv1.TableChange {
					return dbselectv1.TableChange_builder{AddColumn: dbselectv1.ColumnSpec_builder{
						Name: proto.String(name), DataType: proto.String(dataType), Nullable: proto.Bool(true),
					}.Build()}.Build()
				}
				set := func(c dbselectv1.AlterColumn_builder) *dbselectv1.TableChange {
					return dbselectv1.TableChange_builder{AlterColumn: c.Build()}.Build()
				}
				constraint := func(spec dbselectv1.ConstraintSpec_builder) *dbselectv1.TableChange {
					return dbselectv1.TableChange_builder{AddConstraint: spec.Build()}.Build()
				}
				drop := func(name string, kind dbselectv1.ConstraintKind) *dbselectv1.TableChange {
					return dbselectv1.TableChange_builder{DropConstraint: dbselectv1.DropConstraint_builder{Name: proto.String(name), Kind: kind.Enum()}.Build()}.Build()
				}

				stmts, err := db.PlanCreate(schema, "altered", dbselectv1.TableSpec_builder{
					Columns: []*dbselectv1.ColumnSpec{
						dbselectv1.ColumnSpec_builder{Name: proto.String("id"), DataType: proto.String("int AUTO_INCREMENT")}.Build(),
						dbselectv1.ColumnSpec_builder{Name: proto.String("label"), DataType: proto.String("varchar(20) COMMENT 'the label'"), DefaultValue: proto.String("'x'")}.Build(),
						dbselectv1.ColumnSpec_builder{Name: proto.String("qty"), DataType: proto.String("int"), Nullable: proto.Bool(true)}.Build(),
						dbselectv1.ColumnSpec_builder{Name: proto.String("owner_id"), DataType: proto.String("int"), Nullable: proto.Bool(true)}.Build(),
					},
					PrimaryKey: []string{"id"},
				}.Build())
				if err != nil {
					t.Fatal(err)
				}
				if n, err := db.ApplyDDL(ctx, stmts); err != nil || n != 1 {
					t.Fatalf("create: %d, %v", n, err)
				}

				// A type and a nullability are changed by declaring the column again: nothing else of it is lost.
				n, err := alter("altered",
					set(dbselectv1.AlterColumn_builder{Name: proto.String("id"), DataType: proto.String("bigint")}),
					set(dbselectv1.AlterColumn_builder{Name: proto.String("label"), DataType: proto.String("varchar(50)")}),
					set(dbselectv1.AlterColumn_builder{Name: proto.String("qty"), Nullable: proto.Bool(false), DefaultValue: proto.String("5")}),
				)
				if err != nil || n != 4 {
					t.Fatalf("columns: %d, %v", n, err)
				}
				if got := column("altered", "id"); !strings.HasPrefix(got, "bigint") || !strings.Contains(got, "not null auto_increment") {
					t.Errorf("id = %s", got)
				}
				if got := column("altered", "label"); !strings.HasPrefix(got, "varchar(50)") || !strings.Contains(got, "not null default 'x' comment 'the label'") {
					t.Errorf("label = %s", got)
				}
				if got := column("altered", "qty"); !strings.Contains(got, "not null default") || !strings.Contains(got, "5") {
					t.Errorf("qty = %s", got)
				}
				if n, err := alter("altered", set(dbselectv1.AlterColumn_builder{Name: proto.String("qty"), Nullable: proto.Bool(true), DefaultValue: proto.String("")})); err != nil || n != 2 {
					t.Fatalf("qty back: %d, %v", n, err)
				}
				if got := column("altered", "qty"); strings.Contains(got, "not null") || strings.Contains(got, "5") {
					t.Errorf("qty = %s", got)
				}

				// Keys are added in one way and dropped each in its own.
				n, err = alter("altered",
					constraint(dbselectv1.ConstraintSpec_builder{Name: proto.String("altered_label"), Kind: dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE.Enum(), Columns: []string{"label"}}),
					constraint(dbselectv1.ConstraintSpec_builder{Name: proto.String("altered_qty"), Kind: dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK.Enum(), Check: proto.String("qty >= 0")}),
					constraint(dbselectv1.ConstraintSpec_builder{
						Name: proto.String("altered_owner"), Kind: dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY.Enum(), Columns: []string{"owner_id"},
						ReferencedSchema: proto.String(schema), ReferencedTable: proto.String("people"), ReferencedColumns: []string{"id"}, OnDelete: proto.String("cascade"),
					}),
					dbselectv1.TableChange_builder{AddIndex: dbselectv1.IndexSpec_builder{Columns: []string{"qty", "label"}}.Build()}.Build(),
				)
				if err != nil || n != 4 {
					t.Fatalf("keys: %d, %v", n, err)
				}
				for _, want := range []string{"UNIQUE KEY `altered_label`", "CONSTRAINT `altered_qty` CHECK", "CONSTRAINT `altered_owner` FOREIGN KEY (`owner_id`) REFERENCES `people` (`id`) ON DELETE CASCADE", "KEY `altered_qty_label_idx` (`qty`,`label`)"} {
					if !strings.Contains(declared("altered"), want) {
						t.Errorf("no %s in:\n%s", want, declared("altered"))
					}
				}
				n, err = alter("altered",
					drop("altered_owner", dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY),
					drop("altered_qty", dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK),
					drop("altered_label", dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE),
					dbselectv1.TableChange_builder{DropIndex: proto.String("altered_qty_label_idx")}.Build(),
					dbselectv1.TableChange_builder{DropColumn: proto.String("owner_id")}.Build(),
					dbselectv1.TableChange_builder{RenameColumn: dbselectv1.RenameColumn_builder{Name: proto.String("qty"), NewName: proto.String("quantity")}.Build()}.Build(),
				)
				if err != nil || n != 6 {
					t.Fatalf("drops: %d, %v", n, err)
				}
				if got := column("altered", "quantity"); !strings.HasPrefix(got, "int") {
					t.Errorf("quantity = %s", got)
				}
				for _, gone := range []string{"altered_label", "altered_qty`", "altered_owner", "altered_qty_label_idx", "owner_id", "`qty`"} {
					if strings.Contains(declared("altered"), gone) {
						t.Errorf("%s is still in:\n%s", gone, declared("altered"))
					}
				}

				// The server commits each statement as it runs: a refusal says how many stay.
				n, err = alter("altered", add("kept", "int"), add("kept", "int"), add("never", "int"))
				if db.Describe(err) == nil || n != 1 {
					t.Fatalf("a refused change: %d, %v", n, err)
				}
				if got := column("altered", "kept"); !strings.HasPrefix(got, "int") {
					t.Errorf("kept = %s", got)
				}

				if n, err := alter("altered", dbselectv1.TableChange_builder{RenameTable: proto.String("renamed")}.Build()); err != nil || n != 1 {
					t.Fatalf("rename: %d, %v", n, err)
				}
				if r, err := db.Relation(ctx, schema, "renamed"); err != nil || r.GetSchema() != schema {
					t.Fatalf("renamed = %v, %v", r, err)
				}
				stmts, _ = db.PlanDrop(schema, "renamed")
				if _, err := db.ApplyDDL(ctx, stmts); err != nil {
					t.Fatal(err)
				}
				if _, err := db.Relation(ctx, schema, "renamed"); !errors.Is(err, engine.ErrRelationNotFound) {
					t.Errorf("after the drop: %v", err)
				}
			})

			t.Run("execute", func(t *testing.T) {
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
				if tag := got[7].GetDone().GetCommandTag(); tag != "CREATE" {
					t.Errorf("create tag = %q", tag)
				}
				if finished := got[8].GetFinished(); finished.GetStatementCount() != 3 || finished.GetCancelled() {
					t.Errorf("finished = %v", finished)
				}

				got = run(t, db, engine.ExecParams{SQL: "SELECT * FROM people", MaxRows: 2})
				if done := got[3].GetDone(); !done.GetTruncated() || done.GetRowCount() != 2 || !done.GetRowCountCapped() || len(got[2].GetRows().GetRows()) != 2 {
					t.Errorf("stopped run = %v", done)
				}
				got = run(t, db, engine.ExecParams{SQL: "SELECT * FROM people", MaxRows: 2, CountAll: true})
				if done := got[3].GetDone(); !done.GetTruncated() || done.GetRowCount() < 6 || done.GetRowCountCapped() || len(got[2].GetRows().GetRows()) != 2 {
					t.Errorf("counted run = %v", done)
				}

				got = run(t, db, engine.ExecParams{SQL: "SELECT 1;\nSELECT * FORM people;\nSELECT 2", MaxRows: 10})
				if got.kinds() != "started columns rows done started failed finished" {
					t.Fatalf("events = %s", got.kinds())
				}
				if failed := got[5].GetFailed(); failed.GetIndex() != 1 || failed.GetError().GetCode() != "42000" || failed.GetError().GetMessage() == "" {
					t.Errorf("failed = %v", failed)
				}

				// The server is every session's: a procedure left behind is a routine the next run's catalog finds.
				t.Cleanup(func() {
					drop := engine.ExecParams{SQL: "DROP PROCEDURE IF EXISTS twice; DROP PROCEDURE IF EXISTS pair"}
					if err := engine.Run(context.Background(), db.wrap(), drop, func(*dbselectv1.ExecuteQueryResponse) error { return nil }); err != nil {
						t.Errorf("failed to drop the procedures: %v", err)
					}
				})
				body := "CREATE PROCEDURE twice(IN n INT) BEGIN SELECT n * 2 AS doubled; END"
				got = run(t, db, engine.ExecParams{SQL: "DROP PROCEDURE IF EXISTS twice; " + body + "; CALL twice(21)", MaxRows: 10})
				if got.kinds() != "started done started done started columns rows done finished" {
					t.Fatalf("procedure events = %s: %v", got.kinds(), got)
				}
				if text := got[6].GetRows().GetRows()[0].GetCells()[0].GetText(); text != "42" {
					t.Errorf("procedure result = %q", text)
				}

				// A CALL returns each SELECT's result set, then a status of no columns, which is not one.
				body = "CREATE PROCEDURE pair() BEGIN SELECT 1 AS a; SELECT 2 AS b, 3 AS c UNION ALL SELECT 4, 5; END"
				got = run(t, db, engine.ExecParams{SQL: "DROP PROCEDURE IF EXISTS pair; " + body + "; CALL pair()", MaxRows: 10})
				if got.kinds() != "started done started done started columns rows result_done columns rows done finished" {
					t.Fatalf("CALL events = %s: %v", got.kinds(), got)
				}
				ended, second, done := got[7].GetResultDone(), got[8].GetColumns(), got[10].GetDone()
				if ended.GetResult() != 0 || ended.GetRowCount() != 1 || second.GetResult() != 1 || len(second.GetColumns()) != 2 ||
					got[9].GetRows().GetResult() != 1 || done.GetRowCount() != 2 || done.GetCommandTag() != "CALL 3" {
					t.Errorf("CALL = %v", got)
				}

				err := engine.Run(ctx, db, engine.ExecParams{SQL: "-- nothing", MaxRows: 10}, func(*dbselectv1.ExecuteQueryResponse) error { return nil })
				if !errors.Is(err, engine.ErrEmptyQuery) {
					t.Errorf("an empty query: err = %v", err)
				}
			})

			t.Run("cancel", func(t *testing.T) {
				if db.Cancel("nothing") {
					t.Error("cancelled a query that is not running")
				}
				started := make(chan struct{})
				done := make(chan events, 1)
				go func() {
					var got events
					_ = engine.Run(ctx, db, engine.ExecParams{QueryID: "q1", SQL: "SELECT SLEEP(20); SELECT 1", MaxRows: 10}, func(e *dbselectv1.ExecuteQueryResponse) error {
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
					if !last.GetCancelled() || time.Since(begin) > 5*time.Second {
						t.Errorf("finished = %v after %v: %s", last, time.Since(begin), got.kinds())
					}
				case <-time.After(10 * time.Second):
					t.Fatal("the query did not stop")
				}
				if got := run(t, db, engine.ExecParams{SQL: "SELECT 1", MaxRows: 1}); got.kinds() != "started columns rows done finished" {
					t.Errorf("after a cancel: %s", got.kinds())
				}
			})

			t.Run("cascade", func(t *testing.T) {
				enginetest.Cascade(t, enginetest.Cascades{DB: db, RowByRow: true})
			})

			// 100,000 children of 2,000 parents of one root: MariaDB before 11.1 deletes the children by a
			// subquery a row, which scanned the parents' unindexed temporary table, 8.3 s on 10.6 (2026-11-26).
			t.Run("a cascade through many rows", func(t *testing.T) {
				numbers := func(n int) string {
					arms := make([]string, n)
					for i := range arms {
						arms[i] = fmt.Sprintf("SELECT %d AS n", i)
					}
					return "(" + strings.Join(arms, " UNION ALL ") + ")"
				}
				drop := "DROP TABLE IF EXISTS cascade_many_children, cascade_many_parents, cascade_many_root"
				for _, statement := range []string{
					drop,
					"CREATE TABLE cascade_many_root (id INT PRIMARY KEY)",
					"CREATE TABLE cascade_many_parents (id INT PRIMARY KEY, root_id INT NOT NULL, FOREIGN KEY (root_id) REFERENCES cascade_many_root (id))",
					"CREATE TABLE cascade_many_children (id INT PRIMARY KEY, parent_id INT NOT NULL, FOREIGN KEY (parent_id) REFERENCES cascade_many_parents (id))",
					"INSERT INTO cascade_many_root VALUES (1)",
					"INSERT INTO cascade_many_parents SELECT a.n * 50 + b.n, 1 FROM " + numbers(40) + " a, " + numbers(50) + " b",
					"INSERT INTO cascade_many_children SELECT p.id * 50 + b.n, p.id FROM cascade_many_parents p, " + numbers(50) + " b",
				} {
					if _, err := db.db.ExecContext(ctx, statement); err != nil {
						t.Fatalf("%s: %v", statement, err)
					}
				}
				root := []*dbselectv1.RowKey{dbselectv1.RowKey_builder{Cells: []*dbselectv1.Cell{dbselectv1.Cell_builder{Text: proto.String("1")}.Build()}}.Build()}
				begin := time.Now()
				total, log, _, err := db.ApplyCascade(ctx, db.Info().DefaultSchema, "cascade_many_root", engine.Changes{Deletes: root})
				if err != nil || total != 1+2000+100000 {
					t.Fatalf("deleted %d rows: %v %q", total, err, log)
				}
				if applied := time.Since(begin); applied > 5*time.Second {
					t.Errorf("deleted in %v", applied)
				}
				if _, err := db.db.ExecContext(ctx, drop); err != nil {
					t.Fatal(err)
				}
			})

			t.Run("explain", func(t *testing.T) {
				got := run(t, db, engine.ExecParams{SQL: "SELECT p.name FROM people p JOIN pets x ON x.owner_id = p.id WHERE p.score > 1", MaxRows: 10, Explain: dbselectv1.ExplainMode_EXPLAIN_MODE_PLAN})
				if got.kinds() != "started done finished" {
					t.Fatalf("events = %s", got.kinds())
				}
				plan := got[1].GetDone().GetPlan()
				var tables []string
				for _, n := range enginetest.PlanNodes(plan.GetRoot()) {
					if len(n.GetMeasures()) > 0 || len(n.GetWarnings()) > 0 {
						t.Errorf("a plan not run measured %v", n)
					}
					if n.GetRelation() == "p" || n.GetRelation() == "x" {
						tables = append(tables, n.GetRelation())
						if !n.HasEstimatedRows() || n.HasActualRows() {
							t.Errorf("node = %v", n)
						}
					}
				}
				if len(tables) != 2 || plan.GetRaw() == "" || plan.HasExecutionMillis() {
					t.Errorf("tables %v in %v", tables, plan)
				}

				got = run(t, db, engine.ExecParams{SQL: "SELECT name FROM people WHERE score > 1", MaxRows: 10, Explain: dbselectv1.ExplainMode_EXPLAIN_MODE_ANALYZE})
				if plan := got[1].GetDone().GetPlan(); !plan.HasExecutionMillis() || !plan.GetRoot().HasLoops() {
					t.Errorf("analyzed = %v", plan)
				}

				// ANALYZE runs a write, a join so that MySQL runs it too: it is taken back, and inside a transaction only it is.
				console, err := db.Console(ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer console.Close()
				enginetest.Run(t, console, "BEGIN")
				enginetest.Run(t, console, "INSERT INTO nokey VALUES ('kept')")
				got = runOn(t, console, engine.ExecParams{SQL: "UPDATE people p JOIN pets x ON x.owner_id = p.id SET p.score = 1.25 WHERE p.id = 1", MaxRows: 10, Explain: dbselectv1.ExplainMode_EXPLAIN_MODE_ANALYZE})
				if got.kinds() != "started done finished" || got[2].GetFinished().GetTransaction() != dbselectv1.TransactionState_TRANSACTION_STATE_OPEN {
					t.Fatalf("events = %s: %v", got.kinds(), got)
				}
				rows := runOn(t, console, engine.ExecParams{SQL: "SELECT (SELECT COUNT(*) FROM nokey WHERE v = 'kept'), (SELECT COUNT(*) FROM people WHERE score = 1.25)", MaxRows: 1})
				if cells := rows[2].GetRows().GetRows()[0].GetCells(); cells[0].GetText() != "1" || cells[1].GetText() != "0" {
					t.Errorf("in the transaction: %v", cells)
				}
				enginetest.Run(t, console, "ROLLBACK")
				runOn(t, console, engine.ExecParams{SQL: "UPDATE people p JOIN pets x ON x.owner_id = p.id SET p.score = 1.25 WHERE p.id = 1", MaxRows: 10, Explain: dbselectv1.ExplainMode_EXPLAIN_MODE_ANALYZE})
				if n, err := db.Count(ctx, schema, "people", nil, "score = 1.25"); err != nil || n != 0 {
					t.Errorf("analyze kept %d rows: %v", n, err)
				}
			})

			t.Run("a typed explain is its plan for a caller that draws plans", func(t *testing.T) {
				mariadb := server.want == dbselectv1.Engine_ENGINE_MARIADB
				analyzed, planned, rows := "EXPLAIN ANALYZE ", "EXPLAIN FORMAT=TREE ", "EXPLAIN FORMAT=JSON "
				if mariadb {
					analyzed, planned, rows = "ANALYZE FORMAT=JSON ", "EXPLAIN FORMAT=JSON ", "EXPLAIN "
				}
				const query = "SELECT name FROM people WHERE score > 1"
				for name, tc := range map[string]struct {
					sql      string
					analyzed bool
				}{
					"one that ran":     {analyzed + query, true},
					"one that did not": {planned + query, false},
				} {
					got := run(t, db, engine.ExecParams{SQL: tc.sql + "; SELECT 1", MaxRows: 10, Plans: true})
					if got.kinds() != "started done started columns rows done finished" {
						t.Fatalf("%s: events = %s: %v", name, got.kinds(), got[1])
					}
					done := got[1].GetDone()
					var scan *dbselectv1.PlanNode
					for _, n := range enginetest.PlanNodes(done.GetPlan().GetRoot()) {
						if n.GetRelation() == "people" {
							scan = n
						}
					}
					if done.GetCommandTag() != "EXPLAIN" || scan == nil || scan.HasActualRows() != tc.analyzed || done.GetPlan().GetRaw() == "" {
						t.Errorf("%s: plan = %v", name, done.GetPlan())
					}
				}
				if mariadb {
					// ANALYZE counts what it read in pages, which the typed statement's plan scales as Explain analyze's.
					got := run(t, db, engine.ExecParams{SQL: analyzed + "SELECT COUNT(*) FROM people", MaxRows: 10, Plans: true})
					read := false
					for _, n := range enginetest.PlanNodes(got[1].GetDone().GetPlan().GetRoot()) {
						read = read || engine.MeasureOf(n, engine.MeasureRead).GetValue() >= 4096
					}
					if !read {
						t.Errorf("an analyzed plan read nothing: %v", got[1].GetDone().GetPlan())
					}

					// It ran as it was written, so what it wrote stays. MySQL's EXPLAIN ANALYZE changes no row itself.
					before := run(t, db, engine.ExecParams{SQL: "SELECT score FROM people WHERE id = 1", MaxRows: 1})[2].GetRows().GetRows()[0].GetCells()[0].GetText()
					run(t, db, engine.ExecParams{SQL: analyzed + "UPDATE people SET score = 7.75 WHERE id = 1", MaxRows: 10, Plans: true})
					if n, err := db.Count(ctx, schema, "people", nil, "score = 7.75"); err != nil || n != 1 {
						t.Errorf("a typed analyze kept %d rows: %v", n, err)
					}
					run(t, db, engine.ExecParams{SQL: "UPDATE people SET score = " + before + " WHERE id = 1", MaxRows: 10})
				}

				for name, p := range map[string]engine.ExecParams{
					"a caller that draws none": {SQL: analyzed + query, MaxRows: 10},
					"an EXPLAIN in rows":       {SQL: rows + query, MaxRows: 10, Plans: true},
				} {
					if got := run(t, db, p); got.kinds() != "started columns rows done finished" || got[3].GetDone().HasPlan() {
						t.Errorf("%s: events = %s", name, got.kinds())
					}
				}
			})

			t.Run("explain analyze measures and marks", func(t *testing.T) {
				console, err := db.Console(ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer console.Close()
				digits := "(SELECT 0 d UNION ALL SELECT 1 UNION ALL SELECT 2 UNION ALL SELECT 3 UNION ALL SELECT 4 UNION ALL SELECT 5 UNION ALL SELECT 6 UNION ALL SELECT 7 UNION ALL SELECT 8 UNION ALL SELECT 9)"
				enginetest.Run(t, console, "CREATE TEMPORARY TABLE plan_marks (id INT AUTO_INCREMENT PRIMARY KEY, v VARCHAR(200)) ENGINE=InnoDB")
				enginetest.Run(t, console, "INSERT INTO plan_marks (v) SELECT REPEAT('x', 100) FROM "+digits+" a, "+digits+" b, "+digits+" c, "+digits+" e")
				enginetest.Run(t, console, "UPDATE plan_marks SET v = 'y' WHERE id = 777")
				analyze := func(sql string) *dbselectv1.PlanNode {
					t.Helper()
					got := runOn(t, console, engine.ExecParams{SQL: sql, MaxRows: 10, Explain: dbselectv1.ExplainMode_EXPLAIN_MODE_ANALYZE})
					if got.kinds() != "started done finished" {
						t.Fatalf("events = %s: %v", got.kinds(), got)
					}
					return got[1].GetDone().GetPlan().GetRoot()
				}
				if server.want == dbselectv1.Engine_ENGINE_MYSQL {
					if got := marked(analyze("SELECT * FROM plan_marks WHERE v = 'y' LIMIT 3")); !slices.Equal(got, []string{"Filter"}) {
						t.Errorf("a limit that ran out: marked %v", got)
					}
					if got := marked(analyze("SELECT * FROM plan_marks LIMIT 3")); len(got) > 0 {
						t.Errorf("a limit that got its rows: marked %v", got)
					}
					return
				}
				enginetest.Run(t, console, "SET SESSION sort_buffer_size = 32768")
				var sort, scan *dbselectv1.PlanNode
				for _, n := range enginetest.PlanNodes(analyze("SELECT id FROM plan_marks ORDER BY v DESC, id")) {
					switch {
					case n.GetOperation() == "Filesort":
						sort = n
					case n.GetRelation() == "plan_marks":
						scan = n
					}
				}
				if sort == nil || !slices.Contains(sort.GetWarnings(), dbselectv1.PlanWarning_PLAN_WARNING_SPILL) ||
					engine.MeasureOf(sort, "Sort passes").GetValue() <= 0 || engine.MeasureOf(sort, engine.MeasureMemory).GetValue() <= 0 {
					t.Errorf("sort = %v", sort)
				}
				if read := engine.MeasureOf(scan, engine.MeasureRead).GetValue(); read <= 0 || int(read)%16384 != 0 {
					t.Errorf("scan = %v", scan)
				}
			})

			t.Run("activity, a statement cancelled, and a session ended", func(t *testing.T) {
				console, err := db.Console(ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer console.Close()
				done := make(chan time.Time, 1)
				go func() {
					_ = console.Execute(ctx, engine.ExecParams{SQL: "SELECT SLEEP(20) AS dbselect_activity", MaxRows: 1}, func(*dbselectv1.ExecuteQueryResponse) error { return nil })
					done <- time.Now()
				}()
				var sleeper *dbselectv1.BackendActivity
				for deadline := time.Now().Add(5 * time.Second); sleeper == nil && time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
					listed, err := db.Activity(ctx)
					backends := listed.Backends
					if err != nil {
						t.Fatal(err)
					}
					for _, b := range backends {
						if strings.Contains(b.GetQuery(), "dbselect_activity") && !strings.Contains(b.GetQuery(), "PROCESSLIST") {
							sleeper = b
						}
					}
				}
				if sleeper == nil {
					t.Fatal("the sleeping statement is not listed")
				}
				if sleeper.GetState() != "active" || !sleeper.GetIsSelf() || !sleeper.GetClient() || sleeper.GetUsername() != "dbselect" ||
					sleeper.GetDatabase() != "dbselect" || !sleeper.HasQueryStartTime() {
					t.Errorf("sleeper = %v", sleeper)
				}
				begin := time.Now()
				if err := db.CancelQuery(ctx, engine.Session{PID: sleeper.GetPid()}); err != nil {
					t.Fatal(err)
				}
				select {
				case end := <-done:
					if end.Sub(begin) > 5*time.Second {
						t.Errorf("the statement stopped after %v", end.Sub(begin))
					}
				case <-time.After(10 * time.Second):
					t.Fatal("the statement was not cancelled")
				}
				if console.Lost() {
					t.Fatal("a cancel ended the session")
				}

				if err := db.Terminate(ctx, engine.Session{PID: sleeper.GetPid()}); err != nil {
					t.Fatal(err)
				}
				_ = console.Execute(ctx, engine.ExecParams{SQL: "SELECT 1", MaxRows: 1}, func(*dbselectv1.ExecuteQueryResponse) error { return nil })
				if !console.Lost() {
					t.Error("the ended session is not lost")
				}
				if err := db.CancelQuery(ctx, engine.Session{PID: 1 << 40}); describe(err) == nil {
					t.Errorf("an unknown thread: %v", err)
				}
			})

			// On a session that may write: an AI client's query tool runs there when its connection may also execute.
			t.Run("a read-only query", func(t *testing.T) {
				count := func() uint64 {
					t.Helper()
					n, err := db.Count(ctx, schema, "nokey", nil, "")
					if err != nil {
						t.Fatal(err)
					}
					return n
				}
				before := count()
				for name, sql := range map[string]string{
					"a write":         "INSERT INTO nokey VALUES ('no')",
					"a table":         "CREATE TABLE made (v INT)",
					"a table emptied": "TRUNCATE TABLE nokey",
				} {
					if got := run(t, db, engine.ExecParams{SQL: sql, MaxRows: 10, ReadOnly: true}); got.kinds() != "started failed finished" {
						t.Errorf("%s: events = %s: %v", name, got.kinds(), got)
					}
				}
				err := engine.Run(ctx, db.wrap(), engine.ExecParams{SQL: "SELECT 1; DELETE FROM nokey", MaxRows: 10, ReadOnly: true}, func(*dbselectv1.ExecuteQueryResponse) error { return nil })
				if !errors.Is(err, engine.ErrManyStatements) {
					t.Errorf("more than one statement: err = %v", err)
				}
				// One console runs each statement after it, as a console a tab holds would.
				console, err := db.Console(ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer console.Close()
				for _, sql := range []string{"SET SESSION TRANSACTION READ WRITE", "COMMIT"} {
					if got := runOn(t, console, engine.ExecParams{SQL: sql, MaxRows: 10, ReadOnly: true}); got.kinds() != "started done finished" {
						t.Errorf("%s: %s: %v", sql, got.kinds(), got)
					}
					if got := runOn(t, console, engine.ExecParams{SQL: "INSERT INTO nokey VALUES ('no')", MaxRows: 10, ReadOnly: true}); got.kinds() != "started failed finished" {
						t.Fatalf("a write after %s: %s", sql, got.kinds())
					}
				}
				got := run(t, db, engine.ExecParams{SQL: "SELECT name FROM people ORDER BY id", MaxRows: 2, ReadOnly: true})
				if got.kinds() != "started columns rows done finished" {
					t.Fatalf("a read: events = %s: %v", got.kinds(), got)
				}
				if done := got[3].GetDone(); !done.GetTruncated() || len(got[2].GetRows().GetRows()) != 2 {
					t.Errorf("a read: done = %v", done)
				}
				if after := count(); after != before {
					t.Errorf("read-only queries changed nokey from %d rows to %d", before, after)
				}
				if got := runOn(t, console, engine.ExecParams{SQL: "INSERT INTO nokey VALUES ('yes')", MaxRows: 1}); got.kinds() != "started done finished" {
					t.Fatalf("a write afterwards: %s: %v", got.kinds(), got)
				}
			})

			t.Run("a call through engine.Run", func(t *testing.T) {
				value := func(got events) string {
					t.Helper()
					if got.kinds() != "started columns rows done finished" {
						t.Fatalf("events = %s: %v", got.kinds(), got)
					}
					return got[2].GetRows().GetRows()[0].GetCells()[0].GetText()
				}
				sessionless := db
				query := func(db *DB, sql string) events {
					t.Helper()
					return run(t, db, engine.ExecParams{SQL: sql, MaxRows: 10, ReadOnly: true})
				}

				t.Run("a read-only query cannot go on in a transaction that writes", func(t *testing.T) {
					readOnly := open(t, server.env, true)
					before, err := db.Count(ctx, schema, "nokey", nil, "")
					if err != nil {
						t.Fatal(err)
					}
					if got := query(readOnly, "START TRANSACTION READ WRITE"); got.kinds() != "started done finished" {
						t.Fatalf("START TRANSACTION: %s: %v", got.kinds(), got)
					}
					if got := query(readOnly, "DELETE FROM nokey"); got.kinds() != "started failed finished" {
						t.Errorf("DELETE: %s: %v", got.kinds(), got)
					}
					query(readOnly, "COMMIT")
					if after, err := db.Count(ctx, schema, "nokey", nil, ""); err != nil || after != before {
						t.Errorf("nokey went from %d rows to %d: %v", before, after, err)
					}
				})

				t.Run("a named lock is not held after its call", func(t *testing.T) {
					if got := value(query(sessionless, "SELECT GET_LOCK('dbselect_test_call', 0)")); got != "1" {
						t.Fatalf("GET_LOCK = %s", got)
					}
					released(t, db, "dbselect_test_call")
				})

				t.Run("a table lock is not held after its call", func(t *testing.T) {
					if got := query(sessionless, "LOCK TABLES nokey READ"); got.kinds() != "started done finished" {
						t.Fatalf("LOCK TABLES: %s: %v", got.kinds(), got)
					}
					other, err := db.db.Conn(ctx)
					if err != nil {
						t.Fatal(err)
					}
					defer other.Close()
					if _, err := other.ExecContext(ctx, "SET SESSION lock_wait_timeout = 2"); err != nil {
						t.Fatal(err)
					}
					if _, err := other.ExecContext(ctx, "INSERT INTO nokey VALUES ('unlocked')"); err != nil {
						t.Errorf("another session's write: %v", err)
					}
				})

				t.Run("the database a call chose is not the next call's", func(t *testing.T) {
					query(sessionless, "USE information_schema")
					if got := value(query(sessionless, "SELECT DATABASE()")); got != schema {
						t.Errorf("database = %s", got)
					}
				})

				t.Run("a write after autocommit was turned off is kept", func(t *testing.T) {
					query(sessionless, "SET autocommit = 0")
					if got := run(t, sessionless, engine.ExecParams{SQL: "INSERT INTO nokey VALUES ('committed')", MaxRows: 1}); got.kinds() != "started done finished" {
						t.Fatalf("INSERT: %s: %v", got.kinds(), got)
					}
					var n int
					if err := db.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM nokey WHERE v = 'committed'").Scan(&n); err != nil || n != 1 {
						t.Errorf("rows another session sees = %d: %v", n, err)
					}
				})
			})

			t.Run("a statement is stopped when its context ends", func(t *testing.T) {
				const sql = "UPDATE nokey SET v = 'late' WHERE v = 'early' AND SLEEP(3) = 0 LIMIT 1"
				if _, err := db.db.ExecContext(ctx, "INSERT INTO nokey VALUES ('early')"); err != nil {
					t.Fatal(err)
				}
				timed, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
				defer cancel()
				var got events
				err := engine.Run(timed, db, engine.ExecParams{SQL: sql, MaxRows: 1}, func(e *dbselectv1.ExecuteQueryResponse) error {
					got = append(got, e)
					return nil
				})
				if err != nil || got.kinds() != "started failed finished" {
					t.Fatalf("err = %v, events = %s: %v", err, got.kinds(), got)
				}
				// The server no longer runs it: a statement left alone would end, and write, after its three seconds.
				for running := 1; running > 0; time.Sleep(50 * time.Millisecond) {
					if err := db.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM information_schema.PROCESSLIST WHERE INFO = ?", sql).Scan(&running); err != nil {
						t.Fatal(err)
					}
				}
				var late int
				if err := db.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM nokey WHERE v = 'late'").Scan(&late); err != nil || late != 0 {
					t.Errorf("rows the stopped statement wrote = %d: %v", late, err)
				}
			})

			t.Run("a count limit", func(t *testing.T) {
				const many = "SELECT a.id FROM people a, people b, people c, people d, people e, people f"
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
					"is none for a run that asks":     {params: engine.ExecParams{SQL: "SELECT a.id FROM people a, people b", MaxRows: 2, CountAll: true}, rows: 2, count: 36},
				}
				for name, tt := range tests {
					t.Run(name, func(t *testing.T) {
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
			})

			t.Run("a read stopped after the server sent its last row leaves the next statement alone", func(t *testing.T) {
				console, err := db.Console(ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer console.Close()
				for range 50 {
					got := runOn(t, console, engine.ExecParams{SQL: "SELECT a.id FROM people a, people b; SELECT 1", MaxRows: 2})
					if got.kinds() != "started columns rows done started columns rows done finished" {
						t.Fatalf("events = %s: %v", got.kinds(), got)
					}
					if done := got[3].GetDone(); done.GetRowCount() != 2 || !done.GetRowCountCapped() {
						t.Fatalf("done = %v", done)
					}
				}
			})

			t.Run("a read is stopped on the server when its context ends", func(t *testing.T) {
				const where = "SLEEP(2) = 0"
				timed, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
				defer cancel()
				start := time.Now()
				if _, err := db.Count(timed, schema, "people", nil, where); !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("err = %v", err)
				}
				if took := time.Since(start); took > 2*time.Second {
					t.Errorf("took %s", took)
				}
				var running int
				if err := db.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM information_schema.PROCESSLIST WHERE INFO LIKE ? AND ID <> CONNECTION_ID()", "%"+where+"%").Scan(&running); err != nil || running != 0 {
					t.Errorf("%d statements still running: %v", running, err)
				}
			})

			t.Run("parameters", func(t *testing.T) {
				enginetest.BindsParameters(t, enginetest.Parameters{
					DB:       db.wrap(),
					Table:    "nokey",
					Decimal:  "12345678901234567890.123456789",
					Exponent: "1500",
					True:     "1",
					Date:     "2026-01-31",
					DateTime: "2026-01-31 14:30:00",
					Explains: true,
					Limit:    "SELECT v FROM nokey LIMIT :n",
				})
			})

			t.Run("a console", func(t *testing.T) {
				enginetest.Console(t, enginetest.Consoles{
					DB:        db,
					Schema:    schema,
					Name:      "nokey",
					Table:     "nokey",
					Sleep:     "SELECT SLEEP(10)",
					Cancelled: dbselectv1.TransactionState_TRANSACTION_STATE_OPEN,
					Many:      enginetest.Reads{SQL: "WITH RECURSIVE n (i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 500) SELECT a.i FROM n a CROSS JOIN n b", Rows: 250000},
				})
				console, err := db.Console(ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer console.Close()

				t.Run("the database a run chose is the next run's", func(t *testing.T) {
					enginetest.Run(t, console, "USE information_schema")
					got := runOn(t, console, engine.ExecParams{SQL: "SELECT DATABASE()", MaxRows: 1})
					if name := got[2].GetRows().GetRows()[0].GetCells()[0].GetText(); name != "information_schema" {
						t.Errorf("database = %s", name)
					}
					enginetest.Run(t, console, "USE "+schema)
				})

				t.Run("autocommit turned off opens a transaction at the first write", func(t *testing.T) {
					if done := enginetest.Run(t, console, "SET autocommit = 0"); done.GetTransaction() != dbselectv1.TransactionState_TRANSACTION_STATE_NONE {
						t.Errorf("after SET: %v", done)
					}
					if done := enginetest.Run(t, console, "INSERT INTO nokey VALUES ('pending')"); done.GetTransaction() != dbselectv1.TransactionState_TRANSACTION_STATE_OPEN {
						t.Errorf("after INSERT: %v", done)
					}
					if err := console.(engine.Transactor).Rollback(ctx); err != nil {
						t.Fatal(err)
					}
					enginetest.Run(t, console, "SET autocommit = 1")
				})

				t.Run("a named lock lasts until the console closes", func(t *testing.T) {
					other, err := db.Console(ctx)
					if err != nil {
						t.Fatal(err)
					}
					enginetest.Run(t, other, "SELECT GET_LOCK('dbselect_test_console', 0)")
					held := func() bool {
						var holder sql.NullInt64
						if err := db.db.QueryRowContext(ctx, "SELECT IS_USED_LOCK('dbselect_test_console')").Scan(&holder); err != nil {
							t.Fatal(err)
						}
						return holder.Valid
					}
					if !held() {
						t.Fatal("the lock is not held")
					}
					other.Close()
					released(t, db, "dbselect_test_console")
				})

				t.Run("a connection the server ends is lost", func(t *testing.T) {
					victim, err := db.Console(ctx)
					if err != nil {
						t.Fatal(err)
					}
					defer victim.Close()
					id := runOn(t, victim, engine.ExecParams{SQL: "SELECT CONNECTION_ID()", MaxRows: 1})[2].GetRows().GetRows()[0].GetCells()[0].GetText()
					enginetest.Run(t, console, "KILL "+id)
					runOn(t, victim, engine.ExecParams{SQL: "SELECT 1", MaxRows: 1})
					if !victim.Lost() {
						t.Fatal("the console is not lost")
					}
				})
			})

			t.Run("a read-only connection refuses writes", func(t *testing.T) {
				readOnly := open(t, server.env, true)
				if !readOnly.Info().ReadOnly {
					t.Error("info does not say read-only")
				}
				got := run(t, readOnly, engine.ExecParams{SQL: "INSERT INTO nokey VALUES ('no')", MaxRows: 1})
				if got.kinds() != "started failed finished" {
					t.Errorf("events = %s", got.kinds())
				}
				if _, _, err := readOnly.Rows(ctx, engine.RowsParams{Schema: schema, Name: "people", Limit: 1}); err != nil {
					t.Errorf("reading: %v", err)
				}
			})
		})
	}
}

func TestOpenRefusals(t *testing.T) {
	tests := map[string]struct {
		params  engine.Params
		wantErr error
	}{
		"no host":         {params: engine.Params{}, wantErr: engine.ErrNoTarget},
		"an unknown mode": {params: engine.Params{Host: "h", TLSMode: "verify-full"}, wantErr: errSettings},
		"a URL that does not parse": {
			params:  engine.Params{URL: "mysql://u:p@h:port/d"},
			wantErr: errSettings,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := Driver{}.Open(context.Background(), tt.params)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if tt.wantErr == errSettings && (Driver{}).Describe(err) == nil {
				t.Error("bad settings are not described as the caller's")
			}
		})
	}
}
