package engine

import (
	"errors"
	"slices"
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

func rowCount(n uint64, exact bool) *dbselectv1.RowCount {
	return dbselectv1.RowCount_builder{Value: proto.Uint64(n), Exact: proto.Bool(exact)}.Build()
}

func sortKey(column string, descending bool) *dbselectv1.SortKey {
	return dbselectv1.SortKey_builder{Column: proto.String(column), Descending: proto.Bool(descending)}.Build()
}

func TestDialectPage(t *testing.T) {
	tests := map[string]struct {
		params RowsParams
		key    []string
		total  *dbselectv1.RowCount
		want   Page
	}{
		"the first page reads in the key's order": {
			params: RowsParams{Limit: 25},
			key:    []string{"id"},
			total:  rowCount(120, true),
			want:   Page{OrderBy: ` ORDER BY "id" ASC`, Limit: 25},
		},
		"a key of several columns orders by each": {
			params: RowsParams{Limit: 25, Offset: 25},
			key:    []string{"tenant", "id"},
			total:  rowCount(120, true),
			want:   Page{OrderBy: ` ORDER BY "tenant" ASC, "id" ASC`, Offset: 25, Limit: 25},
		},
		"a page in the first half reads from the start": {
			params: RowsParams{Limit: 25, Offset: 50},
			key:    []string{"id"},
			total:  rowCount(120, true),
			want:   Page{OrderBy: ` ORDER BY "id" ASC`, Offset: 50, Limit: 25},
		},
		"a page in the second half reads from the end": {
			params: RowsParams{Limit: 25, Offset: 75},
			key:    []string{"id"},
			total:  rowCount(120, true),
			want:   Page{OrderBy: ` ORDER BY "id" DESC`, Offset: 20, Limit: 25, reversed: true},
		},
		"the last page reads the rows it holds from the end": {
			params: RowsParams{Limit: 25, Offset: 100},
			key:    []string{"tenant", "id"},
			total:  rowCount(120, true),
			want:   Page{OrderBy: ` ORDER BY "tenant" DESC, "id" DESC`, Offset: 0, Limit: 20, reversed: true},
		},
		"an estimate's last page reads from the start": {
			params: RowsParams{Limit: 25, Offset: 49_999_600},
			key:    []string{"event_id"},
			total:  rowCount(49_999_612, false),
			want:   Page{OrderBy: ` ORDER BY "event_id" ASC`, Offset: 49_999_600, Limit: 25},
		},
		"an estimate's middle page reads from the start": {
			params: RowsParams{Limit: 25, Offset: 25_000_000},
			key:    []string{"event_id"},
			total:  rowCount(49_999_612, false),
			want:   Page{OrderBy: ` ORDER BY "event_id" ASC`, Offset: 25_000_000, Limit: 25},
		},
		"a page past the count reads from the start": {
			params: RowsParams{Limit: 25, Offset: 125},
			key:    []string{"id"},
			total:  rowCount(120, true),
			want:   Page{OrderBy: ` ORDER BY "id" ASC`, Offset: 125, Limit: 25},
		},
		"a chosen sort's ties come in the key's order, in its direction": {
			params: RowsParams{Limit: 25, Offset: 100, Sort: []*dbselectv1.SortKey{sortKey("name", true)}},
			key:    []string{"id"},
			total:  rowCount(120, true),
			want:   Page{OrderBy: ` ORDER BY "name" DESC, "id" DESC`, Offset: 100, Limit: 25},
		},
		"the key follows the last of several sort columns": {
			params: RowsParams{Limit: 25, Sort: []*dbselectv1.SortKey{sortKey("city", true), sortKey("name", false)}},
			key:    []string{"tenant", "id"},
			total:  rowCount(120, true),
			want:   Page{OrderBy: ` ORDER BY "city" DESC, "name" ASC, "tenant" ASC, "id" ASC`, Limit: 25},
		},
		"a key column the sort names is not named again": {
			params: RowsParams{Limit: 25, Sort: []*dbselectv1.SortKey{sortKey("id", true)}},
			key:    []string{"tenant", "id"},
			total:  rowCount(120, true),
			want:   Page{OrderBy: ` ORDER BY "id" DESC, "tenant" DESC`, Limit: 25},
		},
		"a chosen sort without a row key is read as asked": {
			params: RowsParams{Limit: 25, Offset: 100, Sort: []*dbselectv1.SortKey{sortKey("name", true)}},
			total:  rowCount(120, true),
			want:   Page{OrderBy: ` ORDER BY "name" DESC`, Offset: 100, Limit: 25},
		},
		"a relation without a row key keeps the database's order": {
			params: RowsParams{Limit: 25, Offset: 100},
			total:  rowCount(120, true),
			want:   Page{Offset: 100, Limit: 25},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if got := numbered.Page(tt.params, tt.key, tt.total); got != tt.want {
				t.Errorf("Page() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestPageCount(t *testing.T) {
	errCount := errors.New("count failed")
	tests := map[string]struct {
		page    Page
		rows    []string
		total   *dbselectv1.RowCount
		counted uint64
		fails   bool
		want    []string
		count   *dbselectv1.RowCount
		wantErr error
	}{
		"a full page keeps its rows and the count": {
			page:  Page{Offset: 25, Limit: 3},
			rows:  []string{"a", "b", "c"},
			total: rowCount(120, true),
			want:  []string{"a", "b", "c"},
			count: rowCount(120, true),
		},
		"a page read from the end is put in order": {
			page:  Page{Offset: 0, Limit: 3, reversed: true},
			rows:  []string{"c", "b", "a"},
			total: rowCount(1000, true),
			want:  []string{"a", "b", "c"},
			count: rowCount(1000, true),
		},
		"a read that ran out of rows counted them": {
			page:  Page{Offset: 25, Limit: 25},
			rows:  []string{"a", "b"},
			total: rowCount(500_000, false),
			want:  []string{"a", "b"},
			count: rowCount(27, true),
		},
		"an empty relation is counted by its first page": {
			page:  Page{Limit: 25},
			total: rowCount(200_000, false),
			count: rowCount(0, true),
		},
		"a full page past an estimate's rows is counted": {
			page:    Page{Offset: 200, Limit: 2},
			rows:    []string{"a", "b"},
			total:   rowCount(150, false),
			counted: 5000,
			want:    []string{"a", "b"},
			count:   rowCount(5000, true),
		},
		"a full page past an exact count is counted": {
			page:    Page{Offset: 200, Limit: 2},
			rows:    []string{"a", "b"},
			total:   rowCount(150, true),
			counted: 260,
			want:    []string{"a", "b"},
			count:   rowCount(260, true),
		},
		"a full page that ends at an exact count keeps it": {
			page:  Page{Offset: 148, Limit: 2},
			rows:  []string{"a", "b"},
			total: rowCount(150, true),
			want:  []string{"a", "b"},
			count: rowCount(150, true),
		},
		"an empty page past an estimate's rows is counted": {
			page:    Page{Offset: 5000, Limit: 25},
			total:   rowCount(200_000, false),
			counted: 30,
			count:   rowCount(30, true),
		},
		"an empty page past an exact count keeps it": {
			page:  Page{Offset: 100, Limit: 25},
			total: rowCount(100, true),
			count: rowCount(100, true),
		},
		"an empty page inside an exact count is counted": {
			page:    Page{Offset: 50, Limit: 25},
			total:   rowCount(100, true),
			counted: 40,
			count:   rowCount(40, true),
		},
		"a short read from the end shows nothing and counts the rows": {
			page:  Page{Offset: 50, Limit: 25, reversed: true},
			rows:  []string{"c", "b", "a"},
			total: rowCount(200_000, true),
			count: rowCount(53, true),
		},
		"an empty read from the end is counted": {
			page:    Page{Offset: 50, Limit: 25, reversed: true},
			total:   rowCount(120, true),
			counted: 40,
			count:   rowCount(40, true),
		},
		"a count that fails is the read's failure": {
			page:    Page{Offset: 5000, Limit: 25},
			total:   rowCount(200_000, false),
			fails:   true,
			wantErr: errCount,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			rows := make([]*dbselectv1.Row, len(tt.rows))
			for i, text := range tt.rows {
				rows[i] = RowOf([][]byte{[]byte(text)})
			}
			result := dbselectv1.ResultSet_builder{Rows: rows}.Build()
			count, err := tt.page.Count(result, tt.total, func() (uint64, error) {
				if tt.fails {
					return 0, errCount
				}
				return tt.counted, nil
			})
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("Count() error = %v, want %v", err, tt.wantErr)
			}
			if err != nil {
				return
			}
			var got []string
			for _, row := range result.GetRows() {
				got = append(got, row.GetCells()[0].GetText())
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("rows = %v, want %v", got, tt.want)
			}
			if !proto.Equal(count, tt.count) {
				t.Errorf("count = %v, want %v", count, tt.count)
			}
		})
	}
}

func TestRowsParamsCounted(t *testing.T) {
	tests := map[string]struct {
		params RowsParams
		want   *dbselectv1.RowCount
		counts bool
	}{
		"a count the caller holds is trusted": {
			params: RowsParams{Total: 50_000_000},
			want:   rowCount(50_000_000, true),
		},
		"with none the rows are counted": {
			params: RowsParams{},
			want:   rowCount(49_999_612, false),
			counts: true,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			counted := false
			got, err := tt.params.Counted(func() (*dbselectv1.RowCount, error) {
				counted = true
				return rowCount(49_999_612, false), nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if !proto.Equal(got, tt.want) || counted != tt.counts {
				t.Errorf("Counted() = %v, counted %v; want %v, counted %v", got, counted, tt.want, tt.counts)
			}
		})
	}
}
