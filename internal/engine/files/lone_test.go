package files

import (
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// TestLoneExport has Cancel find an export of a dump and of a backup while it runs, and not after.
func TestLoneExport(t *testing.T) {
	for name, tt := range map[string]struct {
		db    engine.DB
		whole engine.RowsParams
	}{
		"dump":   {openText(t, "CREATE TABLE public.a (id integer);\nCOPY public.a (id) FROM stdin;\n1\n2\n\\.\n"), engine.RowsParams{Schema: "public", Name: "a"}},
		"backup": {openShop(t), engine.RowsParams{Schema: "sales", Name: "orders"}},
	} {
		filtered := tt.whole
		filtered.Where = "id > 0"
		for how, p := range map[string]engine.RowsParams{"whole": tt.whole, "filtered": filtered} {
			t.Run(name+" "+how, func(t *testing.T) {
				found := false
				_ = tt.db.(engine.RowExporter).ExportRows(t.Context(), "e", p, func([]*dbselectv1.ResultColumn, []*dbselectv1.Row) error {
					found = tt.db.Cancel("e")
					return nil
				})
				if !found {
					t.Error("an export that runs cannot be cancelled")
				}
				if tt.db.Cancel("e") {
					t.Error("an export that ended can be cancelled")
				}
			})
		}
	}
}
