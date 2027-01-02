package mysql

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// TestInexact holds the rare values whose text stores another to what an edit says of them, and the common ones beside
// them to nothing.
func TestInexact(t *testing.T) {
	t.Parallel()
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			db := open(t, server.env, false)
			const zone = "SET SESSION time_zone = 'America/New_York'"
			there, err := Driver{}.open(t.Context(), engine.Params{URL: os.Getenv(server.env), PoolSize: 2, ConnectTimeout: 10 * time.Second}, zone)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(there.Close)
			enginetest.Inexact(t, enginetest.Inexactness{
				DB: there, Schema: schema, Session: []string{"SET SESSION time_zone = '+00:00'"}, Stored: func(string) string { return "UNIX_TIMESTAMP(c)" },
				Values: []enginetest.Rare{
					{Type: "TIMESTAMP NULL", Value: "'2024-11-03 06:30:00'", Page: laterTime}, {Type: "TIMESTAMP(3) NULL", Value: "'2024-11-03 06:30:00.125'", Page: laterTime},
					{Type: "TIMESTAMP(3) NULL", Value: "'2024-11-03 05:30:00.125'"}, {Type: "TIMESTAMP NULL", Value: "'2024-11-03 07:30:00'"}, {Type: "TIMESTAMP NULL", Value: "'2024-07-01 06:30:00'"}, {Type: "DATETIME", Value: "'2024-11-03 01:30:00'"},
				},
			})
			if strings.HasPrefix(name, "Maria") {
				return
			}
			rare := []enginetest.Rare{
				{Type: "JSON", Value: "JSON_OBJECT('d', DATE'2026-01-02')", Page: "the JSON's dates become text"},
				{Type: "JSON", Value: "JSON_ARRAY(1, JSON_OBJECT('a', JSON_ARRAY(TIMESTAMP'2026-01-02 03:04:05', TIME'-10:20:30')))", Page: "the JSON's dates and times become text"},
				{Type: "JSON", Value: "JSON_OBJECT('b', x'00ff', 'n', 1.50)", Page: "the JSON's bytes become text, and its DECIMALs become DOUBLEs", Query: "the JSON's bytes become text, and its DECIMALs become DOUBLEs"},
				{Type: "JSON", Value: "JSON_ARRAY(CAST(1 AS DECIMAL(5, 1)), 1.25)", Page: "the JSON's DECIMALs become DOUBLEs"},
				{Type: "JSON", Value: "CAST(CAST('2026-01-02' AS DATE) AS JSON)", Page: "the JSON's dates become text"},
				{Type: "JSON", Value: `'{"d": "2026-01-02", "t": "10:20:30.000000", "n": [1.5, 1.0, 1e10, 5, 18446744073709551615], "b": "AP8=", "x": {"y": null, "z": " 1.50 "}}'`},
				{Type: "JSON", Value: `'"2026-01-02 03:04:05.000000"'`},
			}
			enginetest.Inexact(t, enginetest.Inexactness{DB: db.wrap(), Schema: schema, Values: rare, Stored: func(string) string {
				return "(SELECT GROUP_CONCAT(JSON_TYPE(held.v)) FROM JSON_TABLE(JSON_EXTRACT(c, '$', '$**.*', '$**[*]'), '$[*]' COLUMNS (v JSON PATH '$')) held)"
			}})
		})
	}
}
