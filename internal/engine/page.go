package engine

import (
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// Page is how a browse reads one page by offset: its order, and the rows of that order it takes.
type Page struct {
	// OrderBy is the page's ORDER BY clause, empty where the rows come in the database's own order.
	OrderBy string
	Offset  uint64
	Limit   uint32
	// reversed is a page read from the end of the row key's order, its last row first.
	reversed bool
}

// Counted is the count a page is read by: the exact one the caller already holds, else what count reads.
func (p RowsParams) Counted(count func() (*dbselectv1.RowCount, error)) (*dbselectv1.RowCount, error) {
	if p.Total > 0 {
		return exactly(p.Total), nil
	}
	return count()
}

// Page is how p's page is read from a relation of total rows that an edit finds by key. The rows come in the
// order the customer chose, then in the key's, so rows that tie keep their places from page to page; with no order
// chosen, in the key's alone, so a page holds the same rows each read. A relation without a key keeps the order
// chosen, or the database's own. A page in the key's order nearer the last row than the first is read from the end
// where total is exact, since a database walks to an offset row by row: an estimate would put that page's rows
// wrong by as many as it is off, so under one every page is read from the start.
func (d Dialect) Page(p RowsParams, key []string, total *dbselectv1.RowCount) Page {
	page := Page{Offset: p.Offset, Limit: p.Limit}
	if len(p.Sort) == 0 && len(key) > 0 && total.GetExact() {
		if rest := total.GetValue() - min(p.Offset, total.GetValue()); rest > 0 && rest <= p.Offset {
			page.Limit = uint32(min(uint64(p.Limit), rest))
			page.Offset = rest - uint64(page.Limit)
			page.reversed = true
		}
	}
	if order := d.tieBroken(p.Sort, key, page.reversed); len(order) > 0 {
		page.OrderBy = " ORDER BY " + strings.Join(order, ", ")
	}
	return page
}

// tieBroken is sort followed by the key's columns it does not name, each in the direction of sort's last column:
// an index that holds the sort and the key serves both directions. With no sort, descending is the key's direction.
// A key's column sort names is in it again where its text can tie in sort's order and not by its bytes (Loose.Bytewise).
func (d Dialect) tieBroken(sort []*dbselectv1.SortKey, key []string, descending bool) []string {
	if len(sort) > 0 {
		descending = sort[len(sort)-1].GetDescending()
	}
	var ties []*dbselectv1.SortKey
	for _, column := range key {
		named := slices.ContainsFunc(sort, func(s *dbselectv1.SortKey) bool { return s.GetColumn() == column })
		if !named || d.loose[column].Bytewise != nil {
			ties = append(ties, dbselectv1.SortKey_builder{Column: proto.String(column), Descending: proto.Bool(descending)}.Build())
		}
	}
	return append(d.ordered(sort, func(_, expr string) string { return expr }), d.ordered(ties, d.bytewise)...)
}

// Count puts the rows read for the page in its order and returns the relation's count as they leave it. A read
// that ran out of rows counted them all. Where the rows show the count to be wrong, a page that holds none where
// it put some or a full page past its last, they are counted by exact, so the pager ends where the rows do.
func (pg Page) Count(result *dbselectv1.ResultSet, total *dbselectv1.RowCount, exact func() (uint64, error)) (*dbselectv1.RowCount, error) {
	rows := result.GetRows()
	n := uint64(len(rows))
	counted := func() (*dbselectv1.RowCount, error) {
		count, err := exact()
		if err != nil {
			return nil, err
		}
		return exactly(count), nil
	}
	switch {
	case n == 0 && pg.Offset > 0:
		if total.GetExact() && !pg.reversed && pg.Offset >= total.GetValue() {
			return total, nil
		}
		return counted()
	case n < uint64(pg.Limit):
		if pg.reversed {
			// The page asked for starts past the last row.
			result.SetRows(nil)
		}
		return exactly(pg.Offset + n), nil
	case pg.reversed:
		slices.Reverse(rows)
	case pg.Offset+n > total.GetValue():
		return counted()
	}
	return total, nil
}

func exactly(n uint64) *dbselectv1.RowCount {
	return dbselectv1.RowCount_builder{Value: proto.Uint64(n), Exact: proto.Bool(true)}.Build()
}
