package redis

import (
	"cmp"
	"context"
	"slices"
	"strconv"
	"strings"

	goredis "github.com/redis/go-redis/v9"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

const (
	// sortCap is the most keys a sorted browse reads to sort them, and distinctCap the most a column's distinct
	// values are read from.
	sortCap     = 10_000
	distinctCap = 10_000
	// scanCount is SCAN's COUNT, the keys it looks at a call.
	scanCount = 1000
)

// match is which keys a browse, a count, or distinct values read: SCAN's MATCH, the keys a filter names, more
// patterns a key must also match, and the types it may be.
type match struct {
	pattern string
	named   bool
	names   []string
	globs   []string
	types   []string
}

// matchOf reads a browse's filters and its condition, which is a pattern as SCAN's MATCH takes it. A key is
// filtered by its name and its type alone: the rest is read only once a key is found.
func matchOf(filters []*dbselectv1.ColumnFilter, where string) (match, error) {
	m := match{pattern: "*"}
	if w := strings.TrimSpace(where); w != "" {
		m.pattern = w
	}
	for _, f := range filters {
		switch f.GetColumn() {
		case colKey:
			switch f.WhichMatch() {
			case dbselectv1.ColumnFilter_Contains_case:
				m.globs = append(m.globs, "*"+globEscape(f.GetContains())+"*")
			case dbselectv1.ColumnFilter_Equals_case:
				m.name([]string{f.GetEquals()})
			case dbselectv1.ColumnFilter_In_case:
				m.name(f.GetIn().GetValues())
			default:
				return m, refused("a key's name is filtered by contains, equals, or a list")
			}
		case colType:
			switch f.WhichMatch() {
			case dbselectv1.ColumnFilter_Equals_case:
				m.types = intersect(m.types, []string{f.GetEquals()})
			case dbselectv1.ColumnFilter_In_case:
				m.types = intersect(m.types, f.GetIn().GetValues())
			default:
				return m, refused("a key's type is filtered by equals or a list")
			}
			if len(m.types) == 0 {
				m.types = []string{"none"}
			}
		default:
			return m, refused("Redis finds keys by their name and their type: a filter on %s is not offered", f.GetColumn())
		}
	}
	if m.pattern == "*" && len(m.globs) > 0 {
		m.pattern, m.globs = m.globs[0], m.globs[1:]
	}
	return m, nil
}

// name keeps the keys a filter names, each also as the bytes its text may be shown for.
func (m *match) name(keys []string) {
	for _, shown := range slices.Clone(keys) {
		if name, ok := bytesOf(shown); ok {
			keys = append(slices.Clip(keys), name)
		}
	}
	if m.named {
		m.names = intersect(m.names, keys)
	} else {
		m.named, m.names = true, slices.Clone(keys)
	}
}

func intersect(a, b []string) []string {
	if a == nil {
		return slices.Clone(b)
	}
	var out []string
	for _, s := range a {
		if slices.Contains(b, s) {
			out = append(out, s)
		}
	}
	return out
}

// all is a match of every key.
func (m match) all() bool {
	return m.pattern == "*" && !m.named && len(m.globs) == 0 && len(m.types) == 0
}

// matches is a key's name against the patterns.
func (m match) matches(key string) bool {
	if m.pattern != "*" && !glob(m.pattern, key) {
		return false
	}
	for _, g := range m.globs {
		if !glob(g, key) {
			return false
		}
	}
	return true
}

// typed is a key's type against the types, where they are more than SCAN's TYPE could check.
func (m match) typed(typ string) bool {
	return len(m.types) == 0 || slices.Contains(m.types, typ)
}

// scan calls fn with each batch of keys a SCAN by m returns that match it, until fn reports it has enough or the
// scan ends. A key named by a filter is looked for alone. With one type, SCAN's TYPE checks it; with more, fn's
// caller checks the type it reads. It reports whether the scan ended.
func scan(ctx context.Context, c *goredis.Client, m match, fn func([]string) (bool, error)) (bool, error) {
	if m.named {
		var keys []string
		for _, k := range m.names {
			if m.matches(k) {
				keys = append(keys, k)
			}
		}
		if len(keys) == 0 {
			return true, nil
		}
		_, err := fn(keys)
		return true, err
	}
	var cursor uint64
	seen := map[string]bool{}
	for {
		var keys []string
		var err error
		if len(m.types) == 1 {
			keys, cursor, err = c.ScanType(ctx, cursor, m.pattern, scanCount, m.types[0]).Result()
		} else {
			keys, cursor, err = c.Scan(ctx, cursor, m.pattern, scanCount).Result()
		}
		if err != nil {
			return false, err
		}
		var batch []string
		for _, k := range keys {
			// SCAN may return a key twice while the server rehashes: a browse shows it once.
			if !seen[k] && m.matches(k) {
				seen[k] = true
				batch = append(batch, k)
			}
		}
		if len(batch) > 0 {
			enough, err := fn(batch)
			if err != nil || enough {
				return false, err
			}
		}
		if cursor == 0 {
			return true, nil
		}
	}
}

func (d *DB) Rows(ctx context.Context, p engine.RowsParams) (*dbselectv1.ResultSet, *dbselectv1.RowCount, error) {
	index, err := d.schemaIndex(p.Schema, p.Name)
	if err != nil {
		return nil, nil, err
	}
	m, err := matchOf(p.Filters, p.Where)
	if err != nil {
		return nil, nil, err
	}
	c := d.client(index)
	var rows []*keyRow
	// total is every match where the browse saw them all, else -1.
	total := -1
	if len(p.Sort) > 0 {
		rows, err = sorted(ctx, c, m, p.Sort)
		total = len(rows)
		rows = page(rows, p.Offset, p.Limit)
	} else {
		var ended bool
		rows, ended, err = paged(ctx, c, m, p.Offset, p.Limit)
		if ended && p.Offset == 0 {
			total = len(rows)
		}
	}
	if err != nil {
		return nil, nil, err
	}
	if err := values(ctx, c, rows); err != nil {
		return nil, nil, err
	}
	result := dbselectv1.ResultSet_builder{Columns: resultColumns()}.Build()
	for _, r := range rows {
		result.SetRows(append(result.GetRows(), dbselectv1.Row_builder{Cells: r.cells()}.Build()))
	}
	count, err := browseCount(ctx, c, m, p, total, len(rows))
	return result, count, err
}

// page is the rows from offset, at most limit of them.
func page(rows []*keyRow, offset uint64, limit uint32) []*keyRow {
	if offset >= uint64(len(rows)) {
		return nil
	}
	rows = rows[offset:]
	if limit > 0 && uint64(len(rows)) > uint64(limit) {
		rows = rows[:limit]
	}
	return rows
}

// paged is the page in SCAN's order, which holds from page to page while the keyspace does not grow past a
// rehash: the keys from offset are found by skipping the matches before them. It reports whether the scan
// ended, so every match was seen.
func paged(ctx context.Context, c *goredis.Client, m match, offset uint64, limit uint32) ([]*keyRow, bool, error) {
	var rows []*keyRow
	var skipped uint64
	ended, err := scan(ctx, c, m, func(keys []string) (bool, error) {
		found, err := typesOf(ctx, c, keys)
		if err != nil {
			return false, err
		}
		for _, r := range found {
			if !m.typed(r.typ) {
				continue
			}
			if skipped < offset {
				skipped++
				continue
			}
			rows = append(rows, r)
		}
		return limit > 0 && len(rows) >= int(limit), nil
	})
	if limit > 0 && len(rows) > int(limit) {
		rows, ended = rows[:limit], false
	}
	return rows, ended, err
}

// sorted is every match in the sort's order: past sortCap of them a sort is refused, since it reads them all.
func sorted(ctx context.Context, c *goredis.Client, m match, sort []*dbselectv1.SortKey) ([]*keyRow, error) {
	var rows []*keyRow
	_, err := scan(ctx, c, m, func(keys []string) (bool, error) {
		found, err := typesOf(ctx, c, keys)
		if err != nil {
			return false, err
		}
		for _, r := range found {
			if m.typed(r.typ) {
				rows = append(rows, r)
			}
		}
		if len(rows) > sortCap {
			return true, refused("sorting reads every key it shows, and more than %d match: filter by a pattern first", sortCap)
		}
		return false, nil
	})
	if err != nil {
		return nil, err
	}
	for _, k := range sort {
		switch k.GetColumn() {
		case colKey, colType, colTTL:
		case colSize:
			if err := sizes(ctx, c, rows); err != nil {
				return nil, err
			}
		default:
			return nil, refused("keys are sorted by their name, type, TTL, or size, not by %s", k.GetColumn())
		}
	}
	slices.SortStableFunc(rows, func(a, b *keyRow) int {
		for _, k := range sort {
			var n int
			switch k.GetColumn() {
			case colKey:
				n = cmp.Compare(a.name, b.name)
			case colType:
				n = cmp.Compare(a.typ, b.typ)
			case colTTL:
				n = cmp.Compare(uint64(a.ttl), uint64(b.ttl))
			case colSize:
				n = cmp.Compare(a.size, b.size)
			}
			if k.GetDescending() {
				n = -n
			}
			if n != 0 {
				return n
			}
		}
		return 0
	})
	return rows, nil
}

// browseCount is a browse's count: DBSIZE unfiltered; total where the browse saw every match; else exact where the
// database holds no more keys than the threshold, and otherwise an estimate from a sample of its keys.
func browseCount(ctx context.Context, c *goredis.Client, m match, p engine.RowsParams, total, shown int) (*dbselectv1.RowCount, error) {
	count := func(n uint64, exact bool) *dbselectv1.RowCount {
		return dbselectv1.RowCount_builder{Value: proto.Uint64(n), Exact: proto.Bool(exact)}.Build()
	}
	if m.all() {
		n, err := c.DBSize(ctx).Result()
		return count(uint64(n), true), err
	}
	if total >= 0 {
		return count(uint64(total), true), nil
	}
	size, err := c.DBSize(ctx).Result()
	if err != nil {
		return nil, err
	}
	if uint64(size) <= p.ExactCountThreshold {
		n, err := countMatches(ctx, c, m)
		return count(n, true), err
	}
	estimate, err := sample(ctx, c, m, size)
	return count(max(estimate, p.Offset+uint64(shown)), false), err
}

// sample estimates the matches among size keys from the share of SCAN's first keys that match.
func sample(ctx context.Context, c *goredis.Client, m match, size int64) (uint64, error) {
	keys, _, err := c.Scan(ctx, 0, "*", scanCount).Result()
	if err != nil || len(keys) == 0 {
		return 0, err
	}
	var candidates []string
	for _, k := range keys {
		if m.matches(k) {
			candidates = append(candidates, k)
		}
	}
	matched := len(candidates)
	if len(m.types) > 0 && matched > 0 {
		found, err := typesOf(ctx, c, candidates)
		if err != nil {
			return 0, err
		}
		matched = 0
		for _, r := range found {
			if m.typed(r.typ) {
				matched++
			}
		}
	}
	return uint64(float64(size) * float64(matched) / float64(len(keys))), nil
}

// countMatches counts every key m matches, a SCAN over the database (or one a type, where more than one is asked
// for), which may count a key twice while the server rehashes.
func countMatches(ctx context.Context, c *goredis.Client, m match) (uint64, error) {
	if m.all() {
		n, err := c.DBSize(ctx).Result()
		return uint64(n), err
	}
	if len(m.types) > 1 && !m.named {
		var total uint64
		for _, typ := range m.types {
			one := m
			one.types = []string{typ}
			n, err := countMatches(ctx, c, one)
			if err != nil {
				return 0, err
			}
			total += n
		}
		return total, nil
	}
	var n uint64
	_, err := scan(ctx, c, m, func(keys []string) (bool, error) {
		if m.named || len(m.types) > 1 {
			found, err := typesOf(ctx, c, keys)
			if err != nil {
				return false, err
			}
			for _, r := range found {
				if m.typed(r.typ) {
					n++
				}
			}
			return false, nil
		}
		n += uint64(len(keys))
		return false, nil
	})
	return n, err
}

func (d *DB) Count(ctx context.Context, schema, name string, filters []*dbselectv1.ColumnFilter, where string) (uint64, error) {
	index, err := d.schemaIndex(schema, name)
	if err != nil {
		return 0, err
	}
	m, err := matchOf(filters, where)
	if err != nil {
		return 0, err
	}
	return countMatches(ctx, d.client(index), m)
}

// DistinctValues are a column's values among the first distinctCap keys, the most common first.
func (d *DB) DistinctValues(ctx context.Context, schema, name, column string, limit uint32) ([]*dbselectv1.DistinctValue, bool, error) {
	index, err := d.schemaIndex(schema, name)
	if err != nil {
		return nil, false, err
	}
	at := slices.Index(columnNames, column)
	if at < 0 || column == colValue {
		return nil, false, refused("distinct values are a key's name, type, TTL, or size, not %s", column)
	}
	c := d.client(index)
	var rows []*keyRow
	ended, err := scan(ctx, c, match{pattern: "*"}, func(keys []string) (bool, error) {
		found, err := typesOf(ctx, c, keys)
		rows = append(rows, found...)
		return len(rows) >= distinctCap, err
	})
	if err != nil {
		return nil, false, err
	}
	if column == colSize {
		if err := sizes(ctx, c, rows); err != nil {
			return nil, false, err
		}
	}
	counts := map[string]uint64{}
	cells := map[string]*dbselectv1.Cell{}
	for _, r := range rows {
		cell := r.cells()[at]
		k := strconv.FormatBool(cell.GetIsNull()) + cell.GetText()
		counts[k]++
		cells[k] = cell
	}
	out := make([]*dbselectv1.DistinctValue, 0, len(counts))
	for k, n := range counts {
		out = append(out, dbselectv1.DistinctValue_builder{Value: cells[k], Count: proto.Uint64(n)}.Build())
	}
	slices.SortFunc(out, func(a, b *dbselectv1.DistinctValue) int {
		return cmp.Or(cmp.Compare(b.GetCount(), a.GetCount()), cmp.Compare(a.GetValue().GetText(), b.GetValue().GetText()))
	})
	truncated := !ended || len(out) > int(limit)
	if len(out) > int(limit) {
		out = out[:limit]
	}
	return out, truncated, nil
}
