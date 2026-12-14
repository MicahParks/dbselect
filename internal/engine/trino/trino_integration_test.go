package trino

import (
	"context"
	"encoding/pem"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
	"github.com/MicahParks/dbselect/internal/kerberos"
)

const (
	env = "DBSELECT_TEST_TRINO_URL"
	// kerberosEnv is the directory `just db` copies the KDC's keytab, ticket cache, and krb5.conf to.
	kerberosEnv = "DBSELECT_TEST_KERBEROS"
	// tlsEnv is the directory `just db` copies the test CA to, which SSL_CERT_DIR names so the suite trusts it.
	tlsEnv = "DBSELECT_TEST_TLS"
	// httpsPort is the compose Trino's HTTPS, which takes Kerberos, as trino/localhost@DBSELECT.TEST, and dbselect's
	// password, on the test CA's certificate for localhost and 127.0.0.1.
	httpsPort = 8099
	principal = "dbselect@DBSELECT.TEST"
	kdc       = "localhost:1088"
)

// schema is the schema of the image's memory catalog the suite's tables are made in.
const schema = "default"

var setup = []string{
	"DROP VIEW IF EXISTS grown",
	"DROP TABLE IF EXISTS people",
	"DROP TABLE IF EXISTS written",
	"DROP TABLE IF EXISTS made",
	"DROP TABLE IF EXISTS altered",
	"DROP TABLE IF EXISTS renamed",
	"DROP TABLE IF EXISTS precise",
	`CREATE TABLE people (
		id integer NOT NULL COMMENT 'the id',
		name varchar(40),
		score decimal(5, 2),
		born date,
		seen timestamp(3) with time zone,
		tags array(varchar),
		attrs map(varchar, integer),
		place row(city varchar, zip integer)
	) COMMENT 'who'`,
	`INSERT INTO people VALUES
		(1, 'Ada', 9.5, DATE '1915-12-10', TIMESTAMP '2024-01-15 10:30:00.123 UTC', ARRAY['math', 'it''s'], MAP(ARRAY['z', 'a'], ARRAY[1, 2]), ROW('London', 1)),
		(2, 'Grace', 8.25, DATE '1906-12-09', NULL, ARRAY[], MAP(), NULL),
		(3, 'alan', 7, DATE '1912-06-23', NULL, ARRAY[], MAP(), NULL),
		(4, 'Linus', 3, DATE '1969-12-28', NULL, ARRAY[], MAP(), NULL),
		(5, 'Margaret', NULL, DATE '1936-08-17', NULL, ARRAY[], MAP(), NULL),
		(6, '100%_done', 0.5, DATE '2001-01-01', NULL, ARRAY[], MAP(), NULL)`,
	"CREATE VIEW grown AS SELECT id, name FROM people WHERE born < DATE '2000-01-01'",
	"CREATE TABLE written (v varchar)",
	"CREATE TABLE precise (id integer, at timestamp(12), clock time(12))",
	"INSERT INTO precise VALUES (1, TIMESTAMP '2024-01-15 10:30:00.123456789012', TIME '10:30:00.123456789012')",
}

func open(t *testing.T) *DB {
	t.Helper()
	return openWith(t, engine.Params{})
}

// openWith opens the test server with p's settings over the suite's own.
func openWith(t *testing.T, p engine.Params) *DB {
	t.Helper()
	p.URL = os.Getenv(env)
	if p.URL == "" {
		t.Skipf("%s is not set", env)
	}
	p.PoolSize, p.ConnectTimeout, p.ApplicationName = 4, 10*time.Second, "dbselect/test"
	db, err := Driver{}.Open(t.Context(), p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	return db.(*DB)
}

func prepared(t *testing.T) *DB {
	t.Helper()
	db := open(t)
	for _, statement := range setup {
		if _, err := db.db.ExecContext(t.Context(), statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	return db
}

type events []*dbselectv1.ExecuteQueryResponse

func (e events) failed() *dbselectv1.QueryError {
	for _, ev := range e {
		if ev.HasFailed() {
			return ev.GetFailed().GetError()
		}
	}
	return nil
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

func (e events) finished() *dbselectv1.QueryDone {
	for _, ev := range e {
		if ev.HasFinished() {
			return ev.GetFinished()
		}
	}
	return nil
}

// cells are the texts of the rows a run sent, NULL as "NULL".
func (e events) cells() [][]string {
	var out [][]string
	for _, ev := range e {
		out = append(out, texts(ev.GetRows().GetRows())...)
	}
	return out
}

func texts(rows []*dbselectv1.Row) [][]string {
	var out [][]string
	for _, r := range rows {
		var row []string
		for _, c := range r.GetCells() {
			if c.GetIsNull() {
				row = append(row, "NULL")
			} else {
				row = append(row, c.GetText())
			}
		}
		out = append(out, row)
	}
	return out
}

// nth is the nth value of every row.
func nth(rows [][]string, n int) []string {
	out := make([]string, len(rows))
	for i, row := range rows {
		out[i] = row[n]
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

func execute(ctx context.Context, console engine.Console, p engine.ExecParams) (events, error) {
	var out events
	err := console.Execute(ctx, p, func(e *dbselectv1.ExecuteQueryResponse) error {
		out = append(out, e)
		return nil
	})
	return out, err
}

func count(t *testing.T, db *DB, table, where string) uint64 {
	t.Helper()
	n, err := db.Count(t.Context(), schema, table, nil, where)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// slow is a statement that runs for many seconds: Trino has no sleep. marker makes its text one test's own.
func slow(marker string) string {
	return "SELECT count(*) FROM tpch.sf100.lineitem WHERE comment LIKE '%" + marker + "%'"
}

// state waits for the newest query of text to reach one of states on the server, and returns its id.
func state(t *testing.T, db *DB, text string, states ...string) string {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	var last string
	for time.Now().Before(deadline) {
		var id string
		err := db.db.QueryRowContext(t.Context(), "SELECT query_id, state FROM system.runtime.queries WHERE query = ? ORDER BY created DESC LIMIT 1", text).Scan(&id, &last)
		if err == nil && slices.Contains(states, last) {
			return id
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("%q is %q, not one of %v", text, last, states)
	return ""
}

func filter(column string, f dbselectv1.ColumnFilter_builder) []*dbselectv1.ColumnFilter {
	f.Column = new(column)
	return []*dbselectv1.ColumnFilter{f.Build()}
}

func TestServer(t *testing.T) {
	db := prepared(t)
	ctx := t.Context()

	t.Run("info names the server", func(t *testing.T) {
		info := db.Info()
		if info.Engine != dbselectv1.Engine_ENGINE_TRINO || info.ServerVersion != "484" || info.Database != "memory" ||
			info.DefaultSchema != schema || info.Username != "dbselect" || info.Host != "localhost" || info.Port != 8098 || info.Privileged || info.ReadOnly {
			t.Errorf("info = %+v", info)
		}
	})

	t.Run("the declaration holds", func(t *testing.T) {
		enginetest.Holds(t, Driver{}, db)
	})

	t.Run("a console holds no transaction", func(t *testing.T) {
		enginetest.Console(t, enginetest.Consoles{
			DB:     db,
			Schema: schema,
			Name:   "written",
			Table:  db.rel(schema, "written"),
			Many:   enginetest.Reads{SQL: "SELECT a.i FROM UNNEST(sequence(1, 500)) AS a (i) CROSS JOIN UNNEST(sequence(1, 400)) AS b (j)", Rows: 200000},
		})
	})

	t.Run("settings", func(t *testing.T) {
		tests := map[string]struct {
			params engine.Params
			want   string
		}{
			"a URL of another database":   {params: engine.Params{URL: "postgres://localhost/dbselect"}, want: "a Trino URL is"},
			"SSL that is neither":         {params: engine.Params{URL: "trino://dbselect@localhost:8098?SSL=maybe"}, want: "SSL is true or false"},
			"no user":                     {params: engine.Params{Host: "localhost", Port: 8098}, want: "needs a user name"},
			"a password without TLS":      {params: engine.Params{Host: "localhost", Port: 8098, Username: "dbselect", Password: "secret"}, want: "over TLS alone"},
			"a URL's password without it": {params: engine.Params{URL: "trino://dbselect:secret@localhost:8098"}, want: "TLS/SSL is required"},
			"a TLS mode Trino lacks":      {params: engine.Params{Host: "localhost", Username: "dbselect", TLSMode: "prefer"}, want: "is not one of"},
			"a catalog the server lacks":  {params: engine.Params{Host: "localhost", Port: 8098, Username: "dbselect", Database: "nowhere"}, want: `no catalog "nowhere"`},
		}
		for name, tt := range tests {
			t.Run(name, func(t *testing.T) {
				tt.params.ConnectTimeout = 10 * time.Second
				opened, err := Driver{}.Open(ctx, tt.params)
				if err == nil {
					opened.Close()
					t.Fatal("it opened")
				}
				if qe := describe(err); qe == nil || !strings.Contains(qe.GetMessage(), tt.want) {
					t.Errorf("err = %v, described as %v", err, qe)
				}
			})
		}
		t.Run("a host alone is missing", func(t *testing.T) {
			if _, err := (Driver{}).Open(ctx, engine.Params{Username: "dbselect"}); !errors.Is(err, engine.ErrNoTarget) {
				t.Errorf("err = %v", err)
			}
		})
		t.Run("a server that is not there is no refusal", func(t *testing.T) {
			_, err := Driver{}.Open(ctx, engine.Params{Host: "localhost", Port: 9, Username: "dbselect", ConnectTimeout: 2 * time.Second})
			if err == nil || describe(err) != nil {
				t.Errorf("err = %v, described as %v", err, describe(err))
			}
		})
	})

	t.Run("the fields open what the URL does", func(t *testing.T) {
		opened, err := Driver{}.Open(ctx, engine.Params{Host: "localhost", Port: 8098, Username: "dbselect", Database: "tpch.tiny", ConnectTimeout: 10 * time.Second})
		if err != nil {
			t.Fatal(err)
		}
		defer opened.Close()
		if info := opened.Info(); info.Database != "tpch" || info.DefaultSchema != "tiny" {
			t.Errorf("info = %+v", info)
		}
		if n, err := opened.Count(ctx, "tiny", "nation", nil, ""); err != nil || n != 25 {
			t.Errorf("nation has %d rows: %v", n, err)
		}
	})

	t.Run("a connection that names no catalog opens the first that is not the server's own", func(t *testing.T) {
		opened, err := Driver{}.Open(ctx, engine.Params{Host: "localhost", Port: 8098, Username: "dbselect", ConnectTimeout: 10 * time.Second})
		if err != nil {
			t.Fatal(err)
		}
		defer opened.Close()
		if info := opened.Info(); info.Database != "hive" || info.DefaultSchema != "" {
			t.Errorf("info = %+v", info)
		}
	})

	t.Run("catalog", func(t *testing.T) {
		schemas, err := db.Catalog(ctx, false)
		if err != nil {
			t.Fatal(err)
		}
		var ours *dbselectv1.Schema
		for _, s := range schemas {
			if s.GetSystem() {
				t.Errorf("system schema %s listed", s.GetName())
			}
			if s.GetName() == schema {
				ours = s
			}
		}
		if ours == nil {
			t.Fatal("no default schema")
		}
		kinds := map[string]dbselectv1.RelationKind{}
		for _, r := range ours.GetRelations() {
			kinds[r.GetName()] = r.GetKind()
			if r.GetName() == "people" && !slices.Equal(r.GetColumns()[:3], []string{"id", "name", "score"}) {
				t.Errorf("people = %v", r)
			}
		}
		if kinds["people"] != dbselectv1.RelationKind_RELATION_KIND_TABLE || kinds["grown"] != dbselectv1.RelationKind_RELATION_KIND_VIEW {
			t.Errorf("kinds = %v", kinds)
		}
		all, err := db.Catalog(ctx, true)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.ContainsFunc(all, func(s *dbselectv1.Schema) bool { return s.GetName() == informationSchema && s.GetSystem() }) {
			t.Error("information_schema is not listed with the system's")
		}
	})

	t.Run("relation", func(t *testing.T) {
		r, err := db.Relation(ctx, schema, "people")
		if err != nil {
			t.Fatal(err)
		}
		if r.GetKind() != dbselectv1.RelationKind_RELATION_KIND_TABLE || r.GetComment() != "who" || r.GetEstimatedRows() != 6 ||
			len(r.GetPrimaryKey()) != 0 || len(r.GetRowKey()) != 0 {
			t.Errorf("relation = %v", r)
		}
		byName := map[string]*dbselectv1.ColumnDetails{}
		for _, c := range r.GetColumns() {
			byName[c.GetName()] = c
		}
		if c := byName["id"]; c.GetNullable() || c.GetComment() != "the id" || c.GetDataType() != "integer" || c.GetOrdinal() != 1 ||
			c.GetCategory() != dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER {
			t.Errorf("id = %v", c)
		}
		if c := byName["name"]; !c.GetNullable() || c.GetDataType() != "varchar(40)" || c.GetCategory() != dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT {
			t.Errorf("name = %v", c)
		}
		if c := byName["seen"]; c.GetDataType() != "timestamp(3) with time zone" || c.GetCategory() != dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME {
			t.Errorf("seen = %v", c)
		}
		if c := byName["place"]; c.GetCategory() != dbselectv1.TypeCategory_TYPE_CATEGORY_JSON {
			t.Errorf("place = %v", c)
		}
		if !strings.HasPrefix(r.GetDefinition(), "CREATE TABLE memory.default.people (") {
			t.Errorf("definition = %q", r.GetDefinition())
		}

		view, err := db.Relation(ctx, schema, "grown")
		if err != nil {
			t.Fatal(err)
		}
		if view.GetKind() != dbselectv1.RelationKind_RELATION_KIND_VIEW || !strings.HasPrefix(view.GetDefinition(), "CREATE VIEW ") || !strings.Contains(view.GetDefinition(), "grown") || len(view.GetColumns()) != 2 {
			t.Errorf("view = %v", view)
		}
		if _, err := db.Relation(ctx, schema, "nowhere"); !errors.Is(err, engine.ErrRelationNotFound) {
			t.Errorf("a relation that is not there: %v", err)
		}
	})

	t.Run("rows", func(t *testing.T) {
		byID := []*dbselectv1.SortKey{dbselectv1.SortKey_builder{Column: new("id")}.Build()}
		result, total, err := db.Rows(ctx, engine.RowsParams{Schema: schema, Name: "people", Limit: 2, Sort: byID, ExactCountThreshold: 1000})
		if err != nil {
			t.Fatal(err)
		}
		want := [][]string{
			{"1", "Ada", "9.50", "1915-12-10", "2024-01-15 10:30:00.123 UTC", `["math","it's"]`, `{"a":2,"z":1}`, `{"city":"London","zip":1}`},
			{"2", "Grace", "8.25", "1906-12-09", "NULL", "[]", "{}", "NULL"},
		}
		if got := texts(result.GetRows()); !slices.EqualFunc(got, want, slices.Equal) {
			t.Errorf("rows = %v", got)
		}
		if total.GetValue() != 6 || !total.GetExact() {
			t.Errorf("total = %v", total)
		}
		if c := result.GetColumns()[2]; c.GetDataType() != "decimal(5,2)" || c.GetCategory() != dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER {
			t.Errorf("score's column = %v", c)
		}
		if c := result.GetColumns()[7]; c.GetDataType() != "row(\"city\" varchar, \"zip\" integer)" || c.GetCategory() != dbselectv1.TypeCategory_TYPE_CATEGORY_JSON {
			t.Errorf("place's column = %v", c)
		}

		page, _, err := db.Rows(ctx, engine.RowsParams{Schema: schema, Name: "people", Limit: 2, Offset: 4, Sort: byID, ExactCountThreshold: 1000})
		if err != nil {
			t.Fatal(err)
		}
		if got := nth(texts(page.GetRows()), 0); !slices.Equal(got, []string{"5", "6"}) {
			t.Errorf("the third page = %v", got)
		}

		// The statistics count a table past the threshold; the memory connector's are exact.
		_, estimated, err := db.Rows(ctx, engine.RowsParams{Schema: schema, Name: "people", Limit: 1, ExactCountThreshold: 3})
		if err != nil {
			t.Fatal(err)
		}
		if estimated.GetValue() != 6 || estimated.GetExact() {
			t.Errorf("an estimate = %v", estimated)
		}
	})

	t.Run("filters cast text to each column's type", func(t *testing.T) {
		tests := map[string]struct {
			filters []*dbselectv1.ColumnFilter
			where   string
			want    []string
		}{
			"contains, whatever the case":  {filters: filter("name", dbselectv1.ColumnFilter_builder{Contains: new("A")}), want: []string{"1", "2", "3", "5"}},
			"contains a pattern's letters": {filters: filter("name", dbselectv1.ColumnFilter_builder{Contains: new("%_")}), want: []string{"6"}},
			"contains, in a number":        {filters: filter("score", dbselectv1.ColumnFilter_builder{Contains: new(".5")}), want: []string{"1", "6"}},
			"equals an integer":            {filters: filter("id", dbselectv1.ColumnFilter_builder{Equals: new("3")}), want: []string{"3"}},
			"equals a decimal":             {filters: filter("score", dbselectv1.ColumnFilter_builder{Equals: new("8.25")}), want: []string{"2"}},
			"equals a timestamp":           {filters: filter("seen", dbselectv1.ColumnFilter_builder{Equals: new("2024-01-15 10:30:00.123 UTC")}), want: []string{"1"}},
			"a number's range": {
				filters: filter("score", dbselectv1.ColumnFilter_builder{NumberRange: dbselectv1.NumberRange_builder{Min: new("7"), Max: new("9")}.Build()}),
				want:    []string{"2", "3"},
			},
			"a date's range": {
				filters: filter("born", dbselectv1.ColumnFilter_builder{DateRange: dbselectv1.DateRange_builder{From: new("1912-06-23"), To: new("1936-08-17")}.Build()}),
				want:    []string{"1", "3", "5"},
			},
			"one of, and NULL": {
				filters: filter("score", dbselectv1.ColumnFilter_builder{In: dbselectv1.ValueSet_builder{Values: []string{"3", "0.5"}, IncludeNull: new(true)}.Build()}),
				want:    []string{"4", "5", "6"},
			},
			"a condition of the customer's": {where: "cardinality(tags) > 0", want: []string{"1"}},
		}
		for name, tt := range tests {
			t.Run(name, func(t *testing.T) {
				byID := []*dbselectv1.SortKey{dbselectv1.SortKey_builder{Column: new("id")}.Build()}
				result, total, err := db.Rows(ctx, engine.RowsParams{Schema: schema, Name: "people", Limit: 10, Sort: byID, Filters: tt.filters, Where: tt.where, ExactCountThreshold: 1000})
				if err != nil {
					t.Fatal(err)
				}
				if got := nth(texts(result.GetRows()), 0); !slices.Equal(got, tt.want) || total.GetValue() != uint64(len(tt.want)) {
					t.Errorf("ids = %v of %v, want %v", got, total, tt.want)
				}
				if n, err := db.Count(ctx, schema, "people", tt.filters, tt.where); err != nil || n != uint64(len(tt.want)) {
					t.Errorf("count = %d: %v", n, err)
				}
			})
		}
		t.Run("a value that is not the column's type is Trino's to refuse", func(t *testing.T) {
			_, _, err := db.Rows(ctx, engine.RowsParams{Schema: schema, Name: "people", Limit: 10, Filters: filter("id", dbselectv1.ColumnFilter_builder{Equals: new("three")})})
			if qe := describe(err); qe == nil || qe.GetCode() != "INVALID_CAST_ARGUMENT" {
				t.Errorf("err = %v, described as %v", err, qe)
			}
		})
	})

	t.Run("a time past the driver's nanoseconds is browsed as Trino's own text", func(t *testing.T) {
		result, _, err := db.Rows(ctx, engine.RowsParams{Schema: schema, Name: "precise", Limit: 1, ExactCountThreshold: 1000})
		if err != nil {
			t.Fatal(err)
		}
		want := []string{"1", "2024-01-15 10:30:00.123456789012", "10:30:00.123456789012"}
		if got := texts(result.GetRows()); len(got) != 1 || !slices.Equal(got[0], want) {
			t.Errorf("rows = %v", got)
		}
		if c := result.GetColumns()[1]; c.GetDataType() != "timestamp(12)" || c.GetCategory() != dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME {
			t.Errorf("the column = %v", c)
		}
	})

	t.Run("distinct values", func(t *testing.T) {
		values, truncated, err := db.DistinctValues(ctx, schema, "people", "tags", 10)
		if err != nil {
			t.Fatal(err)
		}
		if truncated || len(values) != 2 || values[0].GetValue().GetText() != "[]" || values[0].GetCount() != 5 || values[1].GetValue().GetText() != `["math","it's"]` {
			t.Errorf("tags = %v", values)
		}
		values, truncated, err = db.DistinctValues(ctx, schema, "people", "score", 2)
		if err != nil {
			t.Fatal(err)
		}
		if !truncated || len(values) != 2 {
			t.Errorf("score = %v, truncated %v", values, truncated)
		}
	})

	t.Run("every type is written as Trino writes it", func(t *testing.T) {
		tests := map[string]struct {
			sql, typeName, want string
			category            dbselectv1.TypeCategory
		}{
			"boolean":                       {sql: "true", typeName: "boolean", want: "true", category: dbselectv1.TypeCategory_TYPE_CATEGORY_BOOL},
			"tinyint":                       {sql: "TINYINT '-7'", typeName: "tinyint", want: "-7", category: dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER},
			"bigint":                        {sql: "BIGINT '9223372036854775807'", typeName: "bigint", want: "9223372036854775807", category: dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER},
			"real":                          {sql: "REAL '0.1'", typeName: "real", want: "0.1", category: dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER},
			"double":                        {sql: "1e10", typeName: "double", want: "1.0E10", category: dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER},
			"a double that is not a number": {sql: "nan()", typeName: "double", want: "NaN", category: dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER},
			"decimal":                       {sql: "DECIMAL '12.340'", typeName: "decimal(5,3)", want: "12.340", category: dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER},
			"varchar":                       {sql: "CAST('x' AS varchar)", typeName: "varchar", want: "x", category: dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT},
			"varchar of a length":           {sql: "CAST('x' AS varchar(9))", typeName: "varchar(9)", want: "x", category: dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT},
			"char":                          {sql: "CAST('ab' AS char(4))", typeName: "char(4)", want: "ab  ", category: dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT},
			"varbinary":                     {sql: "X'00ff'", typeName: "varbinary", want: `\x00ff`, category: dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY},
			"json":                          {sql: `JSON '{"b": 1, "a": [true, null]}'`, typeName: "json", want: `{"b":1,"a":[true,null]}`, category: dbselectv1.TypeCategory_TYPE_CATEGORY_JSON},
			"date":                          {sql: "DATE '0099-01-02'", typeName: "date", want: "0099-01-02", category: dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME},
			"time":                          {sql: "TIME '01:02:03.4'", typeName: "time(1)", want: "01:02:03.4", category: dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME},
			"time with time zone":           {sql: "TIME '10:30:00.12 +05:30'", typeName: "time(2) with time zone", want: "10:30:00.12+05:30", category: dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME},
			"timestamp":                     {sql: "TIMESTAMP '2024-03-10 02:30:00'", typeName: "timestamp(0)", want: "2024-03-10 02:30:00", category: dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME},
			"timestamp of nanoseconds":      {sql: "TIMESTAMP '2024-01-15 10:30:00.123456789'", typeName: "timestamp(9)", want: "2024-01-15 10:30:00.123456789", category: dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME},
			"timestamp in a region":         {sql: "TIMESTAMP '2024-01-15 10:30:00.123 America/New_York'", typeName: "timestamp(3) with time zone", want: "2024-01-15 10:30:00.123 America/New_York", category: dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME},
			"timestamp at an offset":        {sql: "TIMESTAMP '2024-01-15 10:30:00 +05:30'", typeName: "timestamp(0) with time zone", want: "2024-01-15 10:30:00 +05:30", category: dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME},
			"interval of months":            {sql: "INTERVAL '3' MONTH", typeName: "interval month(1)", want: "0-3", category: dbselectv1.TypeCategory_TYPE_CATEGORY_OTHER},
			"interval of seconds":           {sql: "INTERVAL '2 03:04:05.678' DAY TO SECOND", typeName: "interval day(1) to second(6)", want: "2 03:04:05.678000", category: dbselectv1.TypeCategory_TYPE_CATEGORY_OTHER},
			"uuid":                          {sql: "UUID '12151fd2-7586-11e9-8f9e-2a86e4085a59'", typeName: "uuid", want: "12151fd2-7586-11e9-8f9e-2a86e4085a59", category: dbselectv1.TypeCategory_TYPE_CATEGORY_UUID},
			"ipaddress":                     {sql: "IPADDRESS '10.0.0.1'", typeName: "ipaddress", want: "10.0.0.1", category: dbselectv1.TypeCategory_TYPE_CATEGORY_OTHER},
			"array":                         {sql: "ARRAY[1, NULL, 3]", typeName: "array(integer)", want: "[1,null,3]", category: dbselectv1.TypeCategory_TYPE_CATEGORY_JSON},
			"array of timestamps":           {sql: "ARRAY[TIMESTAMP '2024-01-15 10:30:00.123456']", typeName: "array(timestamp(6))", want: `["2024-01-15 10:30:00.123456"]`, category: dbselectv1.TypeCategory_TYPE_CATEGORY_JSON},
			"map":                           {sql: "MAP(ARRAY['z', 'a'], ARRAY[1.5e0, 2e0])", typeName: "map(varchar(1), double)", want: `{"a":2.0,"z":1.5}`, category: dbselectv1.TypeCategory_TYPE_CATEGORY_JSON},
			"row of names":                  {sql: `CAST(ROW(1, 'x') AS ROW(id integer, "The Name" varchar))`, typeName: `row(id integer, "The Name" varchar)`, want: `{"id":1,"The Name":"x"}`, category: dbselectv1.TypeCategory_TYPE_CATEGORY_JSON},
			"row without":                   {sql: "ROW(1, DATE '2024-01-01', ARRAY[X'0a'])", typeName: "row(integer, date, array(varbinary))", want: `[1,"2024-01-01",["\\x0a"]]`, category: dbselectv1.TypeCategory_TYPE_CATEGORY_JSON},
		}
		for name, tt := range tests {
			t.Run(name, func(t *testing.T) {
				got, err := run(ctx, db, engine.ExecParams{SQL: "SELECT " + tt.sql + " AS v", MaxRows: 10})
				if err != nil || got.failed() != nil {
					t.Fatalf("err = %v, failed = %v", err, got.failed())
				}
				var column *dbselectv1.ResultColumn
				for _, ev := range got {
					if ev.HasColumns() {
						column = ev.GetColumns().GetColumns()[0]
					}
				}
				if cells := got.cells(); len(cells) != 1 || cells[0][0] != tt.want {
					t.Errorf("value = %q, want %q", cells, tt.want)
				}
				if column.GetDataType() != tt.typeName || column.GetCategory() != tt.category {
					t.Errorf("column = %v", column)
				}
			})
		}
		// A type Trino has no text for is its bytes.
		sketch, err := run(ctx, db, engine.ExecParams{SQL: "SELECT approx_set(1)", MaxRows: 10})
		if err != nil || sketch.failed() != nil || !strings.HasPrefix(sketch.cells()[0][0], `\x`) {
			t.Errorf("a sketch: %v, %v, %v", err, sketch.failed(), sketch.cells())
		}
		// Where Trino has text of its own for a type, a cell's is that text.
		for _, sql := range []string{
			"true", "DECIMAL '12.340'", "DATE '0099-01-02'", "TIME '01:02:03.4'", "TIME '10:30:00.12 +05:30'", "TIMESTAMP '2024-03-10 02:30:00'",
			"TIMESTAMP '2024-01-15 10:30:00.123 America/New_York'", "TIMESTAMP '2024-01-15 10:30:00 +05:30'", "TIMESTAMP '2024-01-15 10:30:00 -00:30'",
			"TIMESTAMP '2024-01-15 10:30:00.5 UTC'", "UUID '12151fd2-7586-11e9-8f9e-2a86e4085a59'", "IPADDRESS '10.0.0.1'",
		} {
			got, err := run(ctx, db, engine.ExecParams{SQL: "SELECT " + sql + ", CAST(" + sql + " AS varchar)", MaxRows: 10})
			if err != nil || got.failed() != nil {
				t.Fatalf("%s: err = %v, failed = %v", sql, err, got.failed())
			}
			if cells := got.cells(); len(cells) != 1 || cells[0][0] != cells[0][1] {
				t.Errorf("%s is shown as %q; Trino writes %q", sql, cells[0][0], cells[0][1])
			}
		}
	})

	t.Run("a console keeps its session", func(t *testing.T) {
		console, err := db.Console(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer console.Close()
		if got, err := execute(ctx, console, engine.ExecParams{SQL: "USE tpch.tiny; SET SESSION query_max_run_time = '1h'", MaxRows: 10}); err != nil || got.failed() != nil {
			t.Fatalf("err = %v, failed = %v", err, got.failed())
		}
		got, err := execute(ctx, console, engine.ExecParams{SQL: "SELECT count(*) FROM nation; SELECT current_schema; SHOW SESSION LIKE 'query_max_run_time'", MaxRows: 10})
		if err != nil || got.failed() != nil {
			t.Fatalf("err = %v, failed = %v", err, got.failed())
		}
		if cells := got.cells(); len(cells) != 3 || cells[0][0] != "25" || cells[1][0] != "tiny" || cells[2][1] != "1h" {
			t.Errorf("cells = %v", cells)
		}
		if got.finished().GetTransaction() != dbselectv1.TransactionState_TRANSACTION_STATE_NONE || console.Lost() {
			t.Errorf("finished = %v, lost = %v", got.finished(), console.Lost())
		}
		// Another console, and the pool, are where they were.
		other, err := run(ctx, db, engine.ExecParams{SQL: "SELECT current_catalog, current_schema", MaxRows: 10})
		if err != nil || other.failed() != nil || !slices.Equal(other.cells()[0], []string{"memory", schema}) {
			t.Errorf("another console: %v, %v, %v", err, other.failed(), other.cells())
		}
	})

	t.Run("statements and their tags", func(t *testing.T) {
		got, err := run(ctx, db, engine.ExecParams{SQL: "INSERT INTO written VALUES ('a'), ('b'); CREATE TABLE made (id integer); SELECT v FROM written ORDER BY v; DROP TABLE made", MaxRows: 10})
		if err != nil || got.failed() != nil {
			t.Fatalf("err = %v, failed = %v", err, got.failed())
		}
		done := got.done()
		if len(done) != 4 || done[0].GetCommandTag() != "INSERT 2" || done[0].GetRowsAffected() != 2 || done[1].GetCommandTag() != "CREATE" ||
			done[2].GetCommandTag() != "SELECT 2" || done[3].GetCommandTag() != "DROP" {
			t.Errorf("done = %v", done)
		}
		if cells := got.cells(); !slices.Equal(nth(cells, 0), []string{"a", "b"}) {
			t.Errorf("cells = %v", cells)
		}
		if _, err := db.db.ExecContext(ctx, "TRUNCATE TABLE written"); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("a transaction typed in is Trino's to refuse", func(t *testing.T) {
		got, err := run(ctx, db, engine.ExecParams{SQL: "START TRANSACTION", MaxRows: 10})
		if err != nil {
			t.Fatal(err)
		}
		if qe := got.failed(); qe.GetCode() != "INCOMPATIBLE_CLIENT" {
			t.Errorf("failed = %v", qe)
		}
	})

	t.Run("a refusal is marked where Trino found it", func(t *testing.T) {
		tests := map[string]struct {
			sql, at, code, message string
			explain                dbselectv1.ExplainMode
		}{
			"a missing table":         {sql: "SELECT *\n  FROM nowhere", at: "nowhere", code: "TABLE_NOT_FOUND", message: "Table 'memory.default.nowhere' does not exist"},
			"past text of two bytes":  {sql: "SELECT 'é', nope", at: "nope", code: "COLUMN_NOT_FOUND", message: "Column 'nope' cannot be resolved"},
			"in the second statement": {sql: "SELECT 1;\nSELECT nope", at: "nope", code: "COLUMN_NOT_FOUND", message: "Column 'nope' cannot be resolved"},
			"under EXPLAIN":           {sql: "SELECT *\n  FROM nowhere", at: "nowhere", code: "TABLE_NOT_FOUND", message: "Table 'memory.default.nowhere' does not exist", explain: dbselectv1.ExplainMode_EXPLAIN_MODE_PLAN},
			"under EXPLAIN ANALYZE":   {sql: "SELECT nope", at: "nope", code: "COLUMN_NOT_FOUND", message: "Column 'nope' cannot be resolved", explain: dbselectv1.ExplainMode_EXPLAIN_MODE_ANALYZE},
		}
		for name, tt := range tests {
			t.Run(name, func(t *testing.T) {
				got, err := run(ctx, db, engine.ExecParams{SQL: tt.sql, MaxRows: 10, Explain: tt.explain})
				if err != nil {
					t.Fatal(err)
				}
				qe := got.failed()
				if qe.GetCode() != tt.code || qe.GetMessage() != tt.message {
					t.Errorf("failed = %v", qe)
				}
				// The position is in the failed statement, which the last start event places in the text.
				statement := tt.sql
				for _, ev := range got {
					if ev.HasStarted() {
						statement = string([]rune(tt.sql)[ev.GetStarted().GetOffset():])
					}
				}
				if at := qe.GetPosition(); at == 0 || !strings.HasPrefix(string([]rune(statement)[at-1:]), tt.at) {
					t.Errorf("position %d of %q is not at %q", at, statement, tt.at)
				}
			})
		}
		got, err := run(ctx, db, engine.ExecParams{SQL: "SELECT 1/0", MaxRows: 10})
		if err != nil {
			t.Fatal(err)
		}
		if qe := got.failed(); qe.GetCode() != "DIVISION_BY_ZERO" || qe.GetPosition() != 0 {
			t.Errorf("a refusal with no place: %v", qe)
		}
	})

	t.Run("a read-only query", func(t *testing.T) {
		tests := map[string]struct{ sql, code string }{
			"a write":                          {sql: "INSERT INTO written VALUES ('no')", code: "READ_ONLY_VIOLATION"},
			"a table made":                     {sql: "CREATE TABLE made (id integer)", code: "READ_ONLY_VIOLATION"},
			"a table made of a read":           {sql: "CREATE TABLE made AS SELECT * FROM people", code: "READ_ONLY_VIOLATION"},
			"a table dropped":                  {sql: "DROP TABLE people", code: "READ_ONLY_VIOLATION"},
			"a table changed":                  {sql: "ALTER TABLE people ADD COLUMN x integer", code: "READ_ONLY_VIOLATION"},
			"a table emptied":                  {sql: "TRUNCATE TABLE people", code: "READ_ONLY_VIOLATION"},
			"a comment":                        {sql: "COMMENT ON TABLE people IS 'no'", code: "READ_ONLY_VIOLATION"},
			"a view":                           {sql: "CREATE VIEW made AS SELECT 1 AS one", code: "READ_ONLY_VIOLATION"},
			"a schema":                         {sql: "CREATE SCHEMA memory.made", code: "READ_ONLY_VIOLATION"},
			"a function":                       {sql: "CREATE FUNCTION memory.default.made() RETURNS bigint RETURN 1", code: "READ_ONLY_VIOLATION"},
			"a grant":                          {sql: "GRANT SELECT ON people TO USER someone", code: "READ_ONLY_VIOLATION"},
			"a write under EXPLAIN ANALYZE":    {sql: "EXPLAIN ANALYZE INSERT INTO written VALUES ('no')", code: "READ_ONLY_VIOLATION"},
			"a write prepared and run at once": {sql: "EXECUTE IMMEDIATE 'INSERT INTO written VALUES (''no'')'", code: "READ_ONLY_VIOLATION"},
			"a procedure":                      {sql: "CALL system.runtime.kill_query(query_id => 'none', message => 'no')", code: "NOT_SUPPORTED"},
			"a transaction that may write":     {sql: "START TRANSACTION READ WRITE", code: "NOT_SUPPORTED"},
		}
		for name, tt := range tests {
			t.Run(name, func(t *testing.T) {
				got, err := run(ctx, db, engine.ExecParams{SQL: tt.sql, MaxRows: 10, ReadOnly: true})
				if err != nil {
					t.Fatal(err)
				}
				if qe := got.failed(); qe.GetCode() != tt.code {
					t.Errorf("failed = %v, want %s", qe, tt.code)
				}
			})
		}
		t.Run("a read runs", func(t *testing.T) {
			got, err := run(ctx, db, engine.ExecParams{SQL: "SELECT count(*) FROM people", MaxRows: 10, ReadOnly: true})
			if err != nil || got.failed() != nil || got.cells()[0][0] != "6" {
				t.Errorf("err = %v, failed = %v, cells = %v", err, got.failed(), got.cells())
			}
		})
		t.Run("ending the transaction writes nothing", func(t *testing.T) {
			for _, end := range []string{"COMMIT", "ROLLBACK"} {
				if got, err := run(ctx, db, engine.ExecParams{SQL: end, MaxRows: 10, ReadOnly: true}); err != nil || got.failed() != nil {
					t.Errorf("%s: err = %v, failed = %v", end, err, got.failed())
				}
			}
		})
		t.Run("more than one statement is refused", func(t *testing.T) {
			if _, err := run(ctx, db, engine.ExecParams{SQL: "COMMIT; INSERT INTO written VALUES ('no')", MaxRows: 10, ReadOnly: true}); !errors.Is(err, engine.ErrManyStatements) {
				t.Errorf("err = %v", err)
			}
		})
		t.Run("a console writes again after one", func(t *testing.T) {
			console, err := db.Console(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer console.Close()
			if got, err := execute(ctx, console, engine.ExecParams{SQL: "INSERT INTO written VALUES ('no')", MaxRows: 10, ReadOnly: true}); err != nil || got.failed().GetCode() != "READ_ONLY_VIOLATION" {
				t.Fatalf("err = %v, failed = %v", err, got.failed())
			}
			if got, err := execute(ctx, console, engine.ExecParams{SQL: "INSERT INTO written VALUES ('yes')", MaxRows: 10}); err != nil || got.failed() != nil {
				t.Fatalf("err = %v, failed = %v", err, got.failed())
			}
		})
		if n, m := count(t, db, "written", "v = 'no'"), count(t, db, "written", "v = 'yes'"); n != 0 || m != 1 {
			t.Errorf("%d rows a read-only query wrote, %d written after", n, m)
		}
		if n := count(t, db, "people", ""); n != 6 {
			t.Errorf("people has %d rows", n)
		}
		if _, err := db.db.ExecContext(ctx, "TRUNCATE TABLE written"); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("a read-only session", func(t *testing.T) {
		readOnly := openWith(t, engine.Params{ReadOnly: true})
		if !readOnly.Info().ReadOnly {
			t.Error("the session does not say it is read-only")
		}
		console, err := readOnly.Console(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer console.Close()
		got, err := execute(ctx, console, engine.ExecParams{SQL: "SELECT count(*) FROM people; INSERT INTO written VALUES ('no'); SELECT 2", MaxRows: 10})
		if err != nil {
			t.Fatal(err)
		}
		if qe := got.failed(); qe.GetCode() != "READ_ONLY_VIOLATION" || len(got.done()) != 1 || got.cells()[0][0] != "6" {
			t.Errorf("failed = %v, done = %v", qe, got.done())
		}
		// Ending the statement's transaction leaves the next statement in one of its own.
		got, err = execute(ctx, console, engine.ExecParams{SQL: "COMMIT; CREATE TABLE made (id integer)", MaxRows: 10})
		if err != nil || got.failed().GetCode() != "READ_ONLY_VIOLATION" || len(got.done()) != 1 {
			t.Errorf("err = %v, failed = %v, done = %v", err, got.failed(), got.done())
		}
		// The session's state is the console's still.
		if got, err := execute(ctx, console, engine.ExecParams{SQL: "USE tpch.tiny", MaxRows: 10}); err != nil || got.failed() != nil {
			t.Fatalf("err = %v, failed = %v", err, got.failed())
		}
		got, err = execute(ctx, console, engine.ExecParams{SQL: "SELECT count(*) FROM region", MaxRows: 10, Explain: dbselectv1.ExplainMode_EXPLAIN_MODE_ANALYZE})
		if err != nil || got.failed() != nil || len(got.done()) != 1 || got.done()[0].GetPlan().GetRoot() == nil {
			t.Errorf("EXPLAIN ANALYZE in a read-only session: %v, %v", err, got.failed())
		}
		stmts, err := readOnly.PlanCreate(schema, "made", dbselectv1.TableSpec_builder{
			Columns: []*dbselectv1.ColumnSpec{dbselectv1.ColumnSpec_builder{Name: new("id"), DataType: new("integer"), Nullable: new(true)}.Build()},
		}.Build())
		if err != nil {
			t.Fatal(err)
		}
		if applied, err := readOnly.ApplyDDL(ctx, stmts); applied != 0 || describe(err).GetCode() != "READ_ONLY_VIOLATION" {
			t.Errorf("a table made on a read-only session: %d applied, %v", applied, err)
		}
		if n := count(t, db, "written", ""); n != 0 {
			t.Errorf("a read-only session wrote %d rows", n)
		}
		if _, err := db.Relation(ctx, schema, "made"); !errors.Is(err, engine.ErrRelationNotFound) {
			t.Errorf("a read-only session made a table: %v", err)
		}
	})

	t.Run("explain", func(t *testing.T) {
		join := "SELECT n.name, count(*) FROM tpch.tiny.nation n JOIN tpch.tiny.customer c ON c.nationkey = n.nationkey WHERE n.regionkey = 1 GROUP BY n.name"
		got, err := run(ctx, db, engine.ExecParams{SQL: join, MaxRows: 10, Explain: dbselectv1.ExplainMode_EXPLAIN_MODE_PLAN})
		if err != nil || got.failed() != nil {
			t.Fatalf("err = %v, failed = %v", err, got.failed())
		}
		done := got.done()
		if len(done) != 1 || done[0].GetCommandTag() != "EXPLAIN" || len(got.cells()) != 0 {
			t.Fatalf("done = %v", done)
		}
		plan := done[0].GetPlan()
		scan := find(plan.GetRoot(), "ScanFilterProject", "tpch:tiny:nation")
		if plan.GetRoot().GetOperation() != "Output" || scan == nil || scan.GetEstimatedRows() != 5 || find(plan.GetRoot(), "InnerJoin", "") == nil {
			t.Errorf("plan = %v", operators(plan.GetRoot(), 0))
		}

		got, err = run(ctx, db, engine.ExecParams{SQL: join, MaxRows: 10, Explain: dbselectv1.ExplainMode_EXPLAIN_MODE_ANALYZE})
		if err != nil || got.failed() != nil {
			t.Fatalf("err = %v, failed = %v", err, got.failed())
		}
		analyzed := got.done()[0].GetPlan()
		scan = find(analyzed.GetRoot(), "ScanFilterProject", "tpch:tiny:nation")
		if scan == nil || scan.GetActualRows() != 5 || scan.GetLoops() != 1 || analyzed.GetExecutionMillis() <= 0 || !strings.HasPrefix(analyzed.GetRaw(), "Trino version: 484") {
			t.Errorf("analyzed = %v, scan = %v", operators(analyzed.GetRoot(), 0), scan)
		}

		t.Run("ANALYZE runs a read alone", func(t *testing.T) {
			got, err := run(ctx, db, engine.ExecParams{SQL: "INSERT INTO written VALUES ('analyzed')", MaxRows: 10, Explain: dbselectv1.ExplainMode_EXPLAIN_MODE_ANALYZE})
			if err != nil {
				t.Fatal(err)
			}
			if qe := got.failed(); qe.GetCode() != "READ_ONLY_VIOLATION" || count(t, db, "written", "") != 0 {
				t.Errorf("failed = %v", qe)
			}
			// The console writes again after it.
			if got, err := run(ctx, db, engine.ExecParams{SQL: "INSERT INTO written VALUES ('after'); TRUNCATE TABLE written", MaxRows: 10}); err != nil || got.failed() != nil {
				t.Errorf("err = %v, failed = %v", err, got.failed())
			}
		})
	})

	t.Run("activity and a query cancelled", func(t *testing.T) {
		statement := slow("an activity")
		console, err := db.Console(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer console.Close()
		result := make(chan events, 1)
		go func() {
			got, _ := execute(ctx, console, engine.ExecParams{SQL: statement, MaxRows: 10})
			result <- got
		}()
		id := state(t, db, statement, "RUNNING")
		read, err := db.Activity(ctx)
		activities := read.Backends
		if err != nil {
			t.Fatal(err)
		}
		var listed *dbselectv1.BackendActivity
		for _, a := range activities {
			if strings.Contains(a.GetQuery(), "system.runtime.queries") {
				t.Errorf("the listing lists itself: %v", a)
			}
			if a.GetQueryId() == id {
				listed = a
			}
		}
		if listed == nil || listed.GetState() != "active" || !listed.GetIsSelf() || !listed.GetClient() || listed.GetUsername() != "dbselect" ||
			listed.GetApplicationName() != "dbselect/test" || listed.GetQuery() != statement || listed.GetQueryStartTime().AsTime().After(time.Now()) {
			t.Fatalf("listed = %v", listed)
		}
		if err := db.CancelQuery(ctx, engine.Session{QueryID: id}); err != nil {
			t.Fatal(err)
		}
		select {
		case got := <-result:
			if qe := got.failed(); qe.GetCode() != "ADMINISTRATIVELY_KILLED" {
				t.Errorf("the cancelled statement: %v", qe)
			}
		case <-time.After(15 * time.Second):
			t.Fatal("the cancel did not stop the statement")
		}
		// The console runs the next statement.
		if got, err := execute(ctx, console, engine.ExecParams{SQL: "SELECT 1", MaxRows: 10}); err != nil || got.failed() != nil || console.Lost() {
			t.Errorf("after the cancel: %v, %v", err, got.failed())
		}
		for name, session := range map[string]engine.Session{"a query that has ended": {QueryID: id}, "a query that never was": {QueryID: "20200101_000000_00000_aaaaa"}} {
			if err := db.CancelQuery(ctx, session); !errors.Is(err, errNotRunning) || describe(err) == nil {
				t.Errorf("%s: %v", name, err)
			}
		}
		if err := db.CancelQuery(ctx, engine.Session{PID: 7}); err == nil {
			t.Error("a cancel without a query's id was taken")
		}
	})

	t.Run("a statement cancelled stops on the server and keeps the console", func(t *testing.T) {
		statement := slow("a cancel")
		console, err := db.Console(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer console.Close()
		if got, err := execute(ctx, console, engine.ExecParams{SQL: "USE tpch.tiny", MaxRows: 10}); err != nil || got.failed() != nil {
			t.Fatal(err, got.failed())
		}
		result := make(chan events, 1)
		go func() {
			got, _ := execute(ctx, console, engine.ExecParams{QueryID: "cancelled", SQL: statement, MaxRows: 10})
			result <- got
		}()
		state(t, db, statement, "RUNNING")
		if !db.Cancel("cancelled") {
			t.Fatal("no such query to cancel")
		}
		select {
		case got := <-result:
			if !got.finished().GetCancelled() || got.failed().GetMessage() != "the statement was cancelled" {
				t.Errorf("finished = %v, failed = %v", got.finished(), got.failed())
			}
		case <-time.After(15 * time.Second):
			t.Fatal("the cancel did not stop the statement")
		}
		state(t, db, statement, "FAILED")
		// The session the console held is there for its next statement.
		got, err := execute(ctx, console, engine.ExecParams{SQL: "SELECT count(*) FROM region", MaxRows: 10})
		if err != nil || got.failed() != nil || got.cells()[0][0] != "5" || console.Lost() {
			t.Errorf("after the cancel: %v, %v", err, got.failed())
		}
		if db.Cancel("cancelled") {
			t.Error("a query that has ended was cancelled")
		}
	})

	t.Run("a statement is stopped on the server when its context ends", func(t *testing.T) {
		statement := slow("a deadline")
		short, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		got, err := run(short, db, engine.ExecParams{SQL: statement, MaxRows: 10})
		if err != nil {
			t.Fatal(err)
		}
		if got.failed() == nil {
			t.Fatal("the statement outran its deadline")
		}
		state(t, db, statement, "FAILED")
	})

	t.Run("a count limit stops the statement", func(t *testing.T) {
		statement := "SELECT orderkey FROM tpch.sf100.lineitem WHERE comment <> 'a count limit'"
		got, err := run(ctx, db, engine.ExecParams{SQL: statement, MaxRows: 10, CountLimit: 50})
		if err != nil || got.failed() != nil {
			t.Fatalf("err = %v, failed = %v", err, got.failed())
		}
		done := got.done()
		if len(done) != 1 || !done[0].GetRowCountCapped() || done[0].GetRowCount() != 50 || !done[0].GetTruncated() || len(got.cells()) != 10 {
			t.Errorf("done = %v, %d rows", done, len(got.cells()))
		}
		state(t, db, statement, "FAILED")

		under, err := run(ctx, db, engine.ExecParams{SQL: "SELECT * FROM tpch.tiny.region", MaxRows: 10, CountLimit: 50})
		if err != nil || under.failed() != nil || under.done()[0].GetRowCountCapped() || under.done()[0].GetRowCount() != 5 {
			t.Errorf("under the limit: %v, %v, %v", err, under.failed(), under.done())
		}
	})

	t.Run("schema changes", func(t *testing.T) {
		spec := func(primaryKey ...string) *dbselectv1.TableSpec {
			return dbselectv1.TableSpec_builder{
				Columns: []*dbselectv1.ColumnSpec{
					dbselectv1.ColumnSpec_builder{Name: new("id"), DataType: new("integer")}.Build(),
					dbselectv1.ColumnSpec_builder{Name: new("the name"), DataType: new("varchar(20)"), Nullable: new(true), DefaultValue: new("'none'")}.Build(),
				},
				PrimaryKey: primaryKey,
			}.Build()
		}
		if _, err := db.PlanCreate(schema, "altered", spec("id")); !errors.Is(err, engine.ErrUnsupported) {
			t.Errorf("a primary key: %v", err)
		}
		stmts, err := db.PlanCreate(schema, "altered", spec())
		if err != nil {
			t.Fatal(err)
		}
		want := "CREATE TABLE \"memory\".\"default\".\"altered\" (\n  \"id\" integer NOT NULL,\n  \"the name\" varchar(20) DEFAULT 'none'\n);"
		if len(stmts) != 1 || stmts[0].Display != want {
			t.Errorf("planned = %v", engine.Displays(stmts))
		}
		if applied, err := db.ApplyDDL(ctx, stmts); err != nil || applied != 1 {
			t.Fatalf("%d applied: %v", applied, err)
		}

		alter := func(changes ...*dbselectv1.TableChange) (int, error) {
			stmts, err := db.PlanAlter(ctx, schema, "altered", changes)
			if err != nil {
				return 0, err
			}
			return db.ApplyDDL(ctx, stmts)
		}
		applied, err := alter(
			dbselectv1.TableChange_builder{AddColumn: dbselectv1.ColumnSpec_builder{Name: new("added"), DataType: new("double"), Nullable: new(true)}.Build()}.Build(),
			dbselectv1.TableChange_builder{RenameColumn: dbselectv1.RenameColumn_builder{Name: new("added"), NewName: new("amount")}.Build()}.Build(),
			dbselectv1.TableChange_builder{AlterColumn: dbselectv1.AlterColumn_builder{Name: new("id"), Nullable: new(true)}.Build()}.Build(),
			dbselectv1.TableChange_builder{AlterColumn: dbselectv1.AlterColumn_builder{Name: new("amount"), DefaultValue: new("1.5")}.Build()}.Build(),
			dbselectv1.TableChange_builder{AlterColumn: dbselectv1.AlterColumn_builder{Name: new("amount"), DefaultValue: new("")}.Build()}.Build(),
		)
		if err != nil || applied != 5 {
			t.Fatalf("%d applied: %v", applied, err)
		}
		r, err := db.Relation(ctx, schema, "altered")
		if err != nil {
			t.Fatal(err)
		}
		var columns []string
		for _, c := range r.GetColumns() {
			columns = append(columns, c.GetName()+" "+c.GetDataType())
			if c.GetName() == "id" && !c.GetNullable() {
				t.Error("id still refuses NULL")
			}
		}
		if !slices.Equal(columns, []string{"id integer", "the name varchar(20)", "amount double"}) {
			t.Errorf("columns = %v", columns)
		}

		// The memory connector changes no column's type and drops none: what ran before the refusal stays.
		applied, err = alter(
			dbselectv1.TableChange_builder{AddColumn: dbselectv1.ColumnSpec_builder{Name: new("kept"), DataType: new("integer"), Nullable: new(true)}.Build()}.Build(),
			dbselectv1.TableChange_builder{AlterColumn: dbselectv1.AlterColumn_builder{Name: new("amount"), DataType: new("varchar")}.Build()}.Build(),
			dbselectv1.TableChange_builder{DropColumn: new("kept")}.Build(),
		)
		if applied != 1 || describe(err).GetCode() != "NOT_SUPPORTED" {
			t.Errorf("%d applied: %v", applied, err)
		}

		unsupported := map[string]*dbselectv1.TableChange{
			"adding NOT NULL":   dbselectv1.TableChange_builder{AlterColumn: dbselectv1.AlterColumn_builder{Name: new("id"), Nullable: new(false)}.Build()}.Build(),
			"dropping an index": dbselectv1.TableChange_builder{DropIndex: new("an_index")}.Build(),
			"adding an index":   dbselectv1.TableChange_builder{AddIndex: dbselectv1.IndexSpec_builder{Columns: []string{"id"}}.Build()}.Build(),
			"adding a key": dbselectv1.TableChange_builder{AddConstraint: dbselectv1.ConstraintSpec_builder{
				Kind: dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE.Enum(), Columns: []string{"id"},
			}.Build()}.Build(),
		}
		for name, change := range unsupported {
			if _, err := alter(change); !errors.Is(err, engine.ErrUnsupported) {
				t.Errorf("%s: %v", name, err)
			}
		}

		if applied, err := alter(dbselectv1.TableChange_builder{RenameTable: new("renamed")}.Build()); err != nil || applied != 1 {
			t.Fatalf("rename: %d applied: %v", applied, err)
		}
		if _, err := db.Relation(ctx, schema, "renamed"); err != nil {
			t.Fatal(err)
		}
		drop, err := db.PlanDrop(schema, "renamed")
		if err != nil {
			t.Fatal(err)
		}
		if applied, err := db.ApplyDDL(ctx, drop); err != nil || applied != 1 {
			t.Fatalf("drop: %d applied: %v", applied, err)
		}
		if _, err := db.Relation(ctx, schema, "renamed"); !errors.Is(err, engine.ErrRelationNotFound) {
			t.Errorf("the dropped table: %v", err)
		}
	})

	t.Run("the server's catalogs, and another opened", func(t *testing.T) {
		databases, err := db.Databases(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, d := range databases {
			names = append(names, d.GetName())
			if d.GetCurrent() != (d.GetName() == "memory") || !d.GetAllowConnections() {
				t.Errorf("database = %v", d)
			}
		}
		if !slices.Equal(names, []string{"hive", "jmx", "memory", "system", "tpcds", "tpch"}) {
			t.Errorf("catalogs = %v", names)
		}
		clone, err := db.Clone(ctx, "tpch")
		if err != nil {
			t.Fatal(err)
		}
		defer clone.Close()
		if info := clone.Info(); info.Database != "tpch" || info.DefaultSchema != "" {
			t.Errorf("the clone's info = %+v", info)
		}
		result, total, err := clone.Rows(ctx, engine.RowsParams{Schema: "tiny", Name: "region", Limit: 10, ExactCountThreshold: 1000})
		if err != nil || len(result.GetRows()) != 5 || total.GetValue() != 5 {
			t.Errorf("the clone's rows: %v, %v", err, total)
		}
		if _, err := db.Clone(ctx, "nowhere"); describe(err) == nil {
			t.Errorf("a catalog that is not there: %v", err)
		}
	})
}

func TestKerberos(t *testing.T) {
	dir := os.Getenv(kerberosEnv)
	if dir == "" || os.Getenv(env) == "" {
		t.Skipf("%s or %s is not set", env, kerberosEnv)
	}
	if _, err := os.Stat(filepath.Join(dir, "dbselect.ccache")); err != nil {
		t.Skipf("no ticket cache: just db copies one to %s", dir)
	}
	signIn := func(k kerberos.Params, password string) engine.Params {
		return engine.Params{Host: "localhost", Port: httpsPort, Database: "memory", TLSMode: "require", Password: password,
			Kerberos: &k, PoolSize: 4, ConnectTimeout: 10 * time.Second}
	}
	tests := map[string]struct {
		params   kerberos.Params
		password string
		cache    bool
	}{
		"a password":       {params: kerberos.Params{Principal: principal, KDC: kdc, Credentials: kerberos.Password}, password: "dbselect"},
		"a keytab":         {params: kerberos.Params{Principal: "dbselect", Realm: "DBSELECT.TEST", KDC: kdc, Credentials: kerberos.Keytab, Keytab: filepath.Join(dir, "dbselect.keytab")}},
		"kinit's ticket":   {params: kerberos.Params{Realm: "DBSELECT.TEST", KDC: kdc, Credentials: kerberos.TicketCache}, cache: true},
		"a ticket by name": {params: kerberos.Params{Principal: principal, KDC: kdc, Credentials: kerberos.TicketCache}, cache: true},
		"the server's principal named, with its realm": {params: kerberos.Params{Principal: principal, KDC: kdc, Credentials: kerberos.Password,
			ServicePrincipal: "trino/localhost@DBSELECT.TEST"}, password: "dbselect"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if tt.cache {
				t.Setenv("KRB5CCNAME", "FILE:"+filepath.Join(dir, "dbselect.ccache"))
			}
			opened, err := Driver{}.Open(t.Context(), signIn(tt.params, tt.password))
			if err != nil {
				t.Fatal(err)
			}
			db := opened.(*DB)
			defer db.Close()
			if info := db.Info(); info.Username != principal || info.Database != "memory" {
				t.Errorf("info = %+v", info)
			}
			// Each request is signed: the pool's statements at once.
			done := make(chan error, 3)
			for range 3 {
				go func() {
					var user string
					done <- db.db.QueryRowContext(t.Context(), "SELECT current_user").Scan(&user)
				}()
			}
			for range 3 {
				if err := <-done; err != nil {
					t.Error(err)
				}
			}
		})
	}

	t.Run("a wrong password is Kerberos's refusal", func(t *testing.T) {
		_, err := Driver{}.Open(t.Context(), signIn(kerberos.Params{Principal: principal, KDC: kdc, Credentials: kerberos.Password}, "wrong"))
		if qe := describe(err); qe == nil || !strings.HasPrefix(qe.GetMessage(), "kerberos: dbselect@DBSELECT.TEST could not log in") {
			t.Errorf("err = %v, described as %v", err, qe)
		}
	})

	t.Run("a server's principal the realm does not know", func(t *testing.T) {
		_, err := Driver{}.Open(t.Context(), signIn(kerberos.Params{Principal: principal, KDC: kdc, Credentials: kerberos.Password,
			ServicePrincipal: "trino/elsewhere"}, "dbselect"))
		if qe := describe(err); qe == nil || !strings.Contains(qe.GetMessage(), "trino/elsewhere") {
			t.Errorf("err = %v, described as %v", err, qe)
		}
	})

	t.Run("HTTP is refused", func(t *testing.T) {
		p := signIn(kerberos.Params{Principal: principal, KDC: kdc, Credentials: kerberos.Password}, "dbselect")
		p.TLSMode = "disable"
		_, err := Driver{}.Open(t.Context(), p)
		if qe := describe(err); qe == nil || !strings.Contains(qe.GetMessage(), "Trino takes Kerberos over TLS alone") {
			t.Errorf("err = %v, described as %v", err, qe)
		}
	})
}

// signedIn opens p and reports the user its pool's statements run as.
func signedIn(t *testing.T, dr Driver, p engine.Params) string {
	t.Helper()
	opened, err := dr.Open(t.Context(), p)
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Close()
	var current string
	if err := opened.(*DB).db.QueryRowContext(t.Context(), "SELECT current_user").Scan(&current); err != nil {
		t.Fatal(err)
	}
	return current
}

// tlsFile is a file `just db` copies to the test CA's directory, skipping the test where it has not.
func tlsFile(t *testing.T, name string) string {
	t.Helper()
	dir := os.Getenv(tlsEnv)
	if dir == "" || os.Getenv(env) == "" {
		t.Skipf("%s or %s is not set", env, tlsEnv)
	}
	path := filepath.Join(dir, name)
	if _, err := os.Stat(path); err != nil {
		t.Skipf("no %s: just db copies it to %s", name, dir)
	}
	return path
}

// TestJWT signs in to the compose Trino's HTTPS by the JWT its key signs for dbselect, with the token's subject as
// the user or another named.
func TestJWT(t *testing.T) {
	raw, err := os.ReadFile(tlsFile(t, "trino.jwt"))
	if err != nil {
		t.Fatal(err)
	}
	token := strings.TrimSpace(string(raw))
	jwt := func(token, user, mode string) engine.Params {
		return engine.Params{Host: "localhost", Port: httpsPort, Database: "memory", Username: user, Password: token,
			JWT: true, TLSMode: mode, PoolSize: 4, ConnectTimeout: 10 * time.Second}
	}

	for name, user := range map[string]string{"the token's subject": "", "the token's subject named": "dbselect"} {
		t.Run(name, func(t *testing.T) {
			if current := signedIn(t, Driver{}, jwt(token, user, "verify")); current != "dbselect" {
				t.Errorf("current_user = %q", current)
			}
		})
	}

	refused := map[string]struct {
		params engine.Params
		want   string
	}{
		"a token its key did not sign": {params: jwt(token[:strings.LastIndex(token, ".")+1]+"AAAA", "", "verify"), want: "the server refused the sign-in"},
		// The image's access control lets no principal act as another user.
		"another user named": {params: jwt(token, "reader", "verify"), want: "User dbselect cannot impersonate user reader"},
		"no token":           {params: jwt("", "", "verify"), want: "a JWT sign-in needs the token"},
		"HTTP":               {params: jwt(token, "", "disable"), want: "Trino takes a JWT over TLS alone"},
		"beside Kerberos": {params: func() engine.Params {
			p := jwt(token, "", "verify")
			p.Kerberos = &kerberos.Params{Credentials: kerberos.TicketCache}
			return p
		}(), want: "a JWT and Kerberos cannot both sign in"},
	}
	for name, tt := range refused {
		t.Run(name+" is refused", func(t *testing.T) {
			_, err := Driver{}.Open(t.Context(), tt.params)
			if qe := describe(err); qe == nil || !strings.Contains(qe.GetMessage(), tt.want) {
				t.Errorf("err = %v, described as %v", err, qe)
			}
		})
	}
}

// TestClientCertificate signs in to the compose Trino's HTTPS by the certificate its client CA signs for dbselect,
// which it maps to dbselect by its CN, alone and beside a password, and refuses a pair that does not load.
func TestClientCertificate(t *testing.T) {
	cert, key := tlsFile(t, "client.pem"), tlsFile(t, "client.key")
	certified := func(c engine.ClientCertificate, user, password, mode string) engine.Params {
		return engine.Params{Host: "localhost", Port: httpsPort, Database: "memory", Username: user, Password: password,
			ClientCertificate: &c, TLSMode: mode, PoolSize: 4, ConnectTimeout: 10 * time.Second}
	}
	pair := engine.ClientCertificate{Certificate: cert, Key: key}

	t.Run("alone", func(t *testing.T) {
		if user := signedIn(t, Driver{}, certified(pair, "", "", "verify")); user != "dbselect" {
			t.Errorf("current_user = %q", user)
		}
	})
	t.Run("beside a password", func(t *testing.T) {
		if user := signedIn(t, Driver{}, certified(pair, "dbselect", "dbselect", "verify-ca")); user != "dbselect" {
			t.Errorf("current_user = %q", user)
		}
	})
	t.Run("by paths under the home directory", func(t *testing.T) {
		t.Setenv("HOME", filepath.Dir(cert))
		home := engine.ClientCertificate{Certificate: "~/" + filepath.Base(cert), Key: "~/" + filepath.Base(key)}
		if user := signedIn(t, Driver{}, certified(home, "", "", "require")); user != "dbselect" {
			t.Errorf("current_user = %q", user)
		}
	})
	t.Run("through an SSH tunnel", func(t *testing.T) {
		tunnels, ssh, server := enginetest.Tunnel(t)
		p := certified(pair, "", "", "verify")
		p.SSH = ssh
		if user := signedIn(t, Driver{Tunnels: tunnels}, p); user != "dbselect" {
			t.Errorf("current_user = %q", user)
		}
		if server.Forwards() == 0 {
			t.Error("nothing went through the tunnel")
		}
	})

	dir := t.TempDir()
	encrypted := filepath.Join(dir, "encrypted.key")
	if err := os.WriteFile(encrypted, pem.EncodeToMemory(&pem.Block{Type: "ENCRYPTED PRIVATE KEY", Bytes: []byte{0}}), 0o600); err != nil {
		t.Fatal(err)
	}
	refused := map[string]struct {
		params engine.Params
		want   string
	}{
		"an encrypted key": {params: certified(engine.ClientCertificate{Certificate: cert, Key: encrypted}, "", "", "verify"),
			want: "the client certificate's key is encrypted"},
		"a key not the certificate's": {params: certified(engine.ClientCertificate{Certificate: cert, Key: tlsFile(t, "ca.pem")}, "", "", "verify"),
			want: "the client certificate and its key"},
		"a certificate that is not there": {params: certified(engine.ClientCertificate{Certificate: filepath.Join(dir, "none.pem"), Key: key}, "", "", "verify"),
			want: "failed to read the client certificate"},
		"HTTP":                    {params: certified(pair, "", "", "disable"), want: "a client certificate is presented over TLS alone"},
		"a password with no user": {params: certified(pair, "", "dbselect", "verify"), want: "Trino needs a user name"},
	}
	for name, tt := range refused {
		t.Run(name+" is refused", func(t *testing.T) {
			_, err := Driver{}.Open(t.Context(), tt.params)
			if qe := describe(err); qe == nil || !strings.Contains(qe.GetMessage(), tt.want) {
				t.Errorf("err = %v, described as %v", err, qe)
			}
		})
	}
}

// TestHTTPS signs in to the compose Trino's HTTPS by a password, under each TLS mode and a URL's SSL=true, and
// through an SSH tunnel by a password and by Kerberos.
func TestHTTPS(t *testing.T) {
	if os.Getenv(env) == "" || os.Getenv(tlsEnv) == "" {
		t.Skipf("%s or %s is not set", env, tlsEnv)
	}
	ctx := t.Context()
	password := func(host, mode, password string) engine.Params {
		return engine.Params{Host: host, Port: httpsPort, Database: "memory", Username: "dbselect", Password: password,
			TLSMode: mode, PoolSize: 4, ConnectTimeout: 10 * time.Second}
	}
	signsIn := func(t *testing.T, dr Driver, p engine.Params, user string) {
		t.Helper()
		opened, err := dr.Open(ctx, p)
		if err != nil {
			t.Fatal(err)
		}
		defer opened.Close()
		var current string
		if err := opened.(*DB).db.QueryRowContext(ctx, "SELECT current_user").Scan(&current); err != nil || current != user {
			t.Errorf("current_user = %q: %v", current, err)
		}
	}

	tests := map[string]engine.Params{
		"require":   password("localhost", "require", "dbselect"),
		"verify-ca": password("localhost", "verify-ca", "dbselect"),
		"verify":    password("localhost", "verify", "dbselect"),
		// 127.0.0.2 is this machine by a name the certificate does not hold.
		"verify-ca by a name the certificate lacks": password("127.0.0.2", "verify-ca", "dbselect"),
		"a URL's SSL=true, verified":                {URL: "trino://dbselect:dbselect@localhost:8099/memory?SSL=true", ConnectTimeout: 10 * time.Second},
	}
	for name, p := range tests {
		t.Run(name, func(t *testing.T) { signsIn(t, Driver{}, p, "dbselect") })
	}

	t.Run("a wrong password is refused by the server", func(t *testing.T) {
		_, err := Driver{}.Open(ctx, password("localhost", "verify", "wrong"))
		if qe := describe(err); qe == nil || qe.GetCode() != "401" || !strings.HasPrefix(qe.GetMessage(), "the server refused the sign-in") {
			t.Errorf("err = %v, described as %v", err, qe)
		}
	})
	t.Run("verify refuses a name the certificate lacks", func(t *testing.T) {
		_, err := Driver{}.Open(ctx, password("127.0.0.2", "verify", "dbselect"))
		if err == nil || !strings.Contains(err.Error(), "not 127.0.0.2") {
			t.Errorf("err = %v", err)
		}
	})
	t.Run("verify-ca refuses a certificate the CA did not sign", func(t *testing.T) {
		other := httptest.NewTLSServer(http.NotFoundHandler())
		t.Cleanup(other.Close)
		addr := other.Listener.Addr().(*net.TCPAddr)
		p := password(addr.IP.String(), "verify-ca", "dbselect")
		p.Port = uint32(addr.Port)
		_, err := Driver{}.Open(ctx, p)
		if err == nil || !strings.Contains(err.Error(), "certificate signed by unknown authority") {
			t.Errorf("err = %v", err)
		}
	})

	t.Run("through an SSH tunnel", func(t *testing.T) {
		tunnels, ssh, server := enginetest.Tunnel(t)
		p := password("localhost", "verify", "dbselect")
		p.SSH = ssh
		signsIn(t, Driver{Tunnels: tunnels}, p, "dbselect")
		if server.Forwards() == 0 {
			t.Error("nothing went through the tunnel")
		}

		t.Run("by Kerberos, the server's principal named from the saved host", func(t *testing.T) {
			if os.Getenv(kerberosEnv) == "" {
				t.Skipf("%s is not set", kerberosEnv)
			}
			before := server.Forwards()
			signsIn(t, Driver{Tunnels: tunnels}, engine.Params{Host: "localhost", Port: httpsPort, Database: "memory",
				TLSMode: "verify", Password: "dbselect", Kerberos: &kerberos.Params{Principal: principal, KDC: kdc,
					Credentials: kerberos.Password}, SSH: ssh, PoolSize: 4, ConnectTimeout: 10 * time.Second}, principal)
			if server.Forwards() == before {
				t.Error("nothing went through the tunnel")
			}
		})
	})
}
