package convert_test

import (
	"testing"

	"github.com/MicahParks/dbselect/internal/convert"
	"github.com/MicahParks/dbselect/internal/engine"
)

// The rows a foreign key leaves without a parent are counted among those the conditions choose, on both sides of it.
func TestOrphansChosen(t *testing.T) {
	source, target := file.place(t, "source"), file.place(t, "target")
	source.run(t,
		"CREATE TABLE {s}.a (id INTEGER PRIMARY KEY)", "INSERT INTO {s}.a VALUES (1), (2)",
		"CREATE TABLE {s}.b (id INTEGER PRIMARY KEY, a INTEGER REFERENCES a (id))")
	// A load checks no foreign key.
	load, err := source.db.BulkLoad(t.Context(), source.schema, "b", []engine.DataColumn{{Name: "id"}, {Name: "a"}})
	if err != nil {
		t.Fatal(err)
	}
	defer load.Rollback()
	one, two, three, four, nine := []byte("1"), []byte("2"), []byte("3"), []byte("4"), []byte("9")
	if err := load.Load(t.Context(), [][][]byte{{one, one}, {two, nine}, {three, two}, {four, nil}}); err != nil {
		t.Fatal(err)
	}
	if err := load.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	for name, test := range map[string]struct {
		parents, children string
		want              uint64
	}{
		"all":      {want: 1},
		"children": {children: "b.id <> 2 -- the lost one"},
		"parents":  {parents: "id = 1", want: 2},
		"both":     {parents: "a.id = 1", children: "id <> 2", want: 1},
	} {
		t.Run(name, func(t *testing.T) {
			plan := planned(t, source, target, convert.Spec{Tables: []convert.TableSpec{{Source: "a", Where: test.parents}, {Source: "b", Where: test.children}}})
			var got uint64
			if err := plan.Check(t.Context(), []int{0, 1}, func(int, uint64) {}, func(_ int, c *convert.Checked) error {
				if c.Err != nil {
					t.Error(c.Err)
				}
				for _, f := range c.Findings {
					if f.Issue == convert.IssueOrphan {
						got += f.Rows
					}
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if got != test.want {
				t.Errorf("%d rows reference none, want %d", got, test.want)
			}
		})
	}
}
