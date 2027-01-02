package redis

import (
	"os"
	"slices"
	"strings"
	"testing"

	goredis "github.com/redis/go-redis/v9"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// namesDB is the logical database TestKeyNames empties.
const namesDB = "11"

// TestKeyNames changes keys whose names hold what a guard, a line of text, could be cut at, beside a key of each name
// that a cut would reach.
func TestKeyNames(t *testing.T) {
	ctx := t.Context()
	url := os.Getenv("DBSELECT_TEST_REDIS_URL")
	if url == "" {
		t.Skip("DBSELECT_TEST_REDIS_URL is not set")
	}
	db := open(t, engine.Params{URL: at(url, namesDB)})
	opts, err := goredis.ParseURL(at(url, namesDB))
	if err != nil {
		t.Fatal(err)
	}
	c := goredis.NewClient(opts)
	t.Cleanup(func() {
		_ = c.FlushDB(t.Context()).Err()
		_ = c.Close()
	})
	commit := func(ch engine.Changes) error {
		stmts, err := db.(engine.Editor).Plan(ctx, namesDB, table, ch)
		if err != nil {
			return err
		}
		return db.(engine.Editor).Apply(ctx, stmts)
	}
	names := []string{
		"a\nb", "a\n", "\na", "a\r\nb", "a\n\nb", "a\nexists b", "a b", " a", "a ", "\ta\t", "a\x00b", "\x00", `a"b`, `"a"`, "a'b", `a\b`, `a\`, `a\nb`, `\x61`,
		"#a", "", "é", "\u2028", "\ufeffa", "\ufffd", "a\x7f", "SELECT 1;\nDROP",
	}
	for _, name := range names {
		t.Run(quote(name), func(t *testing.T) {
			pipe := c.Pipeline()
			pipe.FlushDB(ctx)
			for _, near := range []string{"a", "b", "ab", "x"} {
				pipe.Set(ctx, near, "near", 0)
			}
			pipe.Set(ctx, name, "before", 0)
			if _, err := pipe.Exec(ctx); err != nil {
				t.Fatal(err)
			}
			rs, _, err := db.Rows(ctx, engine.RowsParams{Schema: namesDB, Name: table, Limit: 100})
			if err != nil {
				t.Fatal(err)
			}
			if rowOf(rs, name) == nil {
				t.Fatalf("shown as none of %q", keys(rs))
			}
			to := name + "\n2"
			if err := commit(engine.Changes{Updates: []*dbselectv1.RowUpdate{dbselectv1.RowUpdate_builder{Key: rowKey(name), Changes: []*dbselectv1.CellChange{
				change(colValue, cell("after")), change(colKey, cell(to)),
			}}.Build()}}); err != nil {
				t.Fatal(err)
			}
			if got := c.Get(ctx, to).Val(); got != "after" || c.Exists(ctx, name).Val() != 0 {
				t.Errorf("renamed, it holds %q", got)
			}
			insert := engine.Changes{Inserts: []*dbselectv1.NewRow{dbselectv1.NewRow_builder{Values: []*dbselectv1.CellChange{change(colKey, cell(to)), change(colValue, cell("again"))}}.Build()}}
			if err := commit(insert); err == nil || !strings.Contains(err.Error(), "exists already") {
				t.Errorf("an insert of a key that is there: %v", err)
			}
			if err := commit(engine.Changes{Deletes: []*dbselectv1.RowKey{rowKey(to)}}); err != nil {
				t.Fatal(err)
			}
			if err := commit(insert); err != nil {
				t.Error(err)
			}
			if got := c.Get(ctx, to).Val(); got != "again" {
				t.Errorf("made again, it holds %q", got)
			}
			for _, near := range []string{"a", "b", "ab", "x"} {
				if got := c.Get(ctx, near).Val(); got != "near" {
					t.Errorf("%s holds %q", near, got)
				}
			}
		})
	}

	t.Run("bytes that are not text", func(t *testing.T) {
		binary, shown := "\xff\x00", `\xff00`
		pipe := c.Pipeline()
		pipe.FlushDB(ctx)
		pipe.Set(ctx, binary, "the bytes'", 0)
		if _, err := pipe.Exec(ctx); err != nil {
			t.Fatal(err)
		}
		change := engine.Changes{Updates: []*dbselectv1.RowUpdate{dbselectv1.RowUpdate_builder{Key: rowKey(shown), Changes: []*dbselectv1.CellChange{change(colValue, cell("x"))}}.Build()}}
		drop := engine.Changes{Deletes: []*dbselectv1.RowKey{rowKey(shown)}}
		found := func() []string {
			rs, _, err := db.Rows(ctx, engine.RowsParams{Schema: namesDB, Name: table, Limit: 100, Filters: []*dbselectv1.ColumnFilter{
				dbselectv1.ColumnFilter_builder{Column: proto.String(colKey), Equals: proto.String(shown)}.Build(),
			}})
			if err != nil {
				t.Fatal(err)
			}
			return keys(rs)
		}
		if got := found(); !slices.Equal(got, []string{shown}) {
			t.Errorf("a filter on its name shows %q", got)
		}
		// A key whose name is the text the other is shown as: neither change may reach it for the other.
		for _, beside := range []bool{false, true} {
			if beside {
				c.Set(ctx, shown, "the text's", 0)
			}
			for _, ch := range []engine.Changes{change, drop} {
				if err := commit(ch); err == nil || !strings.Contains(err.Error(), "bytes that are not text") {
					t.Errorf("beside %v: %v", beside, err)
				}
			}
			if c.Get(ctx, binary).Val() != "the bytes'" || beside && c.Get(ctx, shown).Val() != "the text's" {
				t.Errorf("beside %v: a key changed", beside)
			}
		}
		c.Del(ctx, binary)
		if err := commit(drop); err != nil || c.Exists(ctx, shown).Val() != 0 {
			t.Errorf("the text's own: %v", err)
		}
	})
}
