package elasticsearch

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
)

// fetchSize is the rows of a page of Elasticsearch's SQL, its own default.
const fetchSize = 1000

var errCursor = errors.New("the server sent a page without the columns of its statement")

// sqlRequest is one statement for the SQL endpoint, with its parameters as text.
type sqlRequest struct {
	query    string
	params   []string
	opaqueID string
}

// column is a result's column as the SQL endpoint names and types it.
type column struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

// page is one page of a statement's rows, and the cursor of the next where there is one.
type page struct {
	columns []column
	rows    [][]json.RawMessage
	cursor  string
}

// sqlAnswer is either endpoint's answer: Elasticsearch's columns and rows, OpenSearch's JDBC format's schema and
// datarows.
type sqlAnswer struct {
	Columns  []column            `json:"columns"`
	Schema   []column            `json:"schema"`
	Rows     [][]json.RawMessage `json:"rows"`
	DataRows [][]json.RawMessage `json:"datarows"`
	Cursor   string              `json:"cursor"`
}

func (a sqlAnswer) page() page {
	p := page{columns: a.Columns, rows: a.Rows, cursor: a.Cursor}
	if a.Schema != nil || a.DataRows != nil {
		p.columns, p.rows = a.Schema, a.DataRows
	}
	return p
}

// sqlPath is the SQL endpoint: Elasticsearch's _sql, or OpenSearch's SQL plugin in its JDBC format, the one that
// keeps an object and an array whole.
func (d *DB) sqlPath() string {
	if d.openSearch() {
		return "/_plugins/_sql?format=jdbc"
	}
	return "/_sql?format=json"
}

// sql runs one statement and reads its first page. Elasticsearch takes a field of several values as its first
// (field_multi_value_leniency), where it would refuse the statement, and pages by fetch_size. OpenSearch is sent no
// fetch_size, which would hand an aggregation to its legacy engine: it answers at most plugins.query.size_limit rows.
func (d *DB) sql(ctx context.Context, r sqlRequest) (page, error) {
	body := map[string]any{"query": r.query}
	if d.openSearch() {
		if len(r.params) > 0 {
			params := make([]map[string]string, len(r.params))
			for i, v := range r.params {
				params[i] = map[string]string{"type": "string", "value": v}
			}
			body["parameters"] = params
		}
	} else {
		body["fetch_size"] = fetchSize
		body["field_multi_value_leniency"] = true
		if len(r.params) > 0 {
			body["params"] = r.params
		}
	}
	var answer sqlAnswer
	if _, err := d.client.do(ctx, request{method: http.MethodPost, path: d.sqlPath(), body: body, opaqueID: r.opaqueID}, &answer); err != nil {
		return page{}, err
	}
	p := answer.page()
	if p.columns == nil {
		return p, errCursor
	}
	return p, nil
}

// next reads the page after one, by its cursor.
func (d *DB) next(ctx context.Context, cursor, opaqueID string) (page, error) {
	var answer sqlAnswer
	_, err := d.client.do(ctx, request{method: http.MethodPost, path: d.sqlPath(), body: map[string]string{"cursor": cursor}, opaqueID: opaqueID}, &answer)
	return answer.page(), err
}

// closeCursor frees what the server holds for a cursor not read to its end. It outlives the run's context, which
// may be what ended it.
func (d *DB) closeCursor(cursor string) {
	if cursor == "" {
		return
	}
	path := "/_sql/close"
	if d.openSearch() {
		path = "/_plugins/_sql/close"
	}
	ctx, cancel := context.WithTimeout(context.Background(), closeTimeout)
	defer cancel()
	_, _ = d.client.do(ctx, request{method: http.MethodPost, path: path, body: map[string]string{"cursor": cursor}}, nil)
}

// readAll runs a statement of the app's own and reads every page.
func (d *DB) readAll(ctx context.Context, query string, params []string) (page, error) {
	p, err := d.sql(ctx, sqlRequest{query: query, params: params})
	if err != nil {
		return p, err
	}
	for cursor := p.cursor; cursor != "" && !d.openSearch(); {
		more, err := d.next(ctx, cursor, "")
		if err != nil {
			d.closeCursor(cursor)
			return p, err
		}
		p.rows = append(p.rows, more.rows...)
		cursor = more.cursor
	}
	if d.openSearch() {
		d.closeCursor(p.cursor)
	}
	p.cursor = ""
	return p, nil
}
