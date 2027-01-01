package sqlserver

import (
	"slices"
	"testing"
)

func TestPlacedSettings(t *testing.T) {
	table := placedIndex{id: clustered, kind: clustered, rowLocks: true, pageLocks: true, space: "PRIMARY", spaceKind: filegroup, usual: true}
	index := func(change func(x *placedIndex)) *placedIndex {
		x := table
		x.id, x.kind = 2, nonclustered
		change(&x)
		return &x
	}
	elsewhere := table
	elsewhere.space, elsewhere.usual = "archive", false
	tests := map[string]struct {
		index *placedIndex
		table placedIndex
		want  []string
	}{
		"none": {index(func(*placedIndex) {}), table, nil},
		"each option": {index(func(x *placedIndex) {
			x.fill, x.padded, x.noRecompute, x.rowLocks, x.pageLocks, x.sequential, x.disabled = 70, true, true, false, false, true, true
		}), table, []string{"FILLFACTOR = 70", "PAD_INDEX = ON", "STATISTICS_NORECOMPUTE = ON", "ALLOW_ROW_LOCKS = OFF", "ALLOW_PAGE_LOCKS = OFF", "OPTIMIZE_FOR_SEQUENTIAL_KEY = ON", disabled}},
		"one its definition says": {index(func(x *placedIndex) { x.ignoresDuplicates = true }), table, nil},
		"not compressed":          {index(func(x *placedIndex) { x.compression = []string{"NONE"} }), table, nil},
		"compressed":              {index(func(x *placedIndex) { x.compression = []string{"PAGE"} }), table, []string{"DATA_COMPRESSION = PAGE"}},
		"partitions alike": {index(func(x *placedIndex) {
			x.compression, x.space, x.spaceKind, x.dividedBy = []string{"ROW", "ROW"}, "by year", partitionScheme, "a]b"
		}), table, []string{"DATA_COMPRESSION = ROW", "ON [by year]([a]]b])"}},
		"partitions not alike": {index(func(x *placedIndex) {
			x.compression, x.space, x.spaceKind, x.dividedBy = []string{"PAGE", "ROW", "PAGE", "NONE"}, "s", partitionScheme, "a"
		}), table, []string{"DATA_COMPRESSION = PAGE ON PARTITIONS (1, 3)", "DATA_COMPRESSION = ROW ON PARTITIONS (2)", "ON [s]([a])"}},
		"in another filegroup":                   {index(func(x *placedIndex) { x.space, x.usual = "fast", false }), table, []string{"ON [fast]"}},
		"in the usual one, its table in another": {index(func(*placedIndex) {}), elsewhere, []string{"ON [PRIMARY]"}},
		"in memory":                              {index(func(x *placedIndex) { x.space, x.spaceKind, x.fill = "", "", 70 }), table, nil},
		"a columnstore":                          {index(func(x *placedIndex) { x.kind, x.compression = nonclusteredColumnstore, []string{"COLUMNSTORE"} }), table, nil},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if got := tt.index.settings([]*placedIndex{&tt.table, tt.index}); !slices.Equal(got, tt.want) {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}
