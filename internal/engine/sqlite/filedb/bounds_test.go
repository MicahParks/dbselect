package filedb

import (
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlite"
)

// long is a table of few rows, each with a long value.
func long(name string, count int64, size int) *memory {
	text := strings.Repeat("x", size)
	return &memory{
		name: name, columns: []Column{{Name: "id", Type: Integer}, {Name: "label", Type: Text}}, count: count,
		row: func(n int64) []Value { return []Value{IntegerValue(n), str(text)} },
	}
}

// TestMemoryOfLongValues ends a sort of few rows by what they hold, read through and looked up.
func TestMemoryOfLongValues(t *testing.T) {
	was := sqlMemory
	defer func() { sqlMemory = was }()
	sqlMemory = sqlite.MemoryUsed() + 32<<20
	for name, sql := range map[string]string{
		"read through": "SELECT label FROM big ORDER BY label || id",
		"looked up":    "SELECT b.label FROM few a JOIN few c ON a.id < 3 JOIN big b ON b.id = c.id ORDER BY b.label || a.id || b.id",
	} {
		d := openTables(t, long("big", 300, 1<<20), numbers("few", 300))
		most := int64(0)
		d.Source().(tables)[0].(*memory).before = func(int64) error {
			most = max(most, sqlite.MemoryUsed())
			return nil
		}
		if _, refused := run(t, d, engine.ExecParams{SQL: sql, MaxRows: 1, CountAll: true}); refused.GetMessage() != errSQLMemory().Error() {
			t.Errorf("%s: %v", name, refused)
		}
		if most > sqlMemory+2*lookEvery {
			t.Errorf("%s: SQLite held %d MB of %d", name, most>>20, sqlMemory>>20)
		}
	}
}

// TestLongPages refuses a page whose values are more than is held, and exports the same rows a part at a time.
func TestLongPages(t *testing.T) {
	page, export := pageBytes, exportBytes
	defer func() { pageBytes, exportBytes = page, export }()
	pageBytes, exportBytes = 8<<20, 4<<20
	d := openTables(t, long("big", 40, 1<<20))
	p := engine.RowsParams{Schema: "main", Name: "big", Limit: 5}
	if result, _, err := d.Rows(t.Context(), p); err != nil || len(result.GetRows()) != 5 {
		t.Errorf("a page that fits: %v", err)
	}
	p.Limit = 40
	if _, _, err := d.Rows(t.Context(), p); err == nil || !strings.HasPrefix(d.Describe(err).GetMessage(), "the rows of this page take more than 8 MB") {
		t.Errorf("a page that does not: %v", err)
	}
	var ids []string
	err := d.ExportRows(t.Context(), "export", engine.RowsParams{Schema: "main", Name: "big"}, func(_ []*dbselectv1.ResultColumn, rows []*dbselectv1.Row) error {
		if len(rows) > 5 {
			t.Errorf("%d rows of 1 MB at once", len(rows))
		}
		for _, row := range rows {
			ids = append(ids, row.GetCells()[0].GetText())
		}
		return nil
	})
	if err != nil || len(ids) != 40 || ids[0] != "0" || ids[39] != "39" {
		t.Errorf("the export: %v, %v", ids, err)
	}
}
