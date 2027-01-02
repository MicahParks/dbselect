package postgres

import (
	"context"
	"errors"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

const cockroachSchemaSQL = `
DROP SCHEMA IF EXISTS crtest CASCADE;
DROP SCHEMA IF EXISTS crtest_other CASCADE;
CREATE SCHEMA crtest;
CREATE SCHEMA crtest_other;
CREATE TYPE crtest.mood AS ENUM ('happy', 'sad');
CREATE TABLE crtest.people (
    id INT8 PRIMARY KEY,
    name STRING NOT NULL,
    mood crtest.mood,
    score DECIMAL(5, 2) DEFAULT 1.5,
    born DATE,
    profile JSONB,
    tags STRING[]
);
COMMENT ON TABLE crtest.people IS 'test people';
CREATE TABLE crtest.pets (
    id INT8 PRIMARY KEY,
    owner_id INT8 NOT NULL REFERENCES crtest.people (id) ON DELETE CASCADE,
    name STRING NOT NULL CHECK (name <> '')
);
CREATE TABLE crtest.nokey (v STRING);
CREATE VIEW crtest.names AS SELECT id, name FROM crtest.people;
CREATE VIEW crtest_other.names AS SELECT id FROM crtest.pets;
CREATE SEQUENCE crtest.ticket_seq;
INSERT INTO crtest.people
SELECT i, 'person ' || i::STRING, CASE WHEN i % 2 = 0 THEN 'happy' ELSE 'sad' END::crtest.mood, i * 1.25,
       '2000-01-01'::DATE + i, json_build_object('n', i), ARRAY['t' || (i % 3)::STRING]
FROM generate_series(1, 50) AS i;
INSERT INTO crtest.pets VALUES (1, 1, 'rex'), (2, 1, 'tom'), (3, 2, 'ace');
INSERT INTO crtest.nokey VALUES ('a'), ('b');`

// cockroachServers are the test nodes by their URLs as dbselect: the insecure one, and the secure one on the tls
// service's certificate, under verify-full, where every login signs in by its password.
func cockroachServers(t *testing.T) map[string]string {
	t.Helper()
	servers := map[string]string{}
	for name, env := range map[string]string{"insecure": "DBSELECT_TEST_COCKROACHDB_URL", "secure": cockroachTLSEnv} {
		if raw := os.Getenv(env); raw != "" {
			servers[name] = raw
		}
	}
	if len(servers) == 0 {
		t.Skipf("DBSELECT_TEST_COCKROACHDB_URL and %s are not set", cockroachTLSEnv)
	}
	return servers
}

const cockroachTLSEnv = "DBSELECT_TEST_COCKROACHDB_TLS_URL"

// cockroachAs is a node's URL as another login, by the same password.
func cockroachAs(t *testing.T, raw, user string) string {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if password, ok := u.User.Password(); ok {
		u.User = url.UserPassword(user, password)
	} else {
		u.User = url.User(user)
	}
	return u.String()
}

func cockroachOpen(t *testing.T, raw string) *DB {
	t.Helper()
	db, err := openParams(context.Background(), nil, engine.Params{URL: raw, PoolSize: 4, ApplicationName: "dbselect/test", ConnectTimeout: 10 * time.Second}, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	return db
}

func cockroachDB(t *testing.T, raw string) *DB {
	t.Helper()
	db := cockroachOpen(t, raw)
	if _, err := db.pool.Exec(context.Background(), cockroachSchemaSQL); err != nil {
		t.Fatal(err)
	}
	return db
}

// cockroachNode is the id of the node db's connections are on.
func cockroachNode(t *testing.T, db *DB) string {
	t.Helper()
	var id string
	if err := db.pool.QueryRow(t.Context(), "SHOW node_id").Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestCockroach(t *testing.T) {
	t.Parallel()
	for name, raw := range cockroachServers(t) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			testCockroach(t, raw)
		})
	}
}

// TestCockroachCascade runs on the secure server, the insecure one being of the same version: each table it makes takes
// CockroachDB a part of a second. It runs beside no other test: a delete reads the catalog, and CockroachDB has it start
// again where a table is made in the database meanwhile.
func TestCockroachCascade(t *testing.T) {
	raw := os.Getenv(cockroachTLSEnv)
	if raw == "" {
		t.Skipf("%s is not set", cockroachTLSEnv)
	}
	enginetest.Cascade(t, enginetest.Cascades{DB: cockroachOpen(t, raw).wrap()})
}

func testCockroach(t *testing.T, raw string) {
	db := cockroachDB(t, raw)
	ctx := t.Context()
	crCommit := func(name string, c engine.Changes) (int, error) {
		stmts, err := db.Plan(ctx, "crtest", name, c)
		if err != nil {
			return 0, err
		}
		return len(stmts), db.Apply(ctx, stmts)
	}
	count := func(t *testing.T, name, where string) uint64 {
		t.Helper()
		n, err := db.Count(ctx, "crtest", name, nil, where)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}

	t.Run("the server is named by its version", func(t *testing.T) {
		info := db.Info()
		if info.Engine != dbselectv1.Engine_ENGINE_COCKROACHDB || !strings.HasPrefix(info.ServerVersion, "26.") {
			t.Fatalf("info = %+v", info)
		}
		enginetest.Holds(t, Driver{}, db.wrap())
		u, _ := url.Parse(raw)
		port, err := strconv.ParseUint(u.Port(), 10, 16)
		if err != nil {
			t.Fatal(err)
		}
		password, _ := u.User.Password()
		for _, requested := range []dbselectv1.Engine{dbselectv1.Engine_ENGINE_POSTGRESQL, dbselectv1.Engine_ENGINE_COCKROACHDB} {
			opened, err := Driver{}.Open(ctx, engine.Params{Engine: requested, Host: u.Hostname(), Port: uint32(port), Database: "dbselect",
				Username: "dbselect", Password: password, TLSMode: u.Query().Get("sslmode")})
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := opened.(*Cockroach); !ok || opened.Info().Engine != dbselectv1.Engine_ENGINE_COCKROACHDB {
				t.Errorf("requested as %s: %T, %s", requested, opened, opened.Info().Engine)
			}
			opened.Close()
		}
		scheme := "cockroachdb://" + strings.TrimPrefix(raw, "postgresql://")
		opened, err := Driver{}.Open(ctx, engine.Params{URL: scheme})
		if err != nil {
			t.Fatal(err)
		}
		opened.Close()
	})

	t.Run("an admin and a login that cancels are privileged", func(t *testing.T) {
		for user, want := range map[string]bool{"dbselect_admin": true, "dbselect": true, "dbselect_plain": false} {
			other, err := openParams(ctx, nil, engine.Params{URL: cockroachAs(t, raw, user), PoolSize: 1}, "")
			if err != nil {
				t.Fatal(err)
			}
			if other.Info().Privileged != want {
				t.Errorf("%s privileged = %v", user, other.Info().Privileged)
			}
			other.Close()
		}
	})

	t.Run("the catalog leaves out what SELECT * does", func(t *testing.T) {
		schemas, err := db.Catalog(ctx, false)
		if err != nil {
			t.Fatal(err)
		}
		var crtest *dbselectv1.Schema
		for _, s := range schemas {
			if s.GetName() == "crdb_internal" {
				t.Error("crdb_internal is listed without the system schemas")
			}
			if s.GetName() == "crtest" {
				crtest = s
			}
		}
		if crtest == nil {
			t.Fatal("no crtest")
		}
		for _, r := range crtest.GetRelations() {
			if r.GetName() == "nokey" && !slices.Equal(r.GetColumns(), []string{"v"}) {
				t.Errorf("nokey's columns = %v", r.GetColumns())
			}
		}
		if len(crtest.GetEnumTypes()) != 1 || len(crtest.GetSequences()) != 1 {
			t.Errorf("enums = %v, sequences = %v", crtest.GetEnumTypes(), crtest.GetSequences())
		}
		system, err := db.Catalog(ctx, true)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.ContainsFunc(system, func(s *dbselectv1.Schema) bool { return s.GetName() == "crdb_internal" && s.GetSystem() }) {
			t.Error("crdb_internal is not a system schema")
		}
	})

	t.Run("a table without a key is kept by its rowid", func(t *testing.T) {
		r, err := db.Relation(ctx, "crtest", "nokey")
		if err != nil {
			t.Fatal(err)
		}
		if len(r.GetColumns()) != 1 || !slices.Equal(r.GetRowKey(), []string{"rowid"}) || !strings.Contains(r.GetDefinition(), "NOT VISIBLE") {
			t.Fatalf("nokey = columns %v, row key %v, definition %q", r.GetColumns(), r.GetRowKey(), r.GetDefinition())
		}
		rows, _, err := db.Rows(ctx, engine.RowsParams{Schema: "crtest", Name: "nokey", Limit: 10, Where: "v = 'b'"})
		if err != nil {
			t.Fatal(err)
		}
		if len(rows.GetColumns()) != 1 || len(rows.GetRows()) != 1 || len(rows.GetRows()[0].GetCells()) != 2 {
			t.Fatalf("rows = %v", rows)
		}
		rowid := dbselectv1.RowKey_builder{Cells: rows.GetRows()[0].GetCells()[1:]}.Build()
		if n, err := crCommit("nokey", engine.Changes{Updates: []*dbselectv1.RowUpdate{set(rowid, "v", cell("c"))}}); err != nil || n != 1 {
			t.Fatalf("an update by rowid = %d, %v", n, err)
		}
		if count(t, "nokey", "v = 'c'") != 1 {
			t.Error("the row was not updated")
		}
		if n, err := crCommit("nokey", engine.Changes{Deletes: []*dbselectv1.RowKey{rowid}}); err != nil || n != 1 {
			t.Fatalf("a delete by rowid = %d, %v", n, err)
		}
		if count(t, "nokey", "") != 1 {
			t.Error("the row was not deleted")
		}
	})

	t.Run("a view's definition is its own", func(t *testing.T) {
		for schema, from := range map[string]string{"crtest": "crtest.people", "crtest_other": "crtest.pets"} {
			r, err := db.Relation(ctx, schema, "names")
			if err != nil {
				t.Fatal(err)
			}
			if !strings.HasPrefix(r.GetDefinition(), "CREATE VIEW "+schema+".names") || !strings.Contains(r.GetDefinition(), from) {
				t.Errorf("%s.names = %q", schema, r.GetDefinition())
			}
		}
		r, err := db.Relation(ctx, "crtest", "pets")
		if err != nil {
			t.Fatal(err)
		}
		if len(r.GetConstraints()) != 3 || !slices.Equal(r.GetPrimaryKey(), []string{"id"}) || len(r.GetIndexes()) != 1 {
			t.Errorf("pets = constraints %v, primary key %v, indexes %v", r.GetConstraints(), r.GetPrimaryKey(), r.GetIndexes())
		}
	})

	t.Run("a browse pages in the row key's order", func(t *testing.T) {
		enginetest.KeyOrder(t, enginetest.Ordered{
			DB: db.wrap(), Schema: "crtest", Name: "paged", Table: "crtest.paged",
			Create: "CREATE TABLE crtest.paged (code STRING PRIMARY KEY, n INT8 NOT NULL, kind STRING NOT NULL)",
		})
	})

	t.Run("a browse estimates once statistics are kept", func(t *testing.T) {
		if _, err := db.pool.Exec(ctx, "CREATE STATISTICS people_stats FROM crtest.people"); err != nil {
			t.Fatal(err)
		}
		_, n, err := db.Rows(ctx, engine.RowsParams{Schema: "crtest", Name: "people", Limit: 3, ExactCountThreshold: 10})
		if err != nil {
			t.Fatal(err)
		}
		if n.GetExact() || n.GetValue() != 50 {
			t.Errorf("count = %v", n)
		}
		_, n, err = db.Rows(ctx, engine.RowsParams{Schema: "crtest", Name: "nokey", Limit: 3, ExactCountThreshold: 10})
		if err != nil || !n.GetExact() || n.GetValue() != 1 {
			t.Errorf("a table without statistics: %v, %v", n, err)
		}
		r, err := db.Relation(ctx, "crtest", "people")
		if err != nil || r.GetEstimatedRows() != 50 {
			t.Errorf("people's estimate = %v, %v", r.GetEstimatedRows(), err)
		}
		if r, err := db.Relation(ctx, "crtest", "names"); err != nil || r.GetEstimatedRows() != -1 {
			t.Errorf("a view's estimate = %v, %v", r.GetEstimatedRows(), err)
		}
	})

	t.Run("a commit is whole", func(t *testing.T) {
		n, err := crCommit("people", engine.Changes{
			Inserts: []*dbselectv1.NewRow{dbselectv1.NewRow_builder{Values: []*dbselectv1.CellChange{
				dbselectv1.CellChange_builder{Column: proto.String("id"), Value: cell("51")}.Build(),
				dbselectv1.CellChange_builder{Column: proto.String("name"), Value: cell("it's new")}.Build(),
			}}.Build()},
			Updates: []*dbselectv1.RowUpdate{set(key("49"), "name", cell("renamed"))},
			Deletes: []*dbselectv1.RowKey{key("50")},
		})
		if err != nil || n != 3 {
			t.Fatalf("commit = %d, %v", n, err)
		}
		_, err = crCommit("people", engine.Changes{
			Updates: []*dbselectv1.RowUpdate{set(key("48"), "name", cell("again"))},
			Inserts: []*dbselectv1.NewRow{dbselectv1.NewRow_builder{Values: []*dbselectv1.CellChange{
				dbselectv1.CellChange_builder{Column: proto.String("id"), Value: cell("52")}.Build(),
				dbselectv1.CellChange_builder{Column: proto.String("name"), Value: cell("refused")}.Build(),
				dbselectv1.CellChange_builder{Column: proto.String("mood"), Value: cell("angry")}.Build(),
			}}.Build()},
		})
		if code := describe(err).GetCode(); code != "22P02" {
			t.Fatalf("an invalid enum value: %v", err)
		}
		if count(t, "people", "name = 'again'") != 0 || count(t, "people", "") != 50 {
			t.Error("a refused commit kept a change")
		}
	})

	t.Run("an import keeps all or nothing", func(t *testing.T) {
		rows := func(from, n int, mood string) []*dbselectv1.Row {
			out := make([]*dbselectv1.Row, n)
			for i := range out {
				out[i] = dbselectv1.Row_builder{Cells: []*dbselectv1.Cell{cell(strconv.Itoa(from + i)), cell("imported"), cell(mood)}}.Build()
			}
			return out
		}
		columns := []string{"id", "name", "mood"}
		imp, err := db.BeginImport(ctx, "crtest", "people", columns)
		if err != nil {
			t.Fatal(err)
		}
		if err := imp.Insert(ctx, rows(1000, 1200, "happy")); err != nil {
			t.Fatal(err)
		}
		if err := imp.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		imp, err = db.BeginImport(ctx, "crtest", "people", columns)
		if err != nil {
			t.Fatal(err)
		}
		refused := rows(3000, 600, "happy")
		refused[576].GetCells()[2].SetText("angry")
		var rowErr *engine.RowError
		if err := imp.Insert(ctx, refused); !errors.As(err, &rowErr) || rowErr.Row != 577 {
			t.Fatalf("a refused row: %v", err)
		}
		if got := count(t, "people", "name = 'imported'"); got != 1200 {
			t.Errorf("imported rows = %d", got)
		}
	})

	t.Run("each schema change is applied alone", func(t *testing.T) {
		add := func(column, dataType string) *dbselectv1.TableChange {
			return dbselectv1.TableChange_builder{AddColumn: dbselectv1.ColumnSpec_builder{
				Name: proto.String(column), DataType: proto.String(dataType), Nullable: proto.Bool(true),
			}.Build()}.Build()
		}
		stmts, err := db.PlanAlter(ctx, "crtest", "pets", []*dbselectv1.TableChange{add("age", "INT8"), add("age", "INT8")})
		if err != nil {
			t.Fatal(err)
		}
		applied, err := db.ApplyDDL(ctx, stmts)
		if applied != 1 || describe(err).GetCode() != "42701" {
			t.Fatalf("applied = %d, err = %v", applied, err)
		}
		r, err := db.Relation(ctx, "crtest", "pets")
		if err != nil || len(r.GetColumns()) != 4 {
			t.Fatalf("the first change is kept: %v, %v", r.GetColumns(), err)
		}
	})

	t.Run("a read-only query writes nothing", func(t *testing.T) {
		before := count(t, "nokey", "")
		refused := map[string]string{
			"a write":                   "INSERT INTO crtest.nokey VALUES ('no')",
			"a write inside a read":     "WITH gone AS (DELETE FROM crtest.nokey RETURNING v) SELECT count(*) FROM gone",
			"a table":                   "CREATE TABLE crtest.made (v INT8)",
			"a column":                  "ALTER TABLE crtest.nokey ADD COLUMN w INT8",
			"a sequence":                "SELECT nextval('crtest.ticket_seq')",
			"a cluster setting":         "SET CLUSTER SETTING sql.defaults.distsql = 'off'",
			"a statement of two halves": "SELECT 1; DELETE FROM crtest.nokey",
		}
		for name, sql := range refused {
			t.Run(name, func(t *testing.T) {
				conn, err := db.pool.Acquire(ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer conn.Release()
				var got events
				err = db.runReadOnly(ctx, conn.Conn().PgConn(), 0, &engine.Bound{SQL: sql}, engine.ExecParams{MaxRows: 10}, func(e *dbselectv1.ExecuteQueryResponse) error {
					got = append(got, e)
					return nil
				})
				if !errors.Is(err, engine.ErrStop) || !strings.HasSuffix(got.kinds(), "failed") {
					t.Errorf("err = %v, events = %v", err, got)
				}
				var ddl string
				if err := conn.QueryRow(ctx, "SHOW autocommit_before_ddl").Scan(&ddl); err != nil || ddl != "on" {
					t.Errorf("autocommit_before_ddl after = %q, %v", ddl, err)
				}
			})
		}
		if after := count(t, "nokey", ""); after != before {
			t.Errorf("read-only queries changed nokey from %d rows to %d", before, after)
		}
		if r, err := db.Relation(ctx, "crtest", "nokey"); err != nil || len(r.GetColumns()) != 1 {
			t.Errorf("nokey's columns after = %v, %v", r.GetColumns(), err)
		}
		if got := collect(t, db, ctx, engine.ExecParams{SQL: "SELECT id FROM crtest.people ORDER BY id", MaxRows: 3, ReadOnly: true}); got.kinds() != "started columns rows done finished" {
			t.Errorf("a read: %s", got.kinds())
		}
	})

	t.Run("a read-only session", func(t *testing.T) {
		ro, err := Driver{}.Open(ctx, engine.Params{URL: raw, PoolSize: 1, ReadOnly: true})
		if err != nil {
			t.Fatal(err)
		}
		defer ro.Close()
		for _, sql := range []string{"INSERT INTO crtest.nokey VALUES ('no')", "CREATE TABLE crtest.made (v INT8)", "BEGIN; CREATE TABLE crtest.made (v INT8); COMMIT"} {
			var got events
			if err := engine.Run(ctx, ro, engine.ExecParams{SQL: sql, MaxRows: 1}, func(e *dbselectv1.ExecuteQueryResponse) error {
				got = append(got, e)
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(got.kinds(), "failed") {
				t.Errorf("%s: %s", sql, got.kinds())
			}
		}
	})

	t.Run("a primary key is replaced, not dropped", func(t *testing.T) {
		stmts, err := db.PlanAlter(ctx, "crtest", "pets", []*dbselectv1.TableChange{dbselectv1.TableChange_builder{
			DropConstraint: dbselectv1.DropConstraint_builder{Name: proto.String("pets_pkey"), Kind: dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY.Enum()}.Build(),
		}.Build()})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.ApplyDDL(ctx, stmts); describe(err) == nil {
			t.Fatalf("a primary key was dropped: %v", err)
		}
	})

	t.Run("parameters", func(t *testing.T) {
		enginetest.BindsParameters(t, enginetest.Parameters{
			DB:       db,
			Table:    "crtest.nokey",
			Decimal:  "12345678901234567890.123456789",
			Exponent: "1.5E+3",
			True:     "t",
			Date:     "2026-01-31",
			DateTime: "2026-01-31 14:30:00",
			Zoned:    "2026-01-31 12:30:00.25+00",
			Explains: true,

			AnalyzeRefuses: "EXPLAIN ANALYZE takes no parameters",
			AutoNeedsType:  true,
			Limit:          "SELECT v FROM crtest.nokey LIMIT :n",
		})
	})

	t.Run("a console", func(t *testing.T) {
		enginetest.Console(t, enginetest.Consoles{
			DB:        db.wrap(),
			Schema:    "crtest",
			Name:      "nokey",
			Table:     "crtest.nokey",
			Sleep:     "SELECT pg_sleep(10)",
			Cancelled: dbselectv1.TransactionState_TRANSACTION_STATE_FAILED,
			ReadsWait: true,
			Many:      manyRows,
			Returning: "INSERT INTO crtest.nokey (v) SELECT 'console' FROM generate_series(1, 10) RETURNING v",
		})
	})

	t.Run("explain", func(t *testing.T) {
		got := collect(t, db, ctx, engine.ExecParams{SQL: "SELECT p.name FROM crtest.people p JOIN crtest.pets x ON x.owner_id = p.id", MaxRows: 10, Explain: dbselectv1.ExplainMode_EXPLAIN_MODE_PLAN})
		plan := got[1].GetDone().GetPlan()
		if got.kinds() != "started done finished" || plan.GetRoot().GetOperation() == "" || len(plan.GetRoot().GetChildren()) == 0 {
			t.Fatalf("events = %s, plan = %v", got.kinds(), plan)
		}
		console, err := db.Console(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer console.Close()
		enginetest.Run(t, console, "BEGIN")
		enginetest.Run(t, console, "INSERT INTO crtest.nokey VALUES ('kept')")
		got = collectOn(t, console, engine.ExecParams{SQL: "INSERT INTO crtest.nokey VALUES ('analyzed')", MaxRows: 10, Explain: dbselectv1.ExplainMode_EXPLAIN_MODE_ANALYZE})
		plan = got[1].GetDone().GetPlan()
		if got.kinds() != "started done finished" || plan.GetExecutionMillis() <= 0 || got.finished().GetTransaction() != dbselectv1.TransactionState_TRANSACTION_STATE_OPEN {
			t.Fatalf("events = %s, plan = %v", got.kinds(), plan)
		}
		rows := collectOn(t, console, engine.ExecParams{SQL: "SELECT v FROM crtest.nokey WHERE v IN ('kept', 'analyzed')", MaxRows: 10})
		if got := rows[2].GetRows().GetRows(); len(got) != 1 || got[0].GetCells()[0].GetText() != "kept" {
			t.Errorf("rows in the transaction = %v", got)
		}
		if err := console.(engine.Transactor).Rollback(ctx); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("an analyzed plan's times take in a node's children", func(t *testing.T) {
		got := collect(t, db, ctx, engine.ExecParams{SQL: "SELECT p.name, count(*) FROM crtest.people p JOIN crtest.pets x ON x.owner_id = p.id GROUP BY p.name ORDER BY 2", MaxRows: 10, Explain: dbselectv1.ExplainMode_EXPLAIN_MODE_ANALYZE})
		plan := got[1].GetDone().GetPlan()
		var walk func(n *dbselectv1.PlanNode)
		walk = func(n *dbselectv1.PlanNode) {
			var below float64
			for _, child := range n.GetChildren() {
				below += child.GetActualMillis()
				walk(child)
			}
			if !n.HasActualMillis() || n.GetActualMillis() < below {
				t.Errorf("%s took %v ms and its children %v: %s", n.GetOperation(), n.GetActualMillis(), below, plan.GetRaw())
			}
		}
		walk(plan.GetRoot())
	})

	t.Run("a typed explain is its plan for a caller that draws plans", func(t *testing.T) {
		for name, tc := range map[string]struct {
			sql      string
			plans    bool
			analyzed bool
			kinds    string
		}{
			"EXPLAIN":                   {sql: "EXPLAIN SELECT name FROM crtest.people", plans: true, kinds: "started done finished"},
			"EXPLAIN ANALYZE":           {sql: "EXPLAIN ANALYZE SELECT name FROM crtest.people", plans: true, analyzed: true, kinds: "started done finished"},
			"EXPLAIN ANALYZE (VERBOSE)": {sql: "EXPLAIN ANALYZE (VERBOSE) SELECT name FROM crtest.people", plans: true, analyzed: true, kinds: "started done finished"},
			"another option keeps rows": {sql: "EXPLAIN (OPT) SELECT name FROM crtest.people", plans: true, kinds: "started columns rows done finished"},
			"a caller that draws none":  {sql: "EXPLAIN SELECT name FROM crtest.people", kinds: "started columns rows done finished"},
		} {
			got := collect(t, db, ctx, engine.ExecParams{SQL: tc.sql, MaxRows: 100, Plans: tc.plans})
			if got.kinds() != tc.kinds {
				t.Errorf("%s: events = %s", name, got.kinds())
				continue
			}
			plan := got[1].GetDone().GetPlan()
			if tc.kinds == "started done finished" && (plan.GetRoot().GetOperation() == "" || plan.HasExecutionMillis() != tc.analyzed) {
				t.Errorf("%s: plan = %v", name, plan)
			}
		}
		got := collect(t, db, ctx, engine.ExecParams{SQL: "EXPLAIN ANALYZE (VERBOSE) SELECT name FROM crtest.people", MaxRows: 100, Plans: true})
		var read float64
		var walk func(n *dbselectv1.PlanNode)
		walk = func(n *dbselectv1.PlanNode) {
			read += engine.MeasureOf(n, engine.MeasureRead).GetValue()
			for _, child := range n.GetChildren() {
				walk(child)
			}
		}
		walk(got[1].GetDone().GetPlan().GetRoot())
		if read <= 0 {
			t.Errorf("no node read a byte: %s", got[1].GetDone().GetPlan().GetRaw())
		}
	})

	t.Run("activity, a cancel, and an end", func(t *testing.T) {
		cockroachCancels(t, db, db)
	})

	t.Run("lock waits", func(t *testing.T) {
		enginetest.LockWaits(t, cockroachChain(db, db))
	})

	t.Run("a login that may not read the lock waits lists its sessions without them", func(t *testing.T) {
		const redacted = "crtest_redacted"
		admin := cockroachOpen(t, cockroachAs(t, raw, "dbselect_admin"))
		create := "CREATE USER IF NOT EXISTS " + redacted
		if db.pool.Config().ConnConfig.Password != "" {
			create += " WITH PASSWORD 'dbselect'"
		}
		drop := []string{"DROP TABLE IF EXISTS crtest.unread", "REVOKE SYSTEM VIEWACTIVITYREDACTED FROM " + redacted, "REVOKE USAGE ON SCHEMA crtest FROM " + redacted, "DROP USER " + redacted}
		t.Cleanup(func() { enginetest.Try(t, admin.wrap(), drop...) })
		for _, statement := range []string{
			create, "GRANT SYSTEM VIEWACTIVITYREDACTED TO " + redacted, "GRANT USAGE ON SCHEMA crtest TO " + redacted,
			"CREATE TABLE crtest.unread (id INT8 PRIMARY KEY, n INT8 NOT NULL)", "INSERT INTO crtest.unread VALUES (1, 0)",
			"GRANT SELECT ON TABLE crtest.unread TO " + redacted,
		} {
			if _, err := admin.pool.Exec(ctx, statement); err != nil {
				t.Fatalf("%s: %v", statement, err)
			}
		}
		const update = "UPDATE crtest.unread SET n = n + 1 WHERE id = 1"
		holder, err := admin.pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := holder.Exec(ctx, update); err != nil {
			t.Fatal(err)
		}
		updated := make(chan error, 1)
		go func() {
			_, err := admin.pool.Exec(context.WithoutCancel(ctx), update)
			updated <- err
		}()
		defer func() {
			_ = holder.Rollback(context.WithoutCancel(ctx))
			if err := <-updated; err != nil {
				t.Error(err)
			}
		}()
		blocked := func(login string) (sessions, blocked int) {
			t.Helper()
			on := cockroachOpen(t, cockroachAs(t, raw, login))
			// The lock waits are read only while a statement the login may see has run a while: its own.
			sleeping, wake := context.WithCancel(ctx)
			slept := make(chan struct{})
			go func() {
				defer close(slept)
				_, _ = on.pool.Exec(sleeping, "SELECT pg_sleep(30)")
			}()
			time.Sleep(cockroachWaitsAfter + 500*time.Millisecond)
			activity, err := on.Activity(ctx)
			wake()
			<-slept
			if err != nil {
				t.Fatalf("%s: %v", login, err)
			}
			for _, s := range activity.Backends {
				blocked += len(s.GetBlockedByQueryIds())
			}
			return len(activity.Backends), blocked
		}
		if _, n := blocked("dbselect_admin"); n == 0 {
			t.Fatal("an admin lists no lock wait")
		}
		for _, login := range []string{"dbselect_plain", redacted} {
			if sessions, n := blocked(login); sessions == 0 || n > 0 {
				t.Errorf("%s lists %d sessions and %d holders", login, sessions, n)
			}
		}
	})

	t.Run("a count limit", func(t *testing.T) {
		start := time.Now()
		got := collect(t, db, ctx, engine.ExecParams{SQL: "SELECT generate_series(1, 100000000)", MaxRows: 7, CountLimit: 50})
		if done := got[3].GetDone(); got.kinds() != "started columns rows done finished" || !done.GetRowCountCapped() || done.GetRowCount() != 50 {
			t.Fatalf("events = %s: %v", got.kinds(), got)
		}
		if took := time.Since(start); took > 5*time.Second {
			t.Errorf("took %s", took)
		}
	})

	t.Run("databases and a clone", func(t *testing.T) {
		databases, err := db.Databases(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.ContainsFunc(databases, func(d *dbselectv1.Database) bool { return d.GetName() == "dbselect" && d.GetCurrent() }) {
			t.Fatalf("databases = %v", databases)
		}
		clone, err := db.Clone(ctx, "defaultdb")
		if err != nil {
			t.Fatal(err)
		}
		defer clone.Close()
		if _, ok := clone.(*Cockroach); !ok || clone.Info().Database != "defaultdb" {
			t.Errorf("clone = %T, %+v", clone, clone.Info())
		}
	})
}

// cockroachChain is a lock chain listed and begun on db, whose waiter is on other: another node of its cluster, or
// db again. A schema change waits for the leases of the table's old version, which no lock wait names.
func cockroachChain(db, other *DB) enginetest.Chain {
	return enginetest.Chain{
		DB:     db.wrap(),
		Other:  other.wrap(),
		Make:   []string{"CREATE TABLE crtest.lock_chain (id INT8 PRIMARY KEY, n INT8 NOT NULL)", "INSERT INTO crtest.lock_chain VALUES (1, 0)"},
		Drop:   []string{"DROP TABLE IF EXISTS crtest.lock_chain"},
		Begin:  "BEGIN",
		ID:     "SHOW session_id",
		Update: "UPDATE crtest.lock_chain SET n = n + 1 WHERE id = 1",
	}
}

// cockroachCancels runs a statement on a console of on, finds it in from's activity view on on's node, cancels it
// from there, and ends its session.
func cockroachCancels(t *testing.T, from, on *DB) {
	ctx := t.Context()
	console, err := on.Console(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer console.Close()
	done := make(chan events, 1)
	go func() {
		var out events
		_ = console.Execute(context.Background(), engine.ExecParams{SQL: "SELECT pg_sleep(30)", MaxRows: 1}, func(e *dbselectv1.ExecuteQueryResponse) error {
			out = append(out, e)
			return nil
		})
		done <- out
	}()
	var session string
	for deadline := time.Now().Add(5 * time.Second); session == "" && time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		listed, err := from.Activity(ctx)
		sessions := listed.Backends
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range sessions {
			if strings.Contains(s.GetQuery(), "pg_sleep(30)") && s.GetState() == "active" && s.GetIsSelf() {
				session = s.GetQueryId()
			}
		}
	}
	if session == "" {
		t.Fatal("the statement is not listed")
	}
	var node string
	if err := from.pool.QueryRow(ctx, "SELECT node_id::STRING FROM [SHOW CLUSTER SESSIONS] WHERE session_id = $1", session).Scan(&node); err != nil || node != cockroachNode(t, on) {
		t.Fatalf("the session is on node %q (%v), its console's on %s", node, err, cockroachNode(t, on))
	}
	if err := from.CancelQuery(ctx, engine.Session{QueryID: session}); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-done:
		if !strings.Contains(got.kinds(), "failed") {
			t.Fatalf("the cancelled statement: %s", got.kinds())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the statement ran on")
	}
	if err := from.CancelQuery(ctx, engine.Session{QueryID: session}); !errors.Is(err, errNoStatement) {
		t.Errorf("a cancel of an idle session: %v", err)
	}
	for _, tt := range []struct{ statement, state string }{{"BEGIN", "idle in transaction"}, {"ROLLBACK", "idle"}} {
		enginetest.Run(t, console, tt.statement)
		listed, err := from.Activity(ctx)
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(listed.Backends, func(s *dbselectv1.BackendActivity) bool { return s.GetQueryId() == session })
		if i < 0 || listed.Backends[i].GetState() != tt.state {
			t.Errorf("after %s the session is not listed as %s: %v", tt.statement, tt.state, listed.Backends)
		}
	}
	if err := from.Terminate(ctx, engine.Session{QueryID: session}); err != nil {
		t.Fatal(err)
	}
	collectOn(t, console, engine.ExecParams{SQL: "SELECT 1", MaxRows: 1})
	if !console.Lost() {
		t.Error("the ended session's console is not lost")
	}
}
