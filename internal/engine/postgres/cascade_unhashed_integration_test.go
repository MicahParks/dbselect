package postgres

import (
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// TestCascadeUnhashed deletes a row of a table that references itself by a key whose type has no hash, which a recursive
// UNION needs: the row's tree goes, a cycle in it included, and the rest stays.
func TestCascadeUnhashed(t *testing.T) {
	kinds := map[string]struct {
		of                         string
		root, child, last, another string
	}{
		"ltree":  {"ext.ltree", "a", "a.b", "a.b.c", "z"},
		"domain": {`ext."Path Of"`, "a", "a.b", "a.b.c", "z"},
		"money":  {"money", "1234.56", "2.00", "3.10", "9.99"},
		"bit":    {"bit(3)", "100", "010", "001", "111"},
		"varbit": {"varbit", "1", "01", "001", "1111"},
	}
	eachServer(t, func(t *testing.T, url string) {
		sessionless(t, url)
		db := openDB(t, ownDatabase(t, url, "cascade_unhashed"))
		enginetest.ExecCommitted(t, db, "CREATE SCHEMA ext", "CREATE EXTENSION ltree SCHEMA ext", `CREATE DOMAIN ext."Path Of" AS ext.ltree`)
		for name, k := range kinds {
			for shape, sql := range map[string][]string{
				"alone": {"CREATE TABLE tree (id " + k.of + " PRIMARY KEY, up " + k.of + " REFERENCES tree)"},
				"beside a number": {"CREATE TABLE tree (n INT DEFAULT 1, id " + k.of + ", up " + k.of + ", PRIMARY KEY (n, id), UNIQUE (id), FOREIGN KEY (n, up) REFERENCES tree, " +
					"FOREIGN KEY (up) REFERENCES tree (id))"},
			} {
				t.Run(name+" "+shape, func(t *testing.T) {
					quoted := func(id string) string { return engine.Literal(id) + "::" + k.of }
					enginetest.ExecCommitted(t, db, append([]string{"DROP TABLE IF EXISTS leaf, tree"}, append(sql,
						"CREATE TABLE leaf (id INT PRIMARY KEY, of "+k.of+" REFERENCES tree (id))",
						"INSERT INTO tree (id, up) VALUES ("+quoted(k.root)+", NULL), ("+quoted(k.child)+", "+quoted(k.root)+"), ("+quoted(k.last)+", "+quoted(k.child)+"), ("+quoted(k.another)+", NULL)",
						"UPDATE tree SET up = "+quoted(k.last)+" WHERE id::text = ("+quoted(k.root)+")::text",
						"INSERT INTO leaf VALUES (1, "+quoted(k.last)+"), (2, "+quoted(k.another)+")")...)...)
					var id string
					if err := db.pool.QueryRow(t.Context(), "SELECT id::text FROM public.tree WHERE id::text = ("+quoted(k.root)+")::text").Scan(&id); err != nil {
						t.Fatal(err)
					}
					row := key(id)
					if shape != "alone" {
						row = dbselectv1.RowKey_builder{Cells: []*dbselectv1.Cell{cell("1"), cell(id)}}.Build()
					}
					preview, err := db.PreviewDelete(t.Context(), "public", "tree", []*dbselectv1.RowKey{row})
					if err != nil {
						t.Fatal(err)
					}
					if len(preview) != 2 || preview[0].GetRowCount() != 3 || preview[1].GetRowCount() != 1 {
						t.Errorf("the delete would reach %v", preview)
					}
					if n, _, _, err := db.ApplyCascade(t.Context(), "public", "tree", engine.Changes{Deletes: []*dbselectv1.RowKey{row}}); err != nil || n != 4 {
						t.Errorf("deleted %d rows: %v", n, err)
					}
					var trees, leaves int
					if err := db.pool.QueryRow(t.Context(), "SELECT (SELECT count(*) FROM public.tree), (SELECT count(*) FROM public.leaf)").Scan(&trees, &leaves); err != nil || trees != 1 || leaves != 1 {
						t.Errorf("%d and %d rows stay: %v", trees, leaves, err)
					}
				})
			}
		}
	})
}
