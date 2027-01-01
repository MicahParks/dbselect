package enginetest

import (
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// KeysAlike deletes, with what references them, the rows of a table whose one key column holds values of several types.
// Two rows are shown with the key shared, for one of which the other must not go too, and one with alone.
func KeysAlike(t *testing.T, db engine.DB, schema, table, shared, alone string) {
	t.Helper()
	editor := db.(engine.CascadeDeleter)
	count := func() uint64 {
		t.Helper()
		_, n, err := db.Rows(t.Context(), engine.RowsParams{Schema: schema, Name: table, Limit: 10})
		if err != nil {
			t.Fatal(err)
		}
		return n.GetValue()
	}
	key := func(texts ...string) []*dbselectv1.RowKey {
		out := make([]*dbselectv1.RowKey, len(texts))
		for i, text := range texts {
			out[i] = dbselectv1.RowKey_builder{Cells: []*dbselectv1.Cell{engine.CellOf([]byte(text))}}.Build()
		}
		return out
	}
	before := count()
	stmts, err := db.(engine.Editor).Plan(t.Context(), schema, table, engine.Changes{Deletes: key(shared)})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.(engine.Editor).Apply(t.Context(), stmts); err == nil {
		t.Error("a delete of one row ran for two")
	}
	for name, keys := range map[string][]*dbselectv1.RowKey{"one": key(shared), "beside another": key(alone, shared)} {
		if _, err := editor.PreviewDelete(t.Context(), schema, table, keys); err == nil || !strings.Contains(err.Error(), "shown alike") {
			t.Errorf("%s: a preview of two rows for one: %v", name, err)
		}
		n, _, _, err := editor.ApplyCascade(t.Context(), schema, table, engine.Changes{Deletes: keys})
		if err == nil {
			t.Errorf("%s: %d rows were deleted for %d keys", name, n, len(keys))
		}
	}
	if left := count(); left != before {
		t.Fatalf("%d rows of %d are left", left, before)
	}
	if n, _, _, err := editor.ApplyCascade(t.Context(), schema, table, engine.Changes{Deletes: key(alone)}); err != nil || n != 1 || count() != before-1 {
		t.Errorf("the row whose key is its own: %d deleted, %v", n, err)
	}
}
