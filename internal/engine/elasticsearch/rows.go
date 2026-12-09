package elasticsearch

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// maxWindow is how deep a search pages by from and size: index.max_result_window's default. Past it a browse
// walks by search_after in a point in time.
const maxWindow = 10000

// pitKeepAlive holds a browse's point in time between its pages.
const pitKeepAlive = "5m"

func quoteDouble(parts ...string) string {
	quoted := make([]string, len(parts))
	for i, p := range parts {
		quoted[i] = `"` + strings.ReplaceAll(p, `"`, `""`) + `"`
	}
	return strings.Join(quoted, ".")
}

func quoteBacktick(parts ...string) string {
	quoted := make([]string, len(parts))
	for i, p := range parts {
		quoted[i] = "`" + strings.ReplaceAll(p, "`", "``") + "`"
	}
	return strings.Join(quoted, ".")
}

// quote is a name of the engine's SQL: a field's dotted name is one identifier.
func (d *DB) quote(name string) string {
	if d.openSearch() {
		return quoteBacktick(name)
	}
	return quoteDouble(name)
}

// castTypes are OpenSearch's SQL types a parameter is cast to for a field of a mapping's type: it compares no text
// with a number, a time, or an address.
var castTypes = map[string]string{
	"byte": "INTEGER", "short": "INTEGER", "integer": "INTEGER", "long": "LONG", "unsigned_long": "LONG",
	"float": "FLOAT", "half_float": "FLOAT", "double": "DOUBLE", "scaled_float": "DOUBLE",
	"boolean": "BOOLEAN", "date": "TIMESTAMP", "date_nanos": "TIMESTAMP", "ip": "IP",
}

// dialectOf is how a browse of fields is written. Elasticsearch's matches a pattern against a field as lower-case
// text, a text field's keyword multi-field in its place, since its SQL casts no analyzed text; its LIKE minds case,
// so a contains filter's text is folded first (folded). OpenSearch's LIKE ignores case and takes a backslash as
// its escape, with no ESCAPE clause, and a parameter is cast to its field's type.
func (d *DB) dialectOf(fields []field) engine.Dialect {
	byQuoted := make(map[string]field, len(fields))
	byName := make(map[string]field, len(fields))
	for _, f := range fields {
		byQuoted[d.quote(f.name)], byName[f.name] = f, f
	}
	if d.openSearch() {
		return engine.Dialect{
			Quote: quoteBacktick,
			Param: func(int) string { return "?" },
			Text: func(expr string) string {
				if t := byQuoted[expr].typ; t == "keyword" || t == "text" {
					return expr
				}
				return "CAST(" + expr + " AS STRING)"
			},
			Like: "LIKE",
			Value: func(column, param string) string {
				if t, ok := castTypes[byName[column].typ]; ok {
					return "CAST(" + param + " AS " + t + ")"
				}
				return param
			},
			Day:            func(param string) string { return "CAST(" + param + " AS DATE)" },
			NextDay:        func(param string) string { return "DATE_ADD(CAST(" + param + " AS DATE), INTERVAL 1 DAY)" },
			Escape:         '\\',
			NoEscapeClause: true,
		}
	}
	return engine.Dialect{
		Quote: quoteDouble,
		Param: func(int) string { return "?" },
		Text: func(expr string) string {
			if f := byQuoted[expr]; f.typ == "text" && f.keyword != "" {
				expr = quoteDouble(f.keyword)
			}
			return "LCASE(CAST(" + expr + " AS VARCHAR))"
		},
		Like:    "LIKE",
		Day:     func(param string) string { return "CAST(" + param + " AS DATE)" },
		NextDay: func(param string) string { return "CAST(" + param + " AS DATE) + INTERVAL 1 DAY" },
	}
}

// folded is filters with each contains filter's text in lower case, for Elasticsearch, which matches it against a
// field folded so.
func (d *DB) folded(filters []*dbselectv1.ColumnFilter) []*dbselectv1.ColumnFilter {
	if d.openSearch() {
		return filters
	}
	out := make([]*dbselectv1.ColumnFilter, len(filters))
	for i, f := range filters {
		if f.HasContains() {
			f = proto.CloneOf(f)
			f.SetContains(strings.ToLower(f.GetContains()))
		}
		out[i] = f
	}
	return out
}

// selectOf is a browse's statement: its fields from the relation, its filters, and its order, with no limit.
func (d *DB) selectOf(name string, cols []field, all []field, filters []*dbselectv1.ColumnFilter, where string, sort []*dbselectv1.SortKey) (string, []string, error) {
	dialect := d.dialectOf(all)
	cond, args, err := dialect.Predicate(d.folded(filters), where)
	if err != nil {
		return "", nil, err
	}
	quoted := make([]string, len(cols))
	for i, c := range cols {
		quoted[i] = d.quote(c.name)
	}
	return "SELECT " + strings.Join(quoted, ", ") + " FROM " + d.quote(name) + cond + dialect.OrderBy(sort), args, nil
}

func (d *DB) Rows(ctx context.Context, p engine.RowsParams) (*dbselectv1.ResultSet, *dbselectv1.RowCount, error) {
	result, total, _, err := d.RowsPage(ctx, p)
	return result, total, err
}

// RowsPage is a page of a relation's documents. OpenSearch's SQL takes an offset. Elasticsearch's takes none, so
// its statement is turned into a search by _sql/translate, which pages by from and size to maxWindow, and past it
// by search_after in a point in time, whose place the next page's token holds.
func (d *DB) RowsPage(ctx context.Context, p engine.RowsParams) (*dbselectv1.ResultSet, *dbselectv1.RowCount, string, error) {
	_, fields, _, err := d.found(ctx, p.Schema, p.Name)
	if err != nil {
		return nil, nil, "", err
	}
	cols := d.columns(fields)
	query, args, err := d.selectOf(p.Name, cols, fields, p.Filters, p.Where, p.Sort)
	if err != nil {
		return nil, nil, "", err
	}
	columns := make([]*dbselectv1.ResultColumn, len(cols))
	for i, c := range cols {
		columns[i] = resultColumn(c.name, c.typ)
	}
	if d.openSearch() {
		rows, total, err := d.openSearchRows(ctx, p, query, args)
		if err != nil {
			return nil, nil, "", err
		}
		return dbselectv1.ResultSet_builder{Columns: columns, Rows: rows}.Build(), total, "", nil
	}
	rows, total, next, err := d.searchRows(ctx, p, cols, query, args)
	if err != nil {
		return nil, nil, "", err
	}
	return dbselectv1.ResultSet_builder{Columns: columns, Rows: rows}.Build(), total, next, nil
}

func (d *DB) openSearchRows(ctx context.Context, p engine.RowsParams, query string, args []string) ([]*dbselectv1.Row, *dbselectv1.RowCount, error) {
	limited := fmt.Sprintf("%s LIMIT %d OFFSET %d", query, p.Limit, p.Offset)
	page, err := d.readAll(ctx, limited, args)
	if err != nil {
		return nil, nil, err
	}
	rows := make([]*dbselectv1.Row, len(page.rows))
	for i, values := range page.rows {
		cells := make([]*dbselectv1.Cell, len(values))
		for j, v := range values {
			cells[j] = textOf(v)
		}
		rows[i] = dbselectv1.Row_builder{Cells: cells}.Build()
	}
	n, err := d.Count(ctx, p.Schema, p.Name, p.Filters, p.Where)
	if err != nil {
		return nil, nil, err
	}
	return rows, dbselectv1.RowCount_builder{Value: proto.Uint64(n), Exact: proto.Bool(true)}.Build(), nil
}

// token is where a page past maxWindow starts: the point in time it reads, and the sort values of the document
// before it.
type token struct {
	PIT   string            `json:"pit"`
	After []json.RawMessage `json:"after"`
}

func (t token) String() string {
	b, _ := json.Marshal(t)
	return base64.RawURLEncoding.EncodeToString(b)
}

func tokenOf(s string) (token, bool) {
	var t token
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil || json.Unmarshal(b, &t) != nil || t.PIT == "" || len(t.After) == 0 {
		return token{}, false
	}
	return t, true
}

// searchAnswer is a search's documents and count, and the point in time it read where it read one.
type searchAnswer struct {
	PITID string `json:"pit_id"`
	Hits  struct {
		Total struct {
			Value json.Number `json:"value"`
		} `json:"total"`
		Hits []struct {
			Fields map[string][]json.RawMessage `json:"fields"`
			Sort   []json.RawMessage            `json:"sort"`
		} `json:"hits"`
	} `json:"hits"`
}

// geoTypes are the fields the fields API writes as GeoJSON, which a browse asks for as WKT, as the SQL writes them.
var geoTypes = map[string]bool{"geo_point": true, "geo_shape": true, "point": true, "shape": true}

// searchOf translates a browse's statement into a search: its query, sort, and fields, the fields' formats the
// SQL's own.
func (d *DB) searchOf(ctx context.Context, cols []field, query string, args []string) (map[string]any, error) {
	body := map[string]any{"query": query}
	if len(args) > 0 {
		body["params"] = args
	}
	var search map[string]any
	if _, err := d.client.do(ctx, request{method: http.MethodPost, path: "/_sql/translate", body: body}, &search); err != nil {
		return nil, err
	}
	types := make(map[string]string, len(cols))
	for _, c := range cols {
		types[c.name] = c.typ
	}
	if fields, ok := search["fields"].([]any); ok {
		for _, f := range fields {
			if entry, ok := f.(map[string]any); ok && geoTypes[types[fmt.Sprint(entry["field"])]] {
				entry["format"] = "wkt"
			}
		}
	}
	delete(search, "size")
	search["track_total_hits"] = true
	return search, nil
}

func (d *DB) searchRows(ctx context.Context, p engine.RowsParams, cols []field, query string, args []string) ([]*dbselectv1.Row, *dbselectv1.RowCount, string, error) {
	search, err := d.searchOf(ctx, cols, query, args)
	if err != nil {
		return nil, nil, "", err
	}
	limit := int(p.Limit)
	var answer searchAnswer
	if t, ok := tokenOf(p.PageToken); ok {
		answer, err = d.searchAfter(ctx, search, t, limit)
		if err == nil {
			return d.searchPage(answer, cols, limit, true)
		}
		var refused *httpError
		if !errors.As(err, &refused) || refused.status != http.StatusNotFound && refused.kind != "search_phase_execution_exception" {
			return nil, nil, "", err
		}
	}
	if p.Offset+uint64(limit) <= maxWindow {
		search["from"], search["size"] = p.Offset, limit
		path := "/" + url.PathEscape(p.Name) + "/_search"
		if _, err := d.client.do(ctx, request{method: http.MethodPost, path: path, body: search}, &answer); err != nil {
			return nil, nil, "", err
		}
		return d.searchPage(answer, cols, limit, false)
	}
	answer, err = d.walk(ctx, p.Name, search, p.Offset, limit)
	if err != nil {
		return nil, nil, "", err
	}
	return d.searchPage(answer, cols, limit, true)
}

// searchPage is a search's documents as rows, and the next page's token where the search read a point in time and
// there is a next page.
func (d *DB) searchPage(answer searchAnswer, cols []field, limit int, paged bool) ([]*dbselectv1.Row, *dbselectv1.RowCount, string, error) {
	hits := answer.Hits.Hits
	rows := make([]*dbselectv1.Row, len(hits))
	for i, h := range hits {
		cells := make([]*dbselectv1.Cell, len(cols))
		for j, c := range cols {
			cells[j] = valuesOf(h.Fields[c.name])
		}
		rows[i] = dbselectv1.Row_builder{Cells: cells}.Build()
	}
	total, _ := strconv.ParseUint(answer.Hits.Total.Value.String(), 10, 64)
	count := dbselectv1.RowCount_builder{Value: proto.Uint64(total), Exact: proto.Bool(true)}.Build()
	next := ""
	if paged && len(hits) == limit && limit > 0 && answer.PITID != "" {
		next = token{PIT: answer.PITID, After: hits[len(hits)-1].Sort}.String()
	}
	return rows, count, next, nil
}

// searchAfter reads the page after a token's place in its point in time.
func (d *DB) searchAfter(ctx context.Context, search map[string]any, t token, size int) (searchAnswer, error) {
	body := make(map[string]any, len(search)+3)
	for k, v := range search {
		body[k] = v
	}
	body["pit"] = map[string]string{"id": t.PIT, "keep_alive": pitKeepAlive}
	body["search_after"] = t.After
	body["size"] = size
	var answer searchAnswer
	_, err := d.client.do(ctx, request{method: http.MethodPost, path: "/_search", body: body}, &answer)
	return answer, err
}

// walk reads a page past maxWindow from the start: a point in time opened on the relation, its documents skipped
// by search_after a window at a time with no field read, then the page.
func (d *DB) walk(ctx context.Context, name string, search map[string]any, offset uint64, size int) (searchAnswer, error) {
	var opened struct {
		ID string `json:"id"`
	}
	path := "/" + url.PathEscape(name) + "/_pit?keep_alive=" + pitKeepAlive
	if _, err := d.client.do(ctx, request{method: http.MethodPost, path: path}, &opened); err != nil {
		return searchAnswer{}, err
	}
	skip := make(map[string]any, len(search))
	for k, v := range search {
		skip[k] = v
	}
	delete(skip, "fields")
	skip["track_total_hits"] = false
	t := token{PIT: opened.ID}
	for offset > 0 {
		n := min(offset, maxWindow)
		var answer searchAnswer
		var err error
		if t.After == nil {
			body := make(map[string]any, len(skip)+2)
			for k, v := range skip {
				body[k] = v
			}
			body["pit"] = map[string]string{"id": t.PIT, "keep_alive": pitKeepAlive}
			body["size"] = n
			_, err = d.client.do(ctx, request{method: http.MethodPost, path: "/_search", body: body}, &answer)
		} else {
			answer, err = d.searchAfter(ctx, skip, t, int(n))
		}
		if err != nil {
			return searchAnswer{}, err
		}
		hits := answer.Hits.Hits
		if answer.PITID != "" {
			t.PIT = answer.PITID
		}
		if uint64(len(hits)) < n {
			return searchAnswer{PITID: t.PIT}, nil
		}
		t.After = hits[len(hits)-1].Sort
		offset -= n
	}
	return d.searchAfter(ctx, search, t, size)
}

func (d *DB) Count(ctx context.Context, schema, name string, filters []*dbselectv1.ColumnFilter, where string) (uint64, error) {
	_, fields, _, err := d.found(ctx, schema, name)
	if err != nil {
		return 0, err
	}
	dialect := d.dialectOf(fields)
	cond, args, err := dialect.Predicate(d.folded(filters), where)
	if err != nil {
		return 0, err
	}
	page, err := d.readAll(ctx, "SELECT COUNT(*) FROM "+d.quote(name)+cond, args)
	if err != nil {
		return 0, err
	}
	if len(page.rows) != 1 || len(page.rows[0]) != 1 {
		return 0, fmt.Errorf("a count answered %d rows", len(page.rows))
	}
	return strconv.ParseUint(textOf(page.rows[0][0]).GetText(), 10, 64)
}

// DistinctValues groups by the field itself, a field of several values counted under each, as a browse shows it
// where it holds one.
func (d *DB) DistinctValues(ctx context.Context, schema, name, columnName string, limit uint32) ([]*dbselectv1.DistinctValue, bool, error) {
	if _, _, _, err := d.found(ctx, schema, name); err != nil {
		return nil, false, err
	}
	col := d.quote(columnName)
	query := fmt.Sprintf("SELECT %s, COUNT(*) FROM %s GROUP BY %s ORDER BY COUNT(*) DESC, %s LIMIT %d",
		col, d.quote(name), col, col, limit+1)
	page, err := d.readAll(ctx, query, nil)
	if err != nil {
		return nil, false, err
	}
	rows := page.rows
	truncated := uint32(len(rows)) > limit
	if truncated {
		rows = rows[:limit]
	}
	values := make([]*dbselectv1.DistinctValue, len(rows))
	for i, row := range rows {
		n, _ := strconv.ParseUint(textOf(row[1]).GetText(), 10, 64)
		values[i] = dbselectv1.DistinctValue_builder{Value: textOf(row[0]), Count: proto.Uint64(n)}.Build()
	}
	return values, truncated, nil
}
