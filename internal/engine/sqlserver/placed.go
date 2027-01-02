package sqlserver

import (
	"context"
	"database/sql"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

// What a table's or a view's indexes are beside their columns, in plain reads that Go puts together: SQL Server compiles
// few large queries at a time, and a structure is read often. Nothing here waits for a lock on the table, as a function that
// looks a name up does, such as COL_NAME, and an index's filter_definition.
const (
	// A release before 2019 has no optimize_for_sequential_key: the name is then the outer query's, which is off.
	placedSQL = `
SELECT i.index_id, i.type, i.fill_factor, COALESCE(i.name, ''), LOWER(i.type_desc), i.is_unique, i.is_primary_key, i.is_disabled, i.ignore_dup_key,
       i.is_padded, i.allow_row_locks, i.allow_page_locks,
       (SELECT optimize_for_sequential_key FROM sys.indexes x WHERE x.object_id = i.object_id AND x.index_id = i.index_id),
       COALESCE(ds.name, ''), COALESCE(RTRIM(ds.type), ''), COALESCE(ds.is_default, 1)
FROM sys.indexes i
LEFT JOIN sys.data_spaces ds ON ds.data_space_id = i.data_space_id
CROSS JOIN (SELECT CAST(0 AS BIT) AS optimize_for_sequential_key) later
WHERE i.object_id = @p1
ORDER BY i.index_id`

	compressedSQL = `
SELECT p.index_id, p.partition_number, p.data_compression_desc
FROM sys.partitions p
WHERE p.object_id = @p1
ORDER BY p.index_id, p.partition_number`

	noRecomputeSQL = `
SELECT st.stats_id, 0, ''
FROM sys.stats st
WHERE st.object_id = @p1 AND st.no_recompute = 1`

	dividedSQL = `
SELECT ic.index_id, 0, c.name
FROM sys.index_columns ic
JOIN sys.columns c ON c.object_id = ic.object_id AND c.column_id = ic.column_id
WHERE ic.object_id = @p1 AND ic.partition_ordinal = 1`
)

// The types of an index: a rowstore's, B-trees both, a columnstore's, the clustered one of which holds whatever columns
// the table has, and a memory-optimized table's hash.
const (
	heap                    = 0
	clustered               = 1
	nonclustered            = 2
	clusteredColumnstore    = 5
	nonclusteredColumnstore = 6
	hash                    = 7
)

// The kinds of a data space.
const (
	filegroup       = "FG"
	partitionScheme = "PS"
)

// placedIndex is one index, or the heap of a table that has no clustered one.
type placedIndex struct {
	id, kind, fill                               int64
	name, method                                 string
	unique, primary, disabled, ignoresDuplicates bool
	padded, rowLocks, pageLocks                  bool
	sequential, noRecompute                      bool
	// space is empty for an index in memory. usual is the one that takes a table that names none, and dividedBy the
	// column of a partition scheme.
	space, spaceKind, dividedBy string
	usual                       bool
	// compression is each partition's, in their order.
	compression []string
}

func (d *DB) placedIndexes(ctx context.Context, object int64) ([]*placedIndex, error) {
	return again(func() ([]*placedIndex, error) { return placedIndexes(ctx, d.db, object) })
}

func placedIndexes(ctx context.Context, q sqldb.Queryer, object int64) ([]*placedIndex, error) {
	var out []*placedIndex
	byID := map[int64]*placedIndex{}
	err := sqldb.Each(ctx, q, placedSQL, []any{object}, func(rows *sql.Rows) error {
		x := &placedIndex{}
		if err := rows.Scan(&x.id, &x.kind, &x.fill, &x.name, &x.method, &x.unique, &x.primary, &x.disabled, &x.ignoresDuplicates,
			&x.padded, &x.rowLocks, &x.pageLocks, &x.sequential, &x.space, &x.spaceKind, &x.usual); err != nil {
			return err
		}
		out, byID[x.id] = append(out, x), x
		return nil
	})
	if err != nil || len(out) == 0 {
		return nil, err
	}
	each := func(query string, fn func(x *placedIndex, word string)) {
		if err != nil {
			return
		}
		err = sqldb.Each(ctx, q, query, []any{object}, func(rows *sql.Rows) error {
			var id, part int64
			var word string
			if err := rows.Scan(&id, &part, &word); err != nil {
				return err
			}
			if x := byID[id]; x != nil {
				fn(x, word)
			}
			return nil
		})
	}
	each(compressedSQL, func(x *placedIndex, kind string) { x.compression = append(x.compression, kind) })
	each(noRecomputeSQL, func(x *placedIndex, _ string) { x.noRecompute = true })
	if slices.ContainsFunc(out, func(x *placedIndex) bool { return x.spaceKind == partitionScheme }) {
		each(dividedSQL, func(x *placedIndex, column string) { x.dividedBy = column })
	}
	return out, err
}

// skipsCopies is an option that the definition of an index says already.
const skipsCopies = "IGNORE_DUP_KEY = ON"

// options are what WITH takes.
func (x *placedIndex) options() []string {
	var out []string
	for _, o := range []struct {
		set  bool
		text string
	}{
		{x.fill != 0, fmt.Sprintf("FILLFACTOR = %d", x.fill)},
		{x.padded, "PAD_INDEX = ON"},
		{x.ignoresDuplicates, skipsCopies},
		{x.noRecompute, "STATISTICS_NORECOMPUTE = ON"},
		{!x.rowLocks, "ALLOW_ROW_LOCKS = OFF"},
		{!x.pageLocks, "ALLOW_PAGE_LOCKS = OFF"},
		{x.sequential, "OPTIMIZE_FOR_SEQUENTIAL_KEY = ON"},
	} {
		if o.set {
			out = append(out, o.text)
		}
	}
	parts := map[string][]string{}
	for i, kind := range x.compression {
		if kind != "NONE" {
			parts[kind] = append(parts[kind], strconv.Itoa(i+1))
		}
	}
	for _, kind := range slices.Sorted(maps.Keys(parts)) {
		option := "DATA_COMPRESSION = " + kind
		if len(parts[kind]) < len(x.compression) {
			option += ofParts + strings.Join(parts[kind], ", ") + ")"
		}
		out = append(out, option)
	}
	return out
}

// place is where the index is stored, as CREATE INDEX takes it.
func (x *placedIndex) place() string {
	switch x.spaceKind {
	case filegroup:
		return storedOn + quote(x.space)
	case partitionScheme:
		return storedOn + quote(x.space) + "(" + quote(x.dividedBy) + ")"
	}
	return ""
}

// settings are an index's settings beside its definition: its options, where it is stored if that is not where the server
// would put it, and whether it is disabled. Nothing in the definition of a table or a view says them. all are the indexes
// of its table, whose own place is where an index goes that names none.
func (x *placedIndex) settings(all []*placedIndex) []string {
	if x.space == "" || x.kind != clustered && x.kind != nonclustered {
		return nil
	}
	out := slices.DeleteFunc(x.options(), func(o string) bool { return o == skipsCopies })
	moved := slices.ContainsFunc(all, func(t *placedIndex) bool { return t.id <= clustered && !t.usual })
	if x.spaceKind == partitionScheme || !x.usual || moved {
		if place := x.place(); place != "" {
			out = append(out, place)
		}
	}
	if x.disabled {
		out = append(out, disabled)
	}
	return out
}
