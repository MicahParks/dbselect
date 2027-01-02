package files

import (
	"compress/gzip"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// longRows is a dump or a CSV file of rows of many MB, which take a few KB once they are packed.
func longRows(t *testing.T, name, before, row, after string, count, size int) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	w := gzip.NewWriter(f)
	_, _ = fmt.Fprint(w, before)
	text := strings.Repeat("x", 1<<20)
	for i := range count {
		_, _ = fmt.Fprintf(w, row, i)
		for range size >> 20 {
			_, _ = fmt.Fprint(w, text)
		}
		_, _ = fmt.Fprint(w, "\n")
	}
	_, _ = fmt.Fprint(w, after)
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestDumpLongPage refuses a page that is more than is held, however it finds its rows, and exports them all.
func TestDumpLongPage(t *testing.T) {
	path := longRows(t, "long.sql.gz", "-- PostgreSQL database dump\nCREATE TABLE public.docs (id integer, body text);\nCOPY public.docs (id, body) FROM stdin;\n", "%d\t", "\\.\n-- PostgreSQL database dump complete\n", 24, 16<<20)
	db := openDumpAt(t, path)
	for name, p := range map[string]engine.RowsParams{
		"in the file's order": {},
		"sorted":              {Sort: []*dbselectv1.SortKey{dbselectv1.SortKey_builder{Column: new("id"), Descending: new(true)}.Build()}},
		"filtered":            {Where: "id > 2"},
	} {
		p.Schema, p.Name, p.Limit = "public", "docs", 5
		if result, _, err := db.Rows(t.Context(), p); err != nil || len(result.GetRows()) != 5 {
			t.Errorf("%s, a page that fits: %v", name, err)
		}
		p.Limit = 24
		if _, _, err := db.Rows(t.Context(), p); err == nil || !strings.HasPrefix(db.Describe(err).GetMessage(), "the rows of this page take more than 256 MB") {
			t.Errorf("%s, a page that does not: %v", name, err)
		}
	}
	exported := 0
	err := db.(engine.RowExporter).ExportRows(t.Context(), "export", engine.RowsParams{Schema: "public", Name: "docs"}, func(_ []*dbselectv1.ResultColumn, rows []*dbselectv1.Row) error {
		if len(rows) > 1 {
			t.Errorf("%d rows of 16 MB at once", len(rows))
		}
		exported += len(rows)
		return nil
	})
	if err != nil || exported != 24 {
		t.Errorf("%d rows exported: %v", exported, err)
	}
}
