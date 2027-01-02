package elasticsearch

import (
	"encoding/json"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// literalsFile holds cells as the servers show them, and the literal the page copies each as, which the page's own test
// holds it to. UPDATE_PARITY=1 adds a cell that is not in it, and the page's test then writes its literal.
const literalsFile = "testdata/literals.json"

type shownLiteral struct {
	Engine   string `json:"engine"`
	DataType string `json:"dataType"`
	Category string `json:"category"`
	Value    string `json:"value"`
	Literal  string `json:"literal"`
}

func readLiterals(t *testing.T) []shownLiteral {
	t.Helper()
	b, err := os.ReadFile(literalsFile)
	if err != nil {
		t.Fatal(err)
	}
	var out []shownLiteral
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// TestLiterals finds a document by the literal of each of its fields, as a table's page and as a query's result show it.
func TestLiterals(t *testing.T) {
	const index = "dbselect_literals"
	known := readLiterals(t)
	for name, raw := range servers(t) {
		t.Run(name, func(t *testing.T) {
			c := clusterOf(t, raw)
			c.do(t, http.MethodDelete, "/"+index, "", "", http.StatusNotFound)
			t.Cleanup(func() { c.do(t, http.MethodDelete, "/"+index, "", "", http.StatusNotFound) })
			c.do(t, http.MethodPut, "/"+index, "application/json", `{"mappings":{"properties":{
				"b":{"type":"byte"},"l":{"type":"long"},"d":{"type":"double"},"sc":{"type":"scaled_float","scaling_factor":100},
				"at":{"type":"date"},"nanos":{"type":"date_nanos"},"yes":{"type":"boolean"},"k":{"type":"keyword"},"ip":{"type":"ip"}}}}`)
			c.do(t, http.MethodPost, "/"+index+"/_bulk?refresh=true", "application/x-ndjson", `{"index":{"_id":"1"}}
{"b":-5,"l":-9223372036854775808,"d":0.1,"sc":1.25,"at":"2026-01-31T10:30:00.123Z","nanos":"2026-01-31T10:30:00.123456789Z","yes":true,"k":"it's","ip":"10.0.0.1"}
{"index":{"_id":"2"}}
{"b":5,"l":9223372036854775807,"d":1e300,"sc":-0.01,"at":"1815-12-10","nanos":"2026-01-31T10:30:00Z","yes":false,"k":"36","ip":"::1"}
`)
			db := openURL(t, engine.Params{URL: raw})
			page, _, err := db.Rows(t.Context(), engine.RowsParams{Schema: db.Info().DefaultSchema, Name: index, Limit: 10})
			if err != nil {
				t.Fatal(err)
			}
			fields := []string{"b", "l", "d", "sc", "at", "nanos", "yes", "k", "ip", "CAST(at AS DATE)", "CAST(at AS TIME)"}
			result, err := execute(t, db, engine.ExecParams{SQL: "SELECT " + strings.Join(fields, ", ") + " FROM " + index})
			if err != nil || len(result.failed) > 0 || len(result.rows) != 2 || len(page.GetRows()) != 2 {
				t.Fatalf("%v, %v, %q", err, result.failed, result.rows)
			}
			finds := func(field string, column *dbselectv1.ResultColumn, value string) {
				t.Helper()
				cell := shownLiteral{
					Engine:   strings.TrimPrefix(db.Info().Engine.String(), "ENGINE_"),
					DataType: column.GetDataType(),
					Category: strings.TrimPrefix(column.GetCategory().String(), "TYPE_CATEGORY_"),
					Value:    value,
				}
				at := slices.IndexFunc(known, func(k shownLiteral) bool { k.Literal = ""; return k == cell })
				if os.Getenv("UPDATE_PARITY") != "" {
					if at < 0 {
						known = append(known, cell)
					}
					return
				}
				if at < 0 {
					t.Errorf("%s holds no %+v: run with UPDATE_PARITY=1, and then the page's test", literalsFile, cell)
					return
				}
				where := field + " = " + known[at].Literal
				found, err := execute(t, db, engine.ExecParams{SQL: "SELECT k FROM " + index + " WHERE " + where})
				if err != nil || len(found.failed) > 0 || len(found.rows) != 1 {
					t.Errorf("%s, a %s, finds %d rows: %v %v", where, cell.DataType, len(found.rows), err, found.failed)
				}
			}
			for _, row := range texts(page) {
				for i, column := range page.GetColumns() {
					finds(column.GetName(), column, row[i])
				}
			}
			for _, row := range result.rows {
				for i, column := range result.columns {
					finds(fields[i], column, row[i])
				}
			}
		})
	}
	if os.Getenv("UPDATE_PARITY") != "" {
		b, err := json.MarshalIndent(known, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(literalsFile, append(b, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
