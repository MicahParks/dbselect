package enginetest

import (
	"cmp"
	"fmt"
	"slices"
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// Ordered is a table for the browse order suite, which makes it and drops it.
type Ordered struct {
	DB engine.DB
	// Schema and Name are the table's as the catalog has them, and Table is its name in a statement.
	Schema, Name, Table string
	// Create makes it with no rows: code, a text and its key; n, an integer; and kind, a text; kept in an order
	// that is not the key's where the engine keeps one.
	Create string
	// Drop drops it, DROP TABLE and Table where empty.
	Drop string
	// Fold names a column its unquoted name makes: Oracle's and Firebird's upper case. Nil keeps the name as
	// written.
	Fold func(string) string
}

// KeyOrder browses the table. Its six rows are a to f by code, n from 6 at a to 1 at f, the row of f made first,
// and kind x at b, d, and f and y at the others. Unsorted, each page reads in the key's order, from whichever end
// of it is nearer; sorted by kind, the rows of a kind come in the key's order; and a count the caller holds is
// trusted until the rows contradict it.
func KeyOrder(t *testing.T, o Ordered) {
	t.Helper()
	drop := cmp.Or(o.Drop, "DROP TABLE "+o.Table)
	Try(t, o.DB, drop)
	statements := []string{o.Create}
	for i, code := range []string{"f", "e", "d", "c", "b", "a"} {
		statements = append(statements, fmt.Sprintf("INSERT INTO %s VALUES ('%s', %d, '%c')", o.Table, code, i+1, "xy"[i%2]))
	}
	ExecCommitted(t, o.DB, statements...)
	t.Cleanup(func() { Exec(t, o.DB, drop) })
	kind := "kind"
	if o.Fold != nil {
		kind = o.Fold(kind)
	}
	byKind := func(descending bool) []*dbselectv1.SortKey {
		return []*dbselectv1.SortKey{dbselectv1.SortKey_builder{Column: proto.String(kind), Descending: proto.Bool(descending)}.Build()}
	}
	tests := map[string]struct {
		params engine.RowsParams
		want   []string
		count  uint64
	}{
		"the first page": {
			params: engine.RowsParams{Limit: 3},
			want:   []string{"a", "b", "c"},
			count:  6,
		},
		"a page nearer the end": {
			params: engine.RowsParams{Limit: 2, Offset: 3},
			want:   []string{"d", "e"},
			count:  6,
		},
		"the last page": {
			params: engine.RowsParams{Limit: 4, Offset: 4},
			want:   []string{"e", "f"},
			count:  6,
		},
		"a filtered page": {
			params: engine.RowsParams{Limit: 2, Offset: 1, Where: "n <> 5"},
			want:   []string{"c", "d"},
			count:  5,
		},
		"a filtered page nearer the end": {
			params: engine.RowsParams{Limit: 2, Offset: 3, Where: "n <> 5"},
			want:   []string{"e", "f"},
			count:  5,
		},
		"a page past the rows": {
			params: engine.RowsParams{Limit: 2, Offset: 8},
			count:  6,
		},
		"a sort's ties in the key's order": {
			params: engine.RowsParams{Limit: 4, Sort: byKind(false)},
			want:   []string{"b", "d", "f", "a"},
			count:  6,
		},
		"a sort's ties on its last page": {
			params: engine.RowsParams{Limit: 4, Offset: 4, Sort: byKind(false)},
			want:   []string{"c", "e"},
			count:  6,
		},
		"a descending sort's ties in the key's order, descending": {
			params: engine.RowsParams{Limit: 4, Sort: byKind(true)},
			want:   []string{"e", "c", "a", "f"},
			count:  6,
		},
		// Nine rows put the page at their end, which the table's last three then fill: a count would find six.
		"a count the caller holds is trusted": {
			params: engine.RowsParams{Limit: 3, Offset: 6, Total: 9},
			want:   []string{"d", "e", "f"},
			count:  9,
		},
		"a held count a short page from the end contradicts is corrected": {
			params: engine.RowsParams{Limit: 3, Offset: 12, Total: 20},
			count:  6,
		},
		"a held count a full page passes is counted again": {
			params: engine.RowsParams{Limit: 2, Offset: 4, Total: 4},
			want:   []string{"e", "f"},
			count:  6,
		},
	}
	for title, tt := range tests {
		t.Run(title, func(t *testing.T) {
			tt.params.Schema, tt.params.Name, tt.params.ExactCountThreshold = o.Schema, o.Name, 100_000
			result, count, err := o.DB.Rows(t.Context(), tt.params)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, row := range result.GetRows() {
				got = append(got, row.GetCells()[0].GetText())
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("codes = %v, want %v", got, tt.want)
			}
			if !count.GetExact() || count.GetValue() != tt.count {
				t.Errorf("count = %v, want exactly %d", count, tt.count)
			}
		})
	}
}
