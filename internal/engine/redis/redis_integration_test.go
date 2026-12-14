package redis

import (
	"errors"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	goredis "github.com/redis/go-redis/v9"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// suiteDB is the logical database the suite makes again each run, apart from the e2e specs' 1.
const suiteDB = "9"

// servers are the suite's servers by the variable naming each, and the engine each is.
var servers = map[string]dbselectv1.Engine{
	"DBSELECT_TEST_REDIS_URL":  dbselectv1.Engine_ENGINE_REDIS,
	"DBSELECT_TEST_VALKEY_URL": dbselectv1.Engine_ENGINE_VALKEY,
}

func open(t *testing.T, p engine.Params) engine.DB {
	t.Helper()
	p.PoolSize, p.ConnectTimeout, p.ApplicationName = 4, 10*time.Second, "dbselect test"
	db, err := Driver{}.Open(t.Context(), p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	return db
}

// at is the server's URL on another logical database.
func at(raw, database string) string {
	i := strings.LastIndex(raw, "/")
	return raw[:i+1] + database
}

func cell(s string) *dbselectv1.Cell {
	return dbselectv1.Cell_builder{Text: proto.String(s)}.Build()
}

func null() *dbselectv1.Cell {
	return dbselectv1.Cell_builder{IsNull: proto.Bool(true)}.Build()
}

func change(column string, value *dbselectv1.Cell) *dbselectv1.CellChange {
	return dbselectv1.CellChange_builder{Column: proto.String(column), Value: value}.Build()
}

func rowKey(key string) *dbselectv1.RowKey {
	return dbselectv1.RowKey_builder{Cells: []*dbselectv1.Cell{cell(key)}}.Build()
}

// raw is a client of the suite's database, as another program would see it.
func raw(t *testing.T, url string) *goredis.Client {
	t.Helper()
	opts, err := goredis.ParseURL(strings.Replace(at(url, suiteDB), "valkey://", "redis://", 1))
	if err != nil {
		t.Fatal(err)
	}
	c := goredis.NewClient(opts)
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func seed(t *testing.T, c *goredis.Client) {
	t.Helper()
	ctx := t.Context()
	if err := c.FlushDB(ctx).Err(); err != nil {
		t.Fatal(err)
	}
	pipe := c.Pipeline()
	pipe.Set(ctx, "greeting", "hello world", 0)
	pipe.Set(ctx, "binary", "\xff\x00a", 0)
	pipe.Set(ctx, "expiring", "soon", time.Hour)
	pipe.HSet(ctx, "user:1", "name", "Ada", "age", "36")
	pipe.HSet(ctx, "user:2", "name", "Alan")
	pipe.HSet(ctx, "user:3", "name", "Grace")
	pipe.Expire(ctx, "user:3", time.Hour)
	pipe.RPush(ctx, "queue", "a", "b", "a")
	pipe.SAdd(ctx, "tags", "red", "blue")
	pipe.ZAdd(ctx, "scores", goredis.Z{Score: 2.5, Member: "b"}, goredis.Z{Score: 1, Member: "a"})
	pipe.XAdd(ctx, &goredis.XAddArgs{Stream: "events", ID: "1-0", Values: []any{"kind", "start"}})
	pipe.XAdd(ctx, &goredis.XAddArgs{Stream: "events", ID: "2-0", Values: []any{"kind", "stop"}})
	long := make([]any, itemCap+500)
	for i := range long {
		long[i] = strconv.Itoa(i)
	}
	pipe.RPush(ctx, "long", long...)
	pipe.Set(ctx, "star*key", "glob", 0)
	if _, err := pipe.Exec(ctx); err != nil {
		t.Fatal(err)
	}
}

// keys are a browse's key cells in its order.
func keys(rs *dbselectv1.ResultSet) []string {
	var out []string
	for _, r := range rs.GetRows() {
		out = append(out, r.GetCells()[0].GetText())
	}
	return out
}

// rowOf is a browse's cells of one key, nil where it is not shown.
func rowOf(rs *dbselectv1.ResultSet, key string) []*dbselectv1.Cell {
	for _, r := range rs.GetRows() {
		if r.GetCells()[0].GetText() == key {
			return r.GetCells()
		}
	}
	return nil
}

func TestServer(t *testing.T) {
	for env, want := range servers {
		t.Run(want.String(), func(t *testing.T) {
			url := os.Getenv(env)
			if url == "" {
				t.Skipf("%s is not set", env)
			}
			testServer(t, url, want)
		})
	}
}

func testServer(t *testing.T, url string, want dbselectv1.Engine) {
	ctx := t.Context()
	db := open(t, engine.Params{URL: at(url, suiteDB)})
	c := raw(t, url)
	seed(t, c)
	d := db.(*DB)

	t.Run("open", func(t *testing.T) {
		info := db.Info()
		if info.Engine != want || info.ServerVersion == "" || info.DefaultSchema != suiteDB || info.Username != "dbselect" {
			t.Errorf("info: %+v", info)
		}
		enginetest.Holds(t, Driver{}, db)
		other := dbselectv1.Engine_ENGINE_VALKEY
		scheme := "valkey://"
		if want == dbselectv1.Engine_ENGINE_VALKEY {
			other, scheme = dbselectv1.Engine_ENGINE_REDIS, "redis://"
		}
		_, rest, _ := strings.Cut(url, "://")
		if got := open(t, engine.Params{Engine: other, URL: scheme + rest}).Info().Engine; got != want {
			t.Errorf("asked for %s, the server opened as %s", other, got)
		}
	})

	t.Run("refused", func(t *testing.T) {
		host, port := "localhost", uint32(6380)
		if want == dbselectv1.Engine_ENGINE_VALKEY {
			port = 6381
		}
		tests := map[string]struct {
			params engine.Params
			code   string
		}{
			"wrong password":  {engine.Params{Host: host, Port: port, Username: "dbselect", Password: "wrong"}, "WRONGPASS"},
			"no user":         {engine.Params{Host: host, Port: port}, "NOAUTH"},
			"no such db":      {engine.Params{Host: host, Port: port, Username: "dbselect", Password: "dbselect", Database: "99"}, "ERR"},
			"not a number db": {engine.Params{Host: host, Port: port, Username: "dbselect", Password: "dbselect", Database: "one"}, ""},
		}
		for name, tc := range tests {
			t.Run(name, func(t *testing.T) {
				tc.params.ConnectTimeout = 5 * time.Second
				_, err := Driver{}.Open(ctx, tc.params)
				qe := describe(err)
				if err == nil || qe == nil || qe.GetCode() != tc.code {
					t.Errorf("err %v, described %v", err, qe)
				}
			})
		}
	})

	t.Run("catalog", func(t *testing.T) {
		schemas, err := db.Catalog(ctx, true)
		if err != nil {
			t.Fatal(err)
		}
		if len(schemas) != 16 || schemas[9].GetName() != suiteDB || schemas[9].GetRelations()[0].GetName() != table {
			t.Fatalf("schemas: %v", schemas)
		}
		if got := schemas[9].GetRelations()[0].GetEstimatedRows(); got != 12 {
			t.Errorf("keys: %v", got)
		}
		rel, err := db.Relation(ctx, suiteDB, table)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(rel.GetRowKey(), []string{colKey}) || len(rel.GetColumns()) != 5 {
			t.Errorf("relation: %v", rel)
		}
		if _, err := db.Relation(ctx, "16", table); !errors.Is(err, engine.ErrRelationNotFound) {
			t.Errorf("database 16: %v", err)
		}
	})

	t.Run("values", func(t *testing.T) {
		rs, count, err := db.Rows(ctx, engine.RowsParams{Schema: suiteDB, Name: table, Limit: 100})
		if err != nil {
			t.Fatal(err)
		}
		if count.GetValue() != 12 || !count.GetExact() || len(rs.GetRows()) != 12 {
			t.Fatalf("count %v, rows %d", count, len(rs.GetRows()))
		}
		tests := map[string]struct {
			typ, ttl, size, value string
		}{
			"greeting": {"string", "", "11", "hello world"},
			"binary":   {"string", "", "3", `\xff0061`},
			"expiring": {"string", "3600", "4", "soon"},
			"user:1":   {"hash", "", "2", `{"age":"36","name":"Ada"}`},
			"queue":    {"list", "", "3", `["a","b","a"]`},
			"tags":     {"set", "", "2", `["blue","red"]`},
			"scores":   {"zset", "", "2", `{"a":1,"b":2.5}`},
			"events":   {"stream", "", "2", `[{"id":"1-0","fields":{"kind":"start"}},{"id":"2-0","fields":{"kind":"stop"}}]`},
		}
		for key, tc := range tests {
			t.Run(key, func(t *testing.T) {
				cells := rowOf(rs, key)
				if cells == nil {
					t.Fatal("not shown")
				}
				got := []string{cells[1].GetText(), cells[2].GetText(), cells[3].GetText(), cells[4].GetText()}
				if !slices.Equal(got, []string{tc.typ, tc.ttl, tc.size, tc.value}) || cells[2].GetIsNull() != (tc.ttl == "") {
					t.Errorf("got %q", got)
				}
			})
		}
		long := rowOf(rs, "long")
		if long[3].GetText() != "1500" || strings.Count(long[4].GetText(), ",") != itemCap-1 {
			t.Errorf("a long list's size %s, and its value cut at %d items", long[3].GetText(), strings.Count(long[4].GetText(), ",")+1)
		}
	})

	t.Run("browse", func(t *testing.T) {
		filter := func(column string, set func(*dbselectv1.ColumnFilter)) *dbselectv1.ColumnFilter {
			f := dbselectv1.ColumnFilter_builder{Column: proto.String(column)}.Build()
			set(f)
			return f
		}
		in := func(values ...string) *dbselectv1.ValueSet {
			return dbselectv1.ValueSet_builder{Values: values}.Build()
		}
		tests := map[string]struct {
			params engine.RowsParams
			keys   []string
			count  uint64
		}{
			"a pattern":                   {engine.RowsParams{Where: "user:*", Sort: []*dbselectv1.SortKey{dbselectv1.SortKey_builder{Column: proto.String(colKey)}.Build()}}, []string{"user:1", "user:2", "user:3"}, 3},
			"contains a glob's character": {engine.RowsParams{Filters: []*dbselectv1.ColumnFilter{filter(colKey, func(f *dbselectv1.ColumnFilter) { f.SetContains("r*k") })}}, []string{"star*key"}, 1},
			"a key named":                 {engine.RowsParams{Filters: []*dbselectv1.ColumnFilter{filter(colKey, func(f *dbselectv1.ColumnFilter) { f.SetEquals("queue") })}}, []string{"queue"}, 1},
			"a key not there":             {engine.RowsParams{Filters: []*dbselectv1.ColumnFilter{filter(colKey, func(f *dbselectv1.ColumnFilter) { f.SetEquals("nothing") })}}, nil, 0},
			"a type":                      {engine.RowsParams{Filters: []*dbselectv1.ColumnFilter{filter(colType, func(f *dbselectv1.ColumnFilter) { f.SetEquals("hash") })}, Sort: []*dbselectv1.SortKey{dbselectv1.SortKey_builder{Column: proto.String(colKey), Descending: proto.Bool(true)}.Build()}}, []string{"user:3", "user:2", "user:1"}, 3},
			"two types":                   {engine.RowsParams{Filters: []*dbselectv1.ColumnFilter{filter(colType, func(f *dbselectv1.ColumnFilter) { f.SetIn(in("set", "zset")) })}, Sort: []*dbselectv1.SortKey{dbselectv1.SortKey_builder{Column: proto.String(colKey)}.Build()}}, []string{"scores", "tags"}, 2},
			"a pattern and a type":        {engine.RowsParams{Where: "*e*", Filters: []*dbselectv1.ColumnFilter{filter(colType, func(f *dbselectv1.ColumnFilter) { f.SetIn(in("string", "list")) })}, Sort: []*dbselectv1.SortKey{dbselectv1.SortKey_builder{Column: proto.String(colKey)}.Build()}}, []string{"expiring", "greeting", "queue", "star*key"}, 4},
			"by size, then by name":       {engine.RowsParams{Where: "[st]*", Sort: []*dbselectv1.SortKey{dbselectv1.SortKey_builder{Column: proto.String(colSize)}.Build(), dbselectv1.SortKey_builder{Column: proto.String(colKey)}.Build()}}, []string{"scores", "tags", "star*key"}, 3},
			"by TTL, none last":           {engine.RowsParams{Where: "user:*", Sort: []*dbselectv1.SortKey{dbselectv1.SortKey_builder{Column: proto.String(colTTL)}.Build(), dbselectv1.SortKey_builder{Column: proto.String(colKey)}.Build()}}, []string{"user:3", "user:1", "user:2"}, 3},
		}
		for name, tc := range tests {
			t.Run(name, func(t *testing.T) {
				p := tc.params
				p.Schema, p.Name, p.Limit = suiteDB, table, 100
				rs, count, err := db.Rows(ctx, p)
				if err != nil {
					t.Fatal(err)
				}
				got := keys(rs)
				if len(p.Sort) == 0 {
					slices.Sort(got)
				}
				if !slices.Equal(got, tc.keys) || count.GetValue() != tc.count || !count.GetExact() {
					t.Errorf("keys %q, count %v", got, count)
				}
				n, err := db.Count(ctx, suiteDB, table, p.Filters, p.Where)
				if err != nil || n != tc.count {
					t.Errorf("Count: %d, %v", n, err)
				}
			})
		}
		t.Run("pages", func(t *testing.T) {
			var seen []string
			for offset := uint64(0); offset < 12; offset += 5 {
				rs, count, err := db.Rows(ctx, engine.RowsParams{Schema: suiteDB, Name: table, Limit: 5, Offset: offset})
				if err != nil {
					t.Fatal(err)
				}
				if count.GetValue() != 12 {
					t.Errorf("count %v", count)
				}
				seen = append(seen, keys(rs)...)
			}
			slices.Sort(seen)
			if len(slices.Compact(slices.Clone(seen))) != 12 || len(seen) != 12 {
				t.Errorf("pages held %q", seen)
			}
		})
		t.Run("a filter on a value", func(t *testing.T) {
			_, _, err := db.Rows(ctx, engine.RowsParams{Schema: suiteDB, Name: table, Limit: 5, Filters: []*dbselectv1.ColumnFilter{filter(colValue, func(f *dbselectv1.ColumnFilter) { f.SetContains("x") })}})
			if qe := describe(err); qe == nil || !strings.Contains(qe.GetMessage(), "name and their type") {
				t.Errorf("%v", err)
			}
		})
		t.Run("distinct types", func(t *testing.T) {
			values, truncated, err := db.DistinctValues(ctx, suiteDB, table, colType, 2)
			if err != nil {
				t.Fatal(err)
			}
			if len(values) != 2 || values[0].GetValue().GetText() != "string" || values[0].GetCount() != 4 || values[1].GetValue().GetText() != "hash" || !truncated {
				t.Errorf("%v, %v", values, truncated)
			}
		})
	})

	t.Run("edit", func(t *testing.T) {
		seed(t, c)
		ed := db.(engine.Editor)
		commit := func(t *testing.T, ch engine.Changes) ([]string, error) {
			t.Helper()
			stmts, err := ed.Plan(ctx, suiteDB, table, ch)
			if err != nil {
				return nil, err
			}
			return engine.Displays(stmts), ed.Apply(ctx, stmts)
		}
		t.Run("a string, its TTL kept", func(t *testing.T) {
			shown, err := commit(t, engine.Changes{Updates: []*dbselectv1.RowUpdate{dbselectv1.RowUpdate_builder{Key: rowKey("expiring"), Changes: []*dbselectv1.CellChange{change(colValue, cell("later on"))}}.Build()}})
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(shown, []string{"SELECT 9", `SET expiring "later on" KEEPTTL`}) {
				t.Errorf("shown %q", shown)
			}
			if v := c.Get(ctx, "expiring").Val(); v != "later on" || c.TTL(ctx, "expiring").Val() <= 0 {
				t.Errorf("value %q, ttl %v", v, c.TTL(ctx, "expiring").Val())
			}
		})
		t.Run("a hash, its expiry kept, renamed", func(t *testing.T) {
			before := c.PExpireTime(ctx, "user:3").Val()
			shown, err := commit(t, engine.Changes{Updates: []*dbselectv1.RowUpdate{dbselectv1.RowUpdate_builder{Key: rowKey("user:3"), Changes: []*dbselectv1.CellChange{
				change(colValue, cell(`{"name": "Grace Hopper", "rank": 7}`)),
				change(colKey, cell("user:4")),
			}}.Build()}})
			if err != nil {
				t.Fatal(err)
			}
			if len(shown) != 5 || shown[1] != "DEL user:3" || shown[2] != `HSET user:3 name "Grace Hopper" rank 7` || !strings.HasPrefix(shown[3], "PEXPIREAT user:3 ") || shown[4] != "RENAMENX user:3 user:4" {
				t.Errorf("shown %q", shown)
			}
			if got := c.HGetAll(ctx, "user:4").Val(); got["name"] != "Grace Hopper" || got["rank"] != "7" || len(got) != 2 {
				t.Errorf("user:4 %v", got)
			}
			if after := c.PExpireTime(ctx, "user:4").Val(); after != before {
				t.Errorf("expiry %v, was %v", after, before)
			}
		})
		t.Run("a TTL set and taken off", func(t *testing.T) {
			if _, err := commit(t, engine.Changes{Updates: []*dbselectv1.RowUpdate{
				dbselectv1.RowUpdate_builder{Key: rowKey("greeting"), Changes: []*dbselectv1.CellChange{change(colTTL, cell("60"))}}.Build(),
				dbselectv1.RowUpdate_builder{Key: rowKey("user:4"), Changes: []*dbselectv1.CellChange{change(colTTL, null())}}.Build(),
			}}); err != nil {
				t.Fatal(err)
			}
			if c.TTL(ctx, "greeting").Val() <= 0 || c.TTL(ctx, "user:4").Val() != -1 {
				t.Errorf("ttls %v and %v", c.TTL(ctx, "greeting").Val(), c.TTL(ctx, "user:4").Val())
			}
		})
		t.Run("inserts of each type, and a delete", func(t *testing.T) {
			insert := func(key, typ, value string) *dbselectv1.NewRow {
				return dbselectv1.NewRow_builder{Values: []*dbselectv1.CellChange{change(colKey, cell(key)), change(colType, cell(typ)), change(colValue, cell(value))}}.Build()
			}
			ttl := insert("new:string", "string", "a b")
			ttl.SetValues(append(ttl.GetValues(), change(colTTL, cell("90")), change(colSize, null())))
			shown, err := commit(t, engine.Changes{
				Deletes: []*dbselectv1.RowKey{rowKey("queue")},
				Inserts: []*dbselectv1.NewRow{
					ttl,
					insert("new:hash", "hash", `{"f": "v", "n": 1.50}`),
					insert("queue", "list", `["x", true, 3]`),
					insert("new:set", "set", `["m", "m", "n"]`),
					insert("new:zset", "zset", `{"low": "-inf", "mid": 0.5}`),
					insert("new:stream", "stream", `[{"id": "5-1", "fields": {"a": "b"}}, {"fields": {"c": "d"}}]`),
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			if shown[1] != "DEL queue" || shown[2] != `SET new:string "a b"` || shown[3] != "EXPIRE new:string 90" || shown[5] != "RPUSH queue x true 3" {
				t.Errorf("shown %q", shown)
			}
			if got := c.LRange(ctx, "queue", 0, -1).Val(); !slices.Equal(got, []string{"x", "true", "3"}) {
				t.Errorf("queue %q", got)
			}
			if got := c.HGet(ctx, "new:hash", "n").Val(); got != "1.50" {
				t.Errorf("a number kept as written: %q", got)
			}
			if got := c.SCard(ctx, "new:set").Val(); got != 2 {
				t.Errorf("set %d", got)
			}
			if got := c.ZScore(ctx, "new:zset", "low").Val(); got > -1e300 {
				t.Errorf("score %v", got)
			}
			if got := c.XLen(ctx, "new:stream").Val(); got != 2 {
				t.Errorf("stream %d", got)
			}
		})
		refusals := map[string]struct {
			changes engine.Changes
			says    string
		}{
			"a key gone":              {engine.Changes{Deletes: []*dbselectv1.RowKey{rowKey("greeting"), rowKey("nothing")}}, "found no key nothing"},
			"a key taken":             {engine.Changes{Inserts: []*dbselectv1.NewRow{dbselectv1.NewRow_builder{Values: []*dbselectv1.CellChange{change(colKey, cell("greeting")), change(colValue, cell("x"))}}.Build()}}, "exists already"},
			"a name taken":            {engine.Changes{Updates: []*dbselectv1.RowUpdate{dbselectv1.RowUpdate_builder{Key: rowKey("tags"), Changes: []*dbselectv1.CellChange{change(colKey, cell("greeting"))}}.Build()}}, "exists already"},
			"a value past a browse's": {engine.Changes{Updates: []*dbselectv1.RowUpdate{dbselectv1.RowUpdate_builder{Key: rowKey("long"), Changes: []*dbselectv1.CellChange{change(colValue, cell(`["a"]`))}}.Build()}}, "more than a browse shows"},
			"bytes":                   {engine.Changes{Updates: []*dbselectv1.RowUpdate{dbselectv1.RowUpdate_builder{Key: rowKey("binary"), Changes: []*dbselectv1.CellChange{change(colValue, cell("text"))}}.Build()}}, "not text"},
			"a stream":                {engine.Changes{Updates: []*dbselectv1.RowUpdate{dbselectv1.RowUpdate_builder{Key: rowKey("events"), Changes: []*dbselectv1.CellChange{change(colValue, cell("[]"))}}.Build()}}, "XADD"},
			"a type":                  {engine.Changes{Updates: []*dbselectv1.RowUpdate{dbselectv1.RowUpdate_builder{Key: rowKey("tags"), Changes: []*dbselectv1.CellChange{change(colType, cell("list"))}}.Build()}}, "type"},
			"an empty hash":           {engine.Changes{Updates: []*dbselectv1.RowUpdate{dbselectv1.RowUpdate_builder{Key: rowKey("user:1"), Changes: []*dbselectv1.CellChange{change(colValue, cell("{}"))}}.Build()}}, "no empty hash"},
			"a TTL of 0":              {engine.Changes{Updates: []*dbselectv1.RowUpdate{dbselectv1.RowUpdate_builder{Key: rowKey("tags"), Changes: []*dbselectv1.CellChange{change(colTTL, cell("0"))}}.Build()}}, "from 1"},
		}
		for name, tc := range refusals {
			t.Run(name, func(t *testing.T) {
				before := c.DBSize(ctx).Val()
				_, err := commit(t, tc.changes)
				if qe := describe(err); qe == nil || !strings.Contains(qe.GetMessage(), tc.says) {
					t.Errorf("%v", err)
				}
				if c.DBSize(ctx).Val() != before || c.Exists(ctx, "greeting").Val() != 1 {
					t.Error("a refused commit changed keys")
				}
			})
		}
		t.Run("a key changed under the commit", func(t *testing.T) {
			stmts, err := ed.Plan(ctx, suiteDB, table, engine.Changes{Updates: []*dbselectv1.RowUpdate{dbselectv1.RowUpdate_builder{Key: rowKey("tags"), Changes: []*dbselectv1.CellChange{change(colKey, cell("renamed"))}}.Build()}})
			if err != nil {
				t.Fatal(err)
			}
			c.Del(ctx, "tags")
			err = ed.Apply(ctx, stmts)
			if qe := describe(err); qe == nil || !strings.Contains(qe.GetMessage(), "found no key tags") || c.Exists(ctx, "renamed").Val() != 0 {
				t.Errorf("%v", err)
			}
		})
	})

	t.Run("console", func(t *testing.T) {
		seed(t, c)
		console, err := db.Console(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer console.Close()
		var events []*dbselectv1.ExecuteQueryResponse
		run := func(t *testing.T, sql string, p engine.ExecParams) []*dbselectv1.ExecuteQueryResponse {
			t.Helper()
			events = nil
			p.SQL, p.MaxRows = sql, 1000
			if err := console.Execute(ctx, p, func(e *dbselectv1.ExecuteQueryResponse) error { events = append(events, e); return nil }); err != nil {
				t.Fatal(err)
			}
			return events
		}
		table := func(events []*dbselectv1.ExecuteQueryResponse, index uint32) ([]string, [][]string, *dbselectv1.QueryError) {
			var cols []string
			var rows [][]string
			for _, e := range events {
				switch {
				case e.HasColumns() && e.GetColumns().GetIndex() == index:
					for _, c := range e.GetColumns().GetColumns() {
						cols = append(cols, c.GetName())
					}
				case e.HasRows() && e.GetRows().GetIndex() == index:
					for _, r := range e.GetRows().GetRows() {
						var row []string
						for _, c := range r.GetCells() {
							row = append(row, c.GetText())
						}
						rows = append(rows, row)
					}
				case e.HasFailed() && e.GetFailed().GetIndex() == index:
					return nil, nil, e.GetFailed().GetError()
				}
			}
			return cols, rows, nil
		}
		t.Run("replies as tables", func(t *testing.T) {
			got := run(t, "SELECT 9\n\n# a comment\nHGETALL user:1\nZRANGE scores 0 -1 WITHSCORES\nGET greeting\nGET nothing\nLRANGE queue 0 -1\nINFO server", engine.ExecParams{})
			tests := map[uint32]struct {
				cols []string
				rows [][]string
			}{
				1: {[]string{"field", "value"}, [][]string{{"age", "36"}, {"name", "Ada"}}},
				2: {[]string{"1", "2"}, [][]string{{"a", "1"}, {"b", "2.5"}}},
				3: {[]string{"value"}, [][]string{{"hello world"}}},
				4: {[]string{"value"}, [][]string{{""}}},
				5: {[]string{"value"}, [][]string{{"a"}, {"b"}, {"a"}}},
			}
			for index, tc := range tests {
				cols, rows, qe := table(got, index)
				if qe != nil || !slices.Equal(cols, tc.cols) || !slices.EqualFunc(rows, tc.rows, slices.Equal) {
					t.Errorf("%d: %q %q %v", index, cols, rows, qe)
				}
			}
			if cols, rows, _ := table(got, 6); !slices.Equal(cols, []string{"section", "field", "value"}) || len(rows) < 5 || rows[0][0] != "Server" {
				t.Errorf("INFO: %q %q", cols, rows)
			}
			if started := got[0].GetStarted(); started.GetOffset() != 0 || started.GetLength() != 8 {
				t.Errorf("started %v", started)
			}
		})
		t.Run("SELECT stays on the console", func(t *testing.T) {
			run(t, "SELECT 9", engine.ExecParams{})
			_, rows, _ := table(run(t, "DBSIZE", engine.ExecParams{}), 0)
			if len(rows) != 1 || rows[0][0] != "12" {
				t.Errorf("DBSIZE %q", rows)
			}
		})
		t.Run("refusals", func(t *testing.T) {
			tests := map[string]struct {
				sql, code, says string
			}{
				"a wrong type":  {"LPUSH greeting x", "WRONGTYPE", ""},
				"an unknown":    {"NOSUCHCOMMAND", "ERR", "unknown command"},
				"quotes":        {`GET "open`, "", "unbalanced quotes"},
				"a subscribe":   {"SUBSCRIBE news", "", "redis-cli"},
				"after a fault": {"GET nothing\nNOSUCHCOMMAND\nSET after 1", "ERR", ""},
			}
			for name, tc := range tests {
				t.Run(name, func(t *testing.T) {
					got := run(t, tc.sql, engine.ExecParams{})
					index := uint32(strings.Count(tc.sql, "\n"))
					if name == "after a fault" {
						index = 1
					}
					_, _, qe := table(got, index)
					if qe == nil || qe.GetCode() != tc.code || !strings.Contains(qe.GetMessage(), tc.says) {
						t.Errorf("%v", qe)
					}
				})
			}
			if c.Exists(ctx, "after").Val() != 0 {
				t.Error("a command after a refused one ran")
			}
		})
		t.Run("a confirm before writes", func(t *testing.T) {
			var refused *engine.WritesNeedConfirming
			err := console.Execute(ctx, engine.ExecParams{SQL: "GET greeting\nSET confirmed 1\nINFO server\nDEL confirmed", MaxRows: 10, ConfirmWrites: true}, func(*dbselectv1.ExecuteQueryResponse) error {
				t.Error("a refused run sent an event")
				return nil
			})
			if !errors.As(err, &refused) {
				t.Fatalf("err %v", err)
			}
			var lines []string
			for _, s := range refused.Statements {
				lines = append(lines, s.SQL)
			}
			if !slices.Equal(lines, []string{"SET confirmed 1", "DEL confirmed"}) || c.Exists(ctx, "confirmed").Val() != 0 {
				t.Errorf("refused %q", lines)
			}
			if _, rows, qe := table(run(t, "GET greeting\nDBSIZE", engine.ExecParams{ConfirmWrites: true}), 1); qe != nil || len(rows) != 1 {
				t.Errorf("reads asked: %q %v", rows, qe)
			}
		})
		t.Run("the server's own flags", func(t *testing.T) {
			reply, err := c.Do(ctx, "COMMAND").Slice()
			if err != nil {
				t.Fatal(err)
			}
			var walk func(entries []any)
			walk = func(entries []any) {
				for _, e := range entries {
					entry := e.([]any)
					name := strings.ToUpper(strings.ReplaceAll(entry[0].(string), "|", " "))
					var flags []string
					for _, f := range entry[2].([]any) {
						flags = append(flags, f.(string))
					}
					var subcommands []any
					if len(entry) > 9 {
						subcommands, _ = entry[9].([]any)
					}
					walk(subcommands)
					plumbing := strings.HasPrefix(name, "_") || strings.HasPrefix(name, "SEARCH.") || strings.HasPrefix(name, "TIMESERIES.")
					switch {
					case slices.Contains(flags, "write") && reads(name):
						t.Errorf("%s is flagged write, and the console takes it for a read", name)
					case slices.Contains(flags, "readonly") && !slices.Contains(flags, "write") && len(subcommands) == 0 && !plumbing && !reads(name):
						t.Errorf("%s is flagged readonly, and the console asks before it", name)
					}
				}
			}
			walk(reply)
		})
		t.Run("the cursor's line", func(t *testing.T) {
			cursor := len("GET greeting\nLRANGE ")
			got := run(t, "GET greeting\nLRANGE queue 0 -1\nGET expiring", engine.ExecParams{Cursor: &cursor})
			if _, rows, _ := table(got, 0); len(rows) != 3 {
				t.Errorf("ran %q", rows)
			}
		})
		t.Run("a count limit", func(t *testing.T) {
			got := run(t, "LRANGE long 0 -1", engine.ExecParams{CountLimit: 100})
			done := got[len(got)-2].GetDone()
			if done.GetRowCount() != 100 || !done.GetRowCountCapped() {
				t.Errorf("done %v", done)
			}
		})
		t.Run("a cancel closes the connection", func(t *testing.T) {
			blocked, err := db.Console(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer blocked.Close()
			go func() {
				time.Sleep(300 * time.Millisecond)
				db.Cancel("blocked")
			}()
			var done *dbselectv1.QueryDone
			err = blocked.Execute(ctx, engine.ExecParams{QueryID: "blocked", SQL: "BLPOP nothing 10"}, func(e *dbselectv1.ExecuteQueryResponse) error {
				if e.HasFinished() {
					done = e.GetFinished()
				}
				return nil
			})
			if err != nil || !done.GetCancelled() || !blocked.Lost() {
				t.Errorf("err %v, done %v, lost %v", err, done, blocked.Lost())
			}
			if err := blocked.Execute(ctx, engine.ExecParams{SQL: "PING"}, func(*dbselectv1.ExecuteQueryResponse) error { return nil }); !errors.Is(err, engine.ErrConnectionLost) {
				t.Errorf("a run after: %v", err)
			}
		})
		t.Run("a connection ended", func(t *testing.T) {
			ended, err := db.Console(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer ended.Close()
			var id string
			err = ended.Execute(ctx, engine.ExecParams{SQL: "CLIENT ID", MaxRows: 1}, func(e *dbselectv1.ExecuteQueryResponse) error {
				if e.HasRows() {
					id = e.GetRows().GetRows()[0].GetCells()[0].GetText()
				}
				return nil
			})
			pid, _ := strconv.ParseInt(id, 10, 64)
			if err != nil || pid == 0 {
				t.Fatalf("CLIENT ID: %q, %v", id, err)
			}
			if err := d.Terminate(ctx, engine.Session{PID: pid}); err != nil {
				t.Fatal(err)
			}
			err = ended.Execute(ctx, engine.ExecParams{SQL: "PING"}, func(*dbselectv1.ExecuteQueryResponse) error { return nil })
			if !errors.Is(err, engine.ErrConnectionLost) || !ended.Lost() {
				t.Errorf("%v, lost %v", err, ended.Lost())
			}
		})
	})

	t.Run("activity", func(t *testing.T) {
		listed, err := d.Activity(ctx)
		sessions := listed.Backends
		if err != nil {
			t.Fatal(err)
		}
		self := slices.IndexFunc(sessions, func(s *dbselectv1.BackendActivity) bool { return s.GetIsSelf() })
		if self < 0 || sessions[self].GetApplicationName() != "dbselect-test" || !sessions[self].GetClient() {
			t.Fatalf("sessions %v", sessions)
		}
		if err := d.Terminate(ctx, engine.Session{PID: 1 << 40}); describe(err) == nil {
			t.Errorf("a client never connected: %v", err)
		}
	})

	t.Run("read-only login", func(t *testing.T) {
		seed(t, c)
		enginetest.Login(t, enginetest.Logins{
			Scripter: db,
			Admin:    db,
			Open: func(t *testing.T, username, password string) engine.DB {
				return open(t, engine.Params{Host: "localhost", Port: portOf(url), Username: username, Password: password, Database: suiteDB})
			},
			Username: "dbselect_ai",
			Drop:     []string{"ACL DELUSER dbselect_ai"},
			Read:     "HGETALL user:1",
			Refused:  []string{"SET greeting x", "DEL greeting", "FLUSHDB", "CONFIG SET maxmemory 1", "CONFIG GET requirepass", "ACL SETUSER dbselect_ai on"},
		})
	})

	t.Run("TLS and a tunnel", func(t *testing.T) {
		if want != dbselectv1.Engine_ENGINE_REDIS {
			t.Skip("Redis's suite holds TLS")
		}
		for _, mode := range []string{"require", "verify"} {
			t.Run(mode, func(t *testing.T) {
				db := open(t, engine.Params{Host: "localhost", Port: 6390, Username: "dbselect", Password: "dbselect", TLSMode: mode})
				if _, err := db.Catalog(ctx, false); err != nil {
					t.Error(err)
				}
			})
		}
		t.Run("verify by a name the certificate lacks", func(t *testing.T) {
			_, err := Driver{}.Open(ctx, engine.Params{Host: "127.0.0.2", Port: 6390, Username: "dbselect", Password: "dbselect", TLSMode: "verify", ConnectTimeout: 5 * time.Second})
			if err == nil {
				t.Error("opened")
			}
		})
		t.Run("rediss", func(t *testing.T) {
			db := open(t, engine.Params{URL: "rediss://dbselect:dbselect@localhost:6390/" + suiteDB})
			if db.Info().Engine != dbselectv1.Engine_ENGINE_REDIS {
				t.Error(db.Info())
			}
		})
		tunnels, ssh, server := enginetest.Tunnel(t)
		before := server.Forwards()
		db, err := Driver{Tunnels: tunnels}.Open(ctx, engine.Params{Host: "localhost", Port: 6390, Username: "dbselect", Password: "dbselect", TLSMode: "verify", SSH: ssh, PoolSize: 2, ConnectTimeout: 10 * time.Second})
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		console, err := db.Console(ctx)
		if err != nil {
			t.Fatal(err)
		}
		console.Close()
		if server.Forwards() == before {
			t.Error("nothing went through the tunnel")
		}
	})
}

func portOf(url string) uint32 {
	_, rest, _ := strings.Cut(url, "@")
	host, _, _ := strings.Cut(rest, "/")
	_, port, _ := strings.Cut(host, ":")
	n, _ := strconv.Atoi(port)
	return uint32(n)
}
