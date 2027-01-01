package enginetest

import (
	"context"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// Narrow is a database open on a pool of one connection.
type Narrow struct {
	DB     engine.DB
	Schema string
	// Fold names a table or a column its unquoted name makes. Nil keeps the name as written.
	Fold func(string) string
	// Tables makes one_parents (id INT PRIMARY KEY, name VARCHAR(20)) and one_children (id INT PRIMARY KEY,
	// parent_id INT), which references it, where the engine writes them otherwise. Drop drops both, where they are.
	Tables, Drop []string
}

// OneConnection uses a table on a pool of one connection. A call that holds a connection and asks the pool for a
// second waits for itself there, as it may on a larger pool whose connections are all held by such calls.
func OneConnection(t *testing.T, n Narrow) {
	const bound = 20 * time.Second
	fold := func(s string) string {
		if n.Fold == nil {
			return s
		}
		return n.Fold(s)
	}
	if n.Tables == nil {
		n.Tables = []string{
			"CREATE TABLE one_parents (id INT NOT NULL PRIMARY KEY, name VARCHAR(20))",
			"CREATE TABLE one_children (id INT NOT NULL PRIMARY KEY, parent_id INT, FOREIGN KEY (parent_id) REFERENCES one_parents (id))",
		}
	}
	if n.Drop == nil {
		n.Drop = []string{"DROP TABLE one_children", "DROP TABLE one_parents"}
	}
	Try(t, n.DB, n.Drop...)
	for _, statement := range append(n.Tables, "INSERT INTO one_parents VALUES (1, 'a')", "INSERT INTO one_parents VALUES (2, 'b')", "INSERT INTO one_children VALUES (1, 2)") {
		ExecCommitted(t, n.DB, statement)
	}
	defer Try(t, n.DB, n.Drop...)
	parents, id, name := fold("one_parents"), fold("id"), fold("name")
	cell := func(text string) *dbselectv1.Cell { return dbselectv1.Cell_builder{Text: proto.String(text)}.Build() }
	key := func(text string) *dbselectv1.RowKey {
		return dbselectv1.RowKey_builder{Cells: []*dbselectv1.Cell{cell(text)}}.Build()
	}
	within := func(what string, call func(ctx context.Context) error) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), bound)
		defer cancel()
		if err := call(ctx); err != nil {
			t.Errorf("%s: %v", what, err)
		}
	}
	within("the rows", func(ctx context.Context) error {
		_, _, err := n.DB.Rows(ctx, engine.RowsParams{Schema: n.Schema, Name: parents, Limit: 10, ExactCountThreshold: 1000})
		return err
	})
	within("the count", func(ctx context.Context) error {
		_, err := n.DB.Count(ctx, n.Schema, parents, nil, "")
		return err
	})
	within("a column's values", func(ctx context.Context) error {
		_, _, err := n.DB.DistinctValues(ctx, n.Schema, parents, name, 10)
		return err
	})
	within("the catalog", func(ctx context.Context) error {
		_, err := n.DB.Catalog(ctx, false)
		return err
	})
	within("the table", func(ctx context.Context) error {
		_, err := n.DB.Relation(ctx, n.Schema, parents)
		return err
	})
	if importer, ok := n.DB.(engine.Importer); ok {
		within("an import", func(ctx context.Context) error {
			im, err := importer.BeginImport(ctx, n.Schema, parents, []string{id, name})
			if err != nil {
				return err
			}
			defer im.Rollback()
			if err := im.Insert(ctx, []*dbselectv1.Row{dbselectv1.Row_builder{Cells: []*dbselectv1.Cell{cell("3"), cell("c")}}.Build()}); err != nil {
				return err
			}
			return im.Commit(ctx)
		})
	}
	changes := engine.Changes{Inserts: []*dbselectv1.NewRow{dbselectv1.NewRow_builder{Values: []*dbselectv1.CellChange{
		dbselectv1.CellChange_builder{Column: &id, Value: cell("4")}.Build(),
		dbselectv1.CellChange_builder{Column: &name, Value: cell("d")}.Build(),
	}}.Build()}}
	if editor, ok := n.DB.(engine.Editor); ok {
		within("a commit", func(ctx context.Context) error {
			stmts, err := editor.Plan(ctx, n.Schema, parents, changes)
			if err != nil {
				return err
			}
			return editor.Apply(ctx, stmts)
		})
	}
	if deleter, ok := n.DB.(engine.CascadeDeleter); ok {
		within("a cascade's preview", func(ctx context.Context) error {
			_, err := deleter.PreviewDelete(ctx, n.Schema, parents, []*dbselectv1.RowKey{key("2")})
			return err
		})
		within("a cascade", func(ctx context.Context) error {
			_, _, _, err := deleter.ApplyCascade(ctx, n.Schema, parents, engine.Changes{Deletes: []*dbselectv1.RowKey{key("2")}})
			return err
		})
	}
	if planner, ok := n.DB.(engine.QueryPlanner); ok {
		within("indexes suggested", func(ctx context.Context) error {
			query := engine.PlannedQuery{QueryStatistic: dbselectv1.QueryStatistic_builder{Query: new("SELECT * FROM one_children WHERE parent_id = 2")}.Build(), Typed: true}
			if _, err := engine.SuggestIndexes(ctx, n.DB, planner, []engine.PlannedQuery{query}, func(int) {}); err != nil {
				return err
			}
			_, err := planner.ColumnFacts(ctx, map[engine.TableName][]string{{Schema: n.Schema, Name: fold("one_children")}: {fold("parent_id")}})
			return err
		})
	}
	if reporter, ok := n.DB.(engine.IndexReporter); ok {
		within("the indexes", func(ctx context.Context) error {
			_, err := reporter.IndexFacts(ctx, []string{n.Schema}, func(dbselectv1.IndexReportStep) {})
			return err
		})
	}
}
