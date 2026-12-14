package elasticsearch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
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

const (
	esEnv         = "DBSELECT_TEST_ELASTICSEARCH_URL"
	osEnv         = "DBSELECT_TEST_OPENSEARCH_URL"
	esInsecureEnv = "DBSELECT_TEST_ELASTICSEARCH_INSECURE_URL"
	osSecureEnv   = "DBSELECT_TEST_OPENSEARCH_SECURE_URL"
	// bigDocs passes maxWindow, so a browse pages past it.
	bigDocs = 12000
	// bigSegments are the bulk requests, each refreshed into a segment of its own, that make dbselect_big: a search
	// checks for its cancel between segments.
	bigSegments = 8
)

// slowSQL is a statement of each SQL's that runs for seconds over dbselect_big: on Elasticsearch a sum of its
// runtime field, which loops before each value; on OpenSearch, whose SQL reads no runtime field, a backreference its
// plugin's regular expression evaluates for each document, backtracking through every split of fifteen a's.
func slowSQL(openSearch bool) string {
	if openSearch {
		return `SELECT COUNT(*) FROM dbselect_big WHERE (CONCAT('aaaaaaaaaaaaaaa', CAST(n AS STRING)) REGEXP '(a*)*\1b') = 1`
	}
	return "SELECT SUM(slow) FROM dbselect_big"
}

// people are the suite's typed documents: a field of several values, an object, an array of objects, a nested
// object, a text field with a keyword multi-field, and one document of two fields.
const people = `{"index":{"_id":"1"}}
{"id":1,"name":"Ada","bio":"First programmer","age":36,"score":9.5,"active":true,"born":"1815-12-10T00:00:00Z","ip":"10.0.0.1","loc":{"lat":51.5,"lon":-0.12},"tags":["math","code"],"address":{"city":"London","zip":"N1"},"nest":[{"k":"a"},{"k":"b"}],"big":18446744073709551615}
{"index":{"_id":"2"}}
{"id":2,"name":"Grace","bio":"Admiral, it's COBOL","age":85,"score":8.25,"active":false,"born":"1906-12-09","ip":"::1","loc":"40.7,-74.0","tags":"navy","address":{"city":"New York"}}
{"index":{"_id":"3"}}
{"id":3,"name":"100%_done"}
`

const peopleMapping = `{"mappings":{"properties":{
"id":{"type":"long"},"name":{"type":"keyword"},"bio":{"type":"text","fields":{"raw":{"type":"keyword"}}},
"age":{"type":"integer"},"score":{"type":"double"},"active":{"type":"boolean"},"born":{"type":"date"},
"ip":{"type":"ip"},"loc":{"type":"geo_point"},"tags":{"type":"keyword"},
"address":{"properties":{"city":{"type":"keyword"},"zip":{"type":"keyword"}}},
"nest":{"type":"nested","properties":{"k":{"type":"keyword"}}},"big":{"type":"unsigned_long"}}}}`

// cluster is a URL's server, for making the suite's indices, which the engine cannot.
type cluster struct {
	url        string
	base       string
	user       *url.Userinfo
	openSearch bool
}

func clusterOf(t *testing.T, raw string) cluster {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return cluster{url: raw, base: u.Scheme + "://" + u.Host, user: u.User}
}

func (c cluster) do(t *testing.T, method, path, contentType, body string, ok ...int) []byte {
	t.Helper()
	req, err := http.NewRequestWithContext(context.WithoutCancel(t.Context()), method, c.base+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if c.user != nil {
		password, _ := c.user.Password()
		req.SetBasicAuth(c.user.Username(), password)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var b bytes.Buffer
	_, _ = b.ReadFrom(resp.Body)
	if resp.StatusCode/100 != 2 && !slices.Contains(ok, resp.StatusCode) {
		t.Fatalf("%s %s: %d %s", method, path, resp.StatusCode, b.String())
	}
	return b.Bytes()
}

// seed makes the suite's indices again: people, big, an alias of people, and a data stream.
func seed(t *testing.T, c cluster) {
	t.Helper()
	const j, nd = "application/json", "application/x-ndjson"
	c.do(t, http.MethodDelete, "/_data_stream/dbselect-logs", "", "", http.StatusNotFound)
	for _, index := range []string{"dbselect_people", "dbselect_big"} {
		c.do(t, http.MethodDelete, "/"+index, "", "", http.StatusNotFound)
	}
	c.do(t, http.MethodPut, "/dbselect_people", j, peopleMapping)
	c.do(t, http.MethodPost, "/dbselect_people/_bulk?refresh=true", nd, people)
	c.do(t, http.MethodPost, "/_aliases", j, `{"actions":[{"add":{"index":"dbselect_people","alias":"dbselect_folks"}}]}`)
	bigIndex := `{"mappings":{"properties":{"n":{"type":"long"},"g":{"type":"integer"}}`
	if c.openSearch {
		// One search thread through the segments, which checks for a cancel before each.
		bigIndex = `{"settings":{"index.search.concurrent_segment_search.mode":"none"},` + bigIndex[1:]
	} else {
		// A runtime field slow enough to cancel: each document loops before it is emitted.
		bigIndex += `,"runtime":{"slow":{"type":"long","script":{"source":"long x = 0; for (int i = 0; i < params.n; i++) { x += i; } emit(x);","params":{"n":500000}}}}`
	}
	c.do(t, http.MethodPut, "/dbselect_big", j, bigIndex+`}}`)
	for part := range bigSegments {
		var b strings.Builder
		for n := part*bigDocs/bigSegments + 1; n <= (part+1)*bigDocs/bigSegments; n++ {
			fmt.Fprintf(&b, "{\"index\":{}}\n{\"n\":%d,\"g\":%d}\n", n, n%7)
		}
		c.do(t, http.MethodPost, "/dbselect_big/_bulk?refresh=true", nd, b.String())
	}
	c.do(t, http.MethodPut, "/_index_template/dbselect-logs", j,
		`{"index_patterns":["dbselect-logs*"],"data_stream":{},"priority":500,"template":{"mappings":{"properties":{"@timestamp":{"type":"date"},"msg":{"type":"keyword"}}}}}`)
	c.do(t, http.MethodPost, "/dbselect-logs/_doc?refresh=true", j, `{"@timestamp":"2026-11-26T10:00:00Z","msg":"hello"}`)
}

// servers are the suite's servers whose variables are set, by name: OpenSearch's start with its name.
func servers(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	for name, env := range map[string]string{
		"Elasticsearch":                  esEnv,
		"Elasticsearch without security": esInsecureEnv,
		"OpenSearch":                     osEnv,
		"OpenSearch with security":       osSecureEnv,
	} {
		if raw := os.Getenv(env); raw != "" {
			out[name] = raw
		}
	}
	if len(out) == 0 {
		t.Skipf("none of %s, %s, %s, and %s is set", esEnv, esInsecureEnv, osEnv, osSecureEnv)
	}
	return out
}

func openURL(t *testing.T, p engine.Params) *DB {
	t.Helper()
	p.ConnectTimeout = 10 * time.Second
	db, err := Driver{}.Open(t.Context(), p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	return db.(*DB)
}

// texts are each row's cells as text, NULL for a NULL.
func texts(rs *dbselectv1.ResultSet) [][]string {
	var out [][]string
	for _, row := range rs.GetRows() {
		var cells []string
		for _, c := range row.GetCells() {
			if c.GetIsNull() {
				cells = append(cells, "NULL")
			} else {
				cells = append(cells, c.GetText())
			}
		}
		out = append(out, cells)
	}
	return out
}

func columnOf(rs *dbselectv1.ResultSet, name string) []string {
	i := slices.IndexFunc(rs.GetColumns(), func(c *dbselectv1.ResultColumn) bool { return c.GetName() == name })
	if i < 0 {
		return nil
	}
	var out []string
	for _, row := range texts(rs) {
		out = append(out, row[i])
	}
	return out
}

// run is a console run's events.
type run struct {
	columns  []*dbselectv1.ResultColumn
	rows     [][]string
	done     []*dbselectv1.StatementDone
	failed   []*dbselectv1.QueryError
	finished *dbselectv1.QueryDone
}

func execute(t *testing.T, db engine.DB, p engine.ExecParams) (run, error) {
	t.Helper()
	if p.MaxRows == 0 {
		p.MaxRows = 100
	}
	var r run
	err := engine.Run(t.Context(), db, p, func(e *dbselectv1.ExecuteQueryResponse) error {
		switch {
		case e.HasColumns():
			r.columns = e.GetColumns().GetColumns()
		case e.HasRows():
			for _, row := range e.GetRows().GetRows() {
				var cells []string
				for _, c := range row.GetCells() {
					cells = append(cells, c.GetText())
				}
				r.rows = append(r.rows, cells)
			}
		case e.HasDone():
			r.done = append(r.done, e.GetDone())
		case e.HasFailed():
			r.failed = append(r.failed, e.GetFailed().GetError())
		case e.HasFinished():
			r.finished = e.GetFinished()
		}
		return nil
	})
	return r, err
}

func sortBy(column string, desc bool) []*dbselectv1.SortKey {
	return []*dbselectv1.SortKey{dbselectv1.SortKey_builder{Column: proto.String(column), Descending: proto.Bool(desc)}.Build()}
}

func TestServer(t *testing.T) {
	for name, raw := range servers(t) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := clusterOf(t, raw)
			c.openSearch = strings.HasPrefix(name, "OpenSearch")
			seed(t, c)
			db := openURL(t, engine.Params{URL: raw})
			suite(t, db, c)
		})
	}
}

func suite(t *testing.T, db *DB, c cluster) {
	ctx := t.Context()
	schema := db.Info().DefaultSchema
	want := dbselectv1.Engine_ENGINE_ELASTICSEARCH
	if c.openSearch {
		want = dbselectv1.Engine_ENGINE_OPENSEARCH
	}

	t.Run("the declaration holds", func(t *testing.T) {
		enginetest.Holds(t, Driver{}, db)
	})

	t.Run("the server is detected under either choice", func(t *testing.T) {
		info := db.Info()
		if info.Engine != want || info.ServerVersion == "" || info.DefaultSchema != "docker-cluster" || info.Database != "docker-cluster" {
			t.Errorf("info = %+v", info)
		}
		for _, asked := range []dbselectv1.Engine{dbselectv1.Engine_ENGINE_ELASTICSEARCH, dbselectv1.Engine_ENGINE_OPENSEARCH} {
			other := openURL(t, engine.Params{Engine: asked, URL: c.url})
			if other.Info().Engine != want {
				t.Errorf("asked as %s, opened %s", asked, other.Info().Engine)
			}
		}
	})

	t.Run("the catalog", func(t *testing.T) {
		schemas, err := db.Catalog(ctx, true)
		if err != nil {
			t.Fatal(err)
		}
		if len(schemas) != 1 || schemas[0].GetName() != schema {
			t.Fatalf("schemas = %v", schemas)
		}
		kinds := map[string]dbselectv1.RelationKind{}
		columns := map[string][]string{}
		for _, r := range schemas[0].GetRelations() {
			kinds[r.GetName()], columns[r.GetName()] = r.GetKind(), r.GetColumns()
			if strings.HasPrefix(r.GetName(), ".") {
				t.Errorf("a hidden index is listed: %s", r.GetName())
			}
		}
		for rel, kind := range map[string]dbselectv1.RelationKind{
			"dbselect_people": dbselectv1.RelationKind_RELATION_KIND_TABLE,
			"dbselect_folks":  dbselectv1.RelationKind_RELATION_KIND_VIEW,
			"dbselect-logs":   dbselectv1.RelationKind_RELATION_KIND_PARTITIONED_TABLE,
		} {
			if kinds[rel] != kind {
				t.Errorf("%s is %s, want %s", rel, kinds[rel], kind)
			}
		}
		wantColumns := []string{"active", "address.city", "address.zip", "age", "big", "bio", "born", "id", "ip", "loc", "name", "score", "tags"}
		if c.openSearch {
			// OpenSearch's SQL reads no unsigned_long.
			wantColumns = []string{"active", "address", "age", "bio", "born", "id", "ip", "loc", "name", "nest", "score", "tags"}
		}
		if !slices.Equal(columns["dbselect_people"], wantColumns) || !slices.Equal(columns["dbselect_folks"], wantColumns) {
			t.Errorf("columns = %v and %v, want %v", columns["dbselect_people"], columns["dbselect_folks"], wantColumns)
		}
	})

	t.Run("a relation", func(t *testing.T) {
		r, err := db.Relation(ctx, schema, "dbselect_people")
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]string{}
		for _, col := range r.GetColumns() {
			got[col.GetName()] = col.GetDataType() + " " + col.GetCategory().String() + " " + col.GetComment()
		}
		if got["bio"] != "text TYPE_CATEGORY_TEXT also indexed as raw (keyword)" || got["born"] != "date TYPE_CATEGORY_DATETIME " || got["age"] != "integer TYPE_CATEGORY_NUMBER " {
			t.Errorf("columns = %v", got)
		}
		if !strings.HasPrefix(r.GetDefinition(), "PUT /dbselect_people\n{\n  \"mappings\": {") || len(r.GetPrimaryKey()) != 0 {
			t.Errorf("definition %q, primary key %v", r.GetDefinition(), r.GetPrimaryKey())
		}
		alias, err := db.Relation(ctx, schema, "dbselect_folks")
		if err != nil || !strings.Contains(alias.GetDefinition(), `"index": "dbselect_people"`) {
			t.Errorf("the alias's definition %q, %v", alias.GetDefinition(), err)
		}
		if _, err := db.Relation(ctx, schema, "dbselect_none"); !errors.Is(err, engine.ErrRelationNotFound) {
			t.Errorf("a missing index: %v", err)
		}
		if _, err := db.Relation(ctx, "other", "dbselect_people"); !errors.Is(err, engine.ErrRelationNotFound) {
			t.Errorf("another schema: %v", err)
		}
	})

	t.Run("each type's text", func(t *testing.T) {
		rs, total, err := db.Rows(ctx, engine.RowsParams{Schema: schema, Name: "dbselect_people", Limit: 10, Sort: sortBy("id", false)})
		if err != nil {
			t.Fatal(err)
		}
		if total.GetValue() != 3 || !total.GetExact() {
			t.Errorf("total = %v", total)
		}
		check := func(col string, want ...string) {
			t.Helper()
			if got := columnOf(rs, col); !slices.Equal(got, want) {
				t.Errorf("%s = %q, want %q", col, got, want)
			}
		}
		check("id", "1", "2", "3")
		check("name", "Ada", "Grace", "100%_done")
		check("tags", `["math","code"]`, "navy", "NULL")
		check("active", "true", "false", "NULL")
		check("score", "9.5", "8.25", "NULL")
		if c.openSearch {
			check("address", `{"zip":"N1","city":"London"}`, `{"city":"New York"}`, "NULL")
			check("nest", `[{"k":"a"},{"k":"b"}]`, "NULL", "NULL")
			check("born", "1815-12-10 00:00:00", "1906-12-09 00:00:00", "NULL")
		} else {
			check("big", "18446744073709551615", "NULL", "NULL")
			check("address.city", "London", "New York", "NULL")
			check("born", "1815-12-10T00:00:00.000Z", "1906-12-09T00:00:00.000Z", "NULL")
			check("loc", "POINT (-0.12 51.5)", "POINT (-74.0 40.7)", "NULL")
			query, err := execute(t, db, engine.ExecParams{SQL: `SELECT born, loc FROM dbselect_people ORDER BY id LIMIT 2`})
			if err != nil || len(query.rows) != 2 || query.rows[0][0] != "1815-12-10T00:00:00.000Z" || query.rows[0][1] != "POINT (-0.12 51.5)" {
				t.Errorf("a query's text = %v, %v: a browse's must be the same", query.rows, err)
			}
		}
	})

	t.Run("a data stream and an alias are browsed", func(t *testing.T) {
		logs, total, err := db.Rows(ctx, engine.RowsParams{Schema: schema, Name: "dbselect-logs", Limit: 10})
		if err != nil || total.GetValue() != 1 || !slices.Equal(columnOf(logs, "msg"), []string{"hello"}) {
			t.Errorf("the data stream: %v, %v, %v", texts(logs), total, err)
		}
		folks, total, err := db.Rows(ctx, engine.RowsParams{Schema: schema, Name: "dbselect_folks", Limit: 10, Sort: sortBy("id", true)})
		if err != nil || total.GetValue() != 3 || !slices.Equal(columnOf(folks, "id"), []string{"3", "2", "1"}) {
			t.Errorf("the alias: %v, %v, %v", texts(folks), total, err)
		}
	})

	t.Run("filters", func(t *testing.T) {
		ids := func(filters []*dbselectv1.ColumnFilter, where string) []string {
			t.Helper()
			rs, total, err := db.Rows(ctx, engine.RowsParams{Schema: schema, Name: "dbselect_people", Limit: 10, Sort: sortBy("id", false), Filters: filters, Where: where})
			if err != nil {
				t.Fatal(err)
			}
			n, err := db.Count(ctx, schema, "dbselect_people", filters, where)
			if err != nil {
				t.Fatal(err)
			}
			got := columnOf(rs, "id")
			if n != uint64(len(got)) || total.GetValue() != n {
				t.Errorf("count %d and total %d of %v", n, total.GetValue(), got)
			}
			return got
		}
		f := func(col string) *dbselectv1.ColumnFilter {
			return dbselectv1.ColumnFilter_builder{Column: proto.String(col)}.Build()
		}
		contains := func(col, v string) *dbselectv1.ColumnFilter {
			x := f(col)
			x.SetContains(v)
			return x
		}
		equals := func(col, v string) *dbselectv1.ColumnFilter {
			x := f(col)
			x.SetEquals(v)
			return x
		}
		numbers := f("age")
		numbers.SetNumberRange(dbselectv1.NumberRange_builder{Min: proto.String("40"), Max: proto.String("90")}.Build())
		dates := f("born")
		dates.SetDateRange(dbselectv1.DateRange_builder{From: proto.String("1815-12-10"), To: proto.String("1815-12-10")}.Build())
		in := f("name")
		in.SetIn(dbselectv1.ValueSet_builder{Values: []string{"Ada"}, IncludeNull: proto.Bool(false)}.Build())
		nulls := f("age")
		nulls.SetIn(dbselectv1.ValueSet_builder{Values: []string{"85"}, IncludeNull: proto.Bool(true)}.Build())
		for label, tc := range map[string]struct {
			filters []*dbselectv1.ColumnFilter
			where   string
			want    []string
		}{
			"contains ignores case":          {filters: []*dbselectv1.ColumnFilter{contains("name", "aD")}, want: []string{"1"}},
			"contains a pattern's character": {filters: []*dbselectv1.ColumnFilter{contains("name", "%_")}, want: []string{"3"}},
			"contains in a number":           {filters: []*dbselectv1.ColumnFilter{contains("age", "8")}, want: []string{"2"}},
			"equals a number":                {filters: []*dbselectv1.ColumnFilter{equals("age", "36")}, want: []string{"1"}},
			"equals a boolean":               {filters: []*dbselectv1.ColumnFilter{equals("active", "false")}, want: []string{"2"}},
			"a number range":                 {filters: []*dbselectv1.ColumnFilter{numbers}, want: []string{"2"}},
			"a day":                          {filters: []*dbselectv1.ColumnFilter{dates}, want: []string{"1"}},
			"in":                             {filters: []*dbselectv1.ColumnFilter{in}, want: []string{"1"}},
			"in or null":                     {filters: []*dbselectv1.ColumnFilter{nulls}, want: []string{"2", "3"}},
			"a raw condition":                {where: db.quote("score") + " > 9", want: []string{"1"}},
		} {
			t.Run(label, func(t *testing.T) {
				if got := ids(tc.filters, tc.where); !slices.Equal(got, tc.want) {
					t.Errorf("ids = %v, want %v", got, tc.want)
				}
			})
		}
		if !c.openSearch {
			t.Run("contains in a text field's keyword", func(t *testing.T) {
				if got := ids([]*dbselectv1.ColumnFilter{contains("bio", "cobol")}, ""); !slices.Equal(got, []string{"2"}) {
					t.Errorf("ids = %v", got)
				}
			})
		}
	})

	t.Run("distinct values", func(t *testing.T) {
		values, truncated, err := db.DistinctValues(ctx, schema, "dbselect_big", "g", 3)
		if err != nil {
			t.Fatal(err)
		}
		if len(values) != 3 || !truncated || values[0].GetCount() != 1715 {
			t.Errorf("values = %v, truncated %v", values, truncated)
		}
		tags, _, err := db.DistinctValues(ctx, schema, "dbselect_people", "name", 10)
		if err != nil || len(tags) != 3 {
			t.Errorf("names = %v, %v", tags, err)
		}
	})

	t.Run("paging past the window", func(t *testing.T) {
		at := func(offset uint64, token string) ([]string, string) {
			t.Helper()
			rs, total, next, err := db.RowsPage(ctx, engine.RowsParams{Schema: schema, Name: "dbselect_big", Limit: 25, Offset: offset, PageToken: token, Sort: sortBy("n", false)})
			if err != nil {
				t.Fatal(err)
			}
			if total.GetValue() != bigDocs {
				t.Errorf("total = %v", total)
			}
			return columnOf(rs, "n"), next
		}
		first, next := at(9975, "")
		if first[0] != "9976" || first[24] != "10000" || next != "" {
			t.Errorf("the window's last page %v..%v, token %q", first[0], first[24], next)
		}
		walked, next := at(10050, "")
		if walked[0] != "10051" || walked[24] != "10075" {
			t.Errorf("a page past the window %v..%v", walked[0], walked[24])
		}
		if c.openSearch {
			if next != "" {
				t.Errorf("OpenSearch pages by offset, and sent token %q", next)
			}
			return
		}
		if next == "" {
			t.Fatal("no token past the window")
		}
		following, _ := at(10075, next)
		if following[0] != "10076" || following[24] != "10100" {
			t.Errorf("the token's page %v..%v", following[0], following[24])
		}
		again, _ := at(10075, "not a token")
		if !slices.Equal(again, following) {
			t.Errorf("a token it cannot read: %v..%v", again[0], again[24])
		}
	})

	t.Run("a query", func(t *testing.T) {
		r, err := execute(t, db, engine.ExecParams{SQL: "SELECT id, name, tags FROM dbselect_people ORDER BY id; SELECT COUNT(*) FROM dbselect_big"})
		if err != nil {
			t.Fatal(err)
		}
		if len(r.done) != 2 || len(r.rows) != 4 || r.rows[3][0] != fmt.Sprint(bigDocs) || r.done[0].GetCommandTag() != "SELECT 3" {
			t.Fatalf("rows %v, done %v, failed %v", r.rows, r.done, r.failed)
		}
		wantTags := "math"
		if c.openSearch {
			wantTags = `["math","code"]`
		}
		if r.rows[0][2] != wantTags {
			t.Errorf("a field of several values = %q, want %q", r.rows[0][2], wantTags)
		}
	})

	t.Run("a refusal and its position", func(t *testing.T) {
		r, err := execute(t, db, engine.ExecParams{SQL: "SELECT id FROM dbselect_people;\nSELECT nosuch FROM dbselect_people"})
		if err != nil {
			t.Fatal(err)
		}
		if len(r.done) != 1 || len(r.failed) != 1 || r.failed[0].GetCode() == "" {
			t.Fatalf("done %v, failed %v", r.done, r.failed)
		}
		if !c.openSearch && r.failed[0].GetPosition() != 8 {
			t.Errorf("position = %d in %q", r.failed[0].GetPosition(), r.failed[0].GetMessage())
		}
	})

	t.Run("a page of rows and a count limit", func(t *testing.T) {
		r, err := execute(t, db, engine.ExecParams{SQL: "SELECT n FROM dbselect_big ORDER BY n", MaxRows: 50})
		if err != nil {
			t.Fatal(err)
		}
		if done := r.done[0]; len(r.rows) != 50 || !done.GetTruncated() || !done.GetRowCountCapped() || done.GetRowCount() != 50 || done.HasCommandTag() {
			t.Errorf("a read past the rows kept: rows %d, done %v", len(r.rows), done)
		}
		r, err = execute(t, db, engine.ExecParams{SQL: "SELECT n FROM dbselect_big ORDER BY n", MaxRows: 50, CountAll: true})
		if err != nil {
			t.Fatal(err)
		}
		done := r.done[0]
		if len(r.rows) != 50 || !done.GetTruncated() {
			t.Errorf("rows %d, done %v", len(r.rows), done)
		}
		if c.openSearch {
			if !done.GetRowCountCapped() || done.GetRowCount() != 10000 {
				t.Errorf("OpenSearch's first page: %v", done)
			}
		} else if done.GetRowCount() != bigDocs || done.GetRowCountCapped() {
			t.Errorf("every cursor's page: %v", done)
		}
		capped, err := execute(t, db, engine.ExecParams{SQL: "SELECT n FROM dbselect_big", MaxRows: 10, CountLimit: 1500})
		if err != nil || capped.done[0].GetRowCount() != 1500 || !capped.done[0].GetRowCountCapped() {
			t.Errorf("a count limit: %v, %v", capped.done, err)
		}
	})

	t.Run("read-only", func(t *testing.T) {
		r, err := execute(t, db, engine.ExecParams{SQL: "SELECT COUNT(*) FROM dbselect_people", ReadOnly: true})
		if err != nil || len(r.rows) != 1 || r.rows[0][0] != "3" {
			t.Errorf("a read-only query: %v, %v", r.rows, err)
		}
		if _, err := execute(t, db, engine.ExecParams{SQL: "SELECT 1; SELECT 2", ReadOnly: true}); !errors.Is(err, engine.ErrManyStatements) {
			t.Errorf("two statements: %v", err)
		}
		if c.openSearch {
			r, err := execute(t, db, engine.ExecParams{SQL: "DELETE FROM dbselect_people WHERE id = 1", ReadOnly: true})
			if err != nil || len(r.failed) != 1 {
				t.Errorf("a DELETE: %v, %v", r.failed, err)
			}
			n, err := db.Count(ctx, schema, "dbselect_people", nil, "")
			if err != nil || n != 3 {
				t.Errorf("after a DELETE: %d, %v", n, err)
			}
		}
	})

	t.Run("explain", func(t *testing.T) {
		var plans []*dbselectv1.Plan
		err := engine.Run(ctx, db, engine.ExecParams{SQL: "SELECT name FROM dbselect_people WHERE age > 40 ORDER BY id", MaxRows: 10, Explain: dbselectv1.ExplainMode_EXPLAIN_MODE_PLAN},
			func(e *dbselectv1.ExecuteQueryResponse) error {
				if e.HasDone() {
					plans = append(plans, e.GetDone().GetPlan())
				}
				return nil
			})
		if err != nil || len(plans) != 1 {
			t.Fatalf("plans %v, %v", plans, err)
		}
		root := plans[0].GetRoot()
		scan := root
		for len(scan.GetChildren()) > 0 {
			scan = scan.GetChildren()[0]
		}
		if root.GetOperation() == "" || scan.GetRelation() != "dbselect_people" || !strings.Contains(plans[0].GetRaw(), "range") {
			t.Errorf("plan %v", plans[0])
		}
		// The refusal names the engine as the app writes it.
		name := "Elasticsearch"
		if c.openSearch {
			name = "OpenSearch"
		}
		analyzed, err := execute(t, db, engine.ExecParams{SQL: "SELECT 1", Explain: dbselectv1.ExplainMode_EXPLAIN_MODE_ANALYZE})
		if err != nil || len(analyzed.failed) != 1 || analyzed.failed[0].GetMessage() != name+" explains a statement without running it, so there is no ANALYZE" {
			t.Errorf("ANALYZE: %v, %v", analyzed.failed, err)
		}
	})

	t.Run("the activity view reads the task API", func(t *testing.T) {
		if _, err := db.Activity(ctx); err != nil {
			t.Fatal(err)
		}
		var refused *httpError
		if err := db.CancelQuery(ctx, engine.Session{QueryID: "nonode:1"}); !errors.As(err, &refused) || !refused.refusedByCaller() {
			t.Errorf("a task that is not there: %v", err)
		}
	})

	slow := slowSQL(c.openSearch)

	t.Run("a cancel stops the statement on the server", func(t *testing.T) {
		running := make(chan error, 1)
		go func() {
			r, err := execute(t, db, engine.ExecParams{QueryID: "suite-cancel", SQL: slow})
			if err == nil && !r.finished.GetCancelled() {
				err = fmt.Errorf("not cancelled: %v %v", r.done, r.failed)
			}
			running <- err
		}()
		listed := false
		for range 50 {
			read, err := db.Activity(ctx)
			activity := read.Backends
			if err != nil {
				t.Fatal(err)
			}
			for _, a := range activity {
				if a.GetIsSelf() && a.GetApplicationName() == "suite-cancel" && a.GetQuery() == slow && a.GetQueryId() != "" {
					listed = true
				}
			}
			if listed {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		if !listed {
			t.Error("the activity view did not list the run as its own, by its statement")
		}
		if !db.Cancel("suite-cancel") {
			t.Fatal("the run was not going")
		}
		select {
		case err := <-running:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("the run did not end")
		}
		if !c.stopped(t, func(task task) bool { return task.Headers["X-Opaque-Id"] == "suite-cancel" }) {
			t.Error("the statement's task still runs")
		}
	})

	t.Run("the activity view's cancel", func(t *testing.T) {
		// The statement runs on a client of its own, so the activity view lists it as another's, and carries a query
		// id the view shows as its application, so its task is told from one an earlier test left cancelling.
		const queryID = "suite-activity-cancel"
		other := openURL(t, engine.Params{URL: c.url})
		running := make(chan run, 1)
		go func() {
			r, _ := execute(t, other, engine.ExecParams{QueryID: queryID, SQL: slow})
			running <- r
		}()
		// Elasticsearch describes an SQL task by its statement, OpenSearch a search by its index and query DSL.
		described := "SUM(slow)"
		if c.openSearch {
			described = "indices[dbselect_big]"
		}
		var id string
		for range 50 {
			read, err := db.Activity(ctx)
			activity := read.Backends
			if err != nil {
				t.Fatal(err)
			}
			for _, a := range activity {
				if !a.GetIsSelf() && a.GetApplicationName() == queryID && strings.Contains(a.GetQuery(), described) {
					id = a.GetQueryId()
				}
			}
			if id != "" {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		if id == "" {
			t.Fatal("the statement was not listed")
		}
		if err := db.CancelQuery(ctx, engine.Session{QueryID: id}); err != nil {
			t.Fatal(err)
		}
		select {
		case r := <-running:
			if len(r.failed) != 1 {
				t.Errorf("a cancelled task: done %v, failed %v", r.done, r.failed)
			}
		case <-time.After(30 * time.Second):
			t.Fatal("the cancelled statement did not end")
		}
		if !c.stopped(t, func(task task) bool { return task.id() == id }) {
			t.Error("the cancelled task still runs")
		}
	})
}

// stopped reports whether the server has ended every SQL statement and search that matches within five seconds:
// none is listed, or those listed are cancelled. A cancelled search is listed until its next check, a segment's
// work later, which a busy server takes longer than any wait here.
func (c cluster) stopped(t *testing.T, matches func(task) bool) bool {
	t.Helper()
	for range 50 {
		var answer struct {
			Tasks []task `json:"tasks"`
		}
		body := c.do(t, http.MethodGet, "/_tasks?detailed=true&group_by=none&actions="+url.QueryEscape(activityActions), "", "")
		if err := json.Unmarshal(body, &answer); err != nil {
			t.Fatal(err)
		}
		if !slices.ContainsFunc(answer.Tasks, func(task task) bool { return matches(task) && !task.Cancelled }) {
			return true
		}
		time.Sleep(100 * time.Millisecond)
	}
	return false
}

// apiKey makes an Elasticsearch API key for the suite that reads every index, without the cluster's monitor
// privilege, for an hour.
func (c cluster) apiKey(t *testing.T) (id, key, encoded string) {
	t.Helper()
	var made struct {
		ID      string `json:"id"`
		APIKey  string `json:"api_key"`
		Encoded string `json:"encoded"`
	}
	body := c.do(t, http.MethodPost, "/_security/api_key", "application/json",
		`{"name":"dbselect-suite","expiration":"1h","role_descriptors":{"reader":{"indices":[{"names":["*"],"privileges":["read","view_index_metadata"]}]}}}`)
	if err := json.Unmarshal(body, &made); err != nil {
		t.Fatal(err)
	}
	return made.ID, made.APIKey, made.Encoded
}

// apiToken makes an OpenSearch API token for the suite that reads every index, with or without the cluster's
// monitor privilege, revoked when the test ends: the security plugin keeps at most 100.
func (c cluster) apiToken(t *testing.T, monitor bool) string {
	t.Helper()
	cluster := `[]`
	if monitor {
		cluster = `["cluster_monitor"]`
	}
	var made struct {
		ID    string `json:"id"`
		Token string `json:"token"`
	}
	body := c.do(t, http.MethodPost, "/_plugins/_security/api/apitokens", "application/json", fmt.Sprintf(
		`{"name":"dbselect-suite-%d","cluster_permissions":%s,"index_permissions":[{"index_pattern":["*"],"allowed_actions":["read","indices:admin/mappings/get","indices:monitor/settings/get"]}],"duration_seconds":3600}`,
		time.Now().UnixNano(), cluster))
	if err := json.Unmarshal(body, &made); err != nil || made.Token == "" {
		t.Fatalf("an API token: %s, %v", body, err)
	}
	t.Cleanup(func() { c.do(t, http.MethodDelete, "/_plugins/_security/api/apitokens/"+made.ID, "", "") })
	return made.Token
}

// TestSignIn opens each server with security on, Elasticsearch and OpenSearch with its security plugin, by a password
// under require and verify and by an API key, each reading an index back, and through an SSH tunnel, and refuses a
// wrong password and key as the caller's, HTTP to HTTPS, and verify by a name the certificate lacks. One server at a
// time: the tunnel sets the process's SSH settings.
func TestSignIn(t *testing.T) {
	ran := false
	for name, env := range map[string]string{"Elasticsearch": esEnv, "OpenSearch": osSecureEnv} {
		raw := os.Getenv(env)
		if raw == "" {
			continue
		}
		ran = true
		t.Run(name, func(t *testing.T) {
			c := clusterOf(t, raw)
			c.openSearch = name == "OpenSearch"
			signIn(t, c)
		})
	}
	if !ran {
		t.Skipf("neither %s nor %s is set", esEnv, osSecureEnv)
	}
}

func signIn(t *testing.T, c cluster) {
	u, _ := url.Parse(c.url)
	host, port := u.Hostname(), u.Port()
	user := u.User.Username()
	password, _ := u.User.Password()
	fields := func(p engine.Params) engine.Params {
		p.Host = host
		if _, err := fmt.Sscan(port, &p.Port); err != nil {
			t.Fatal(err)
		}
		if p.TLSMode == "" {
			p.TLSMode = "verify"
		}
		return p
	}
	const j = "application/json"
	c.do(t, http.MethodDelete, "/dbselect_signin", "", "", http.StatusNotFound)
	c.do(t, http.MethodPost, "/dbselect_signin/_doc?refresh=true", j, `{"n":1}`)
	t.Cleanup(func() { c.do(t, http.MethodDelete, "/dbselect_signin", "", "") })
	want := dbselectv1.Engine_ENGINE_ELASTICSEARCH
	// A login without the monitor privilege reads Elasticsearch's cluster's name from its SQL, OpenSearch's not.
	unnamed, wrongKey, refusal := "docker-cluster", "d3Jvbmc6a2V5", "security_exception"
	type login struct {
		p engine.Params
		// unlisted is an OpenSearch API token, which OpenSearch 3.10 refuses every request over all indices, the
		// catalog's among them.
		unlisted bool
	}
	opened := map[string]login{
		"a password under require": {p: fields(engine.Params{Username: user, Password: password, TLSMode: "require"})},
		"a password under verify":  {p: fields(engine.Params{Username: user, Password: password})},
	}
	if c.openSearch {
		want = dbselectv1.Engine_ENGINE_OPENSEARCH
		unnamed, wrongKey, refusal = "opensearch", "os_wrong", "401"
		token := c.apiToken(t, true)
		opened["an API token"] = login{p: fields(engine.Params{APIKey: true, Password: token}), unlisted: true}
		opened["a URL's API token"] = login{p: engine.Params{URL: fmt.Sprintf("opensearch://%s:%s?tls=verify&api_key=%s", host, port, url.QueryEscape(token))}, unlisted: true}
		opened["a token without the monitor privilege"] = login{p: fields(engine.Params{APIKey: true, Password: c.apiToken(t, false)}), unlisted: true}
	} else {
		id, key, encoded := c.apiKey(t)
		opened["an encoded API key without the monitor privilege"] = login{p: fields(engine.Params{APIKey: true, Password: encoded})}
		opened["an API key's id and key"] = login{p: fields(engine.Params{APIKey: true, Password: id + ":" + key})}
		opened["a URL's API key"] = login{p: engine.Params{URL: fmt.Sprintf("elasticsearch://%s:%s?tls=verify&api_key=%s", host, port, url.QueryEscape(encoded))}}
	}
	for label, l := range opened {
		t.Run(label, func(t *testing.T) {
			db := openURL(t, l.p)
			info := db.Info()
			schema := "docker-cluster"
			if strings.Contains(label, "without the monitor privilege") {
				schema = unnamed
			}
			if info.Engine != want || info.DefaultSchema != schema {
				t.Errorf("info = %+v, want %s in %s", info, want, schema)
			}
			r, err := execute(t, db, engine.ExecParams{SQL: "SELECT COUNT(*) FROM dbselect_signin"})
			if err != nil || len(r.rows) != 1 || r.rows[0][0] != "1" {
				t.Errorf("an index read back: %v, %v, %v", r.rows, r.failed, err)
			}
			schemas, err := db.Catalog(t.Context(), false)
			if l.unlisted {
				if qe := db.Describe(err); qe == nil || qe.GetCode() != "security_exception" || !strings.Contains(qe.GetMessage(), "indices:admin/resolve/index") {
					t.Errorf("a token's catalog: %v, %v", qe, err)
				}
			} else if err != nil || len(schemas) != 1 {
				t.Errorf("catalog: %v, %v", schemas, err)
			}
		})
	}
	portNumber := fields(engine.Params{}).Port
	for label, p := range map[string]engine.Params{
		"a wrong password":                       fields(engine.Params{Username: user, Password: "wrong"}),
		"a wrong API key":                        fields(engine.Params{APIKey: true, Password: wrongKey}),
		"HTTP to HTTPS":                          fields(engine.Params{Username: user, Password: password, TLSMode: "disable"}),
		"verify by a name the certificate lacks": {Host: "127.0.0.2", Port: portNumber, Username: user, Password: password, TLSMode: "verify"},
	} {
		t.Run(label, func(t *testing.T) {
			p.ConnectTimeout = 10 * time.Second
			db, err := Driver{}.Open(t.Context(), p)
			if err == nil {
				db.Close()
				t.Fatal("opened")
			}
			qe := Driver{}.Describe(err)
			if strings.HasPrefix(label, "a wrong") && (qe == nil || qe.GetCode() != refusal) {
				t.Errorf("a refused sign-in is the caller's: %v, %v", qe, err)
			}
		})
	}
	t.Run("through an SSH tunnel", func(t *testing.T) {
		tunnels, ssh, server := enginetest.Tunnel(t)
		p := fields(engine.Params{Username: user, Password: password, SSH: ssh, ConnectTimeout: 10 * time.Second})
		db, err := Driver{Tunnels: tunnels}.Open(t.Context(), p)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if _, err := db.Catalog(t.Context(), false); err != nil {
			t.Fatal(err)
		}
		if server.Forwards() == 0 {
			t.Error("nothing went through the tunnel")
		}
	})
}
