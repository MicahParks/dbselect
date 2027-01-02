package trino

import (
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestInsertsBytes(t *testing.T) {
	enginetest.InsertsBytes(t, enginetest.Inserted{
		DB:     open(t),
		Schema: schema,
		Create: func(table string) string {
			return "CREATE TABLE " + table + " (id varchar, photo varbinary, seen hyperloglog, spread tdigest, label varchar)"
		},
		Fill: []string{
			`INSERT INTO inserted_from SELECT '1', X'00ff275c10', approx_set(n), tdigest_agg(n), '\x00ff' FROM UNNEST(SEQUENCE(1, 9)) AS t (n)`,
			`INSERT INTO inserted_from VALUES ('2', X'', NULL, NULL, ''), ('3', NULL, NULL, NULL, 'it''s'), ('4', from_hex(array_join(repeat('00ff275c', 5000), '')), NULL, NULL, NULL)`,
		},
		Stored: "id || '|' || coalesce(to_hex(sha256(photo)) || cast(length(photo) AS varchar), 'NULL') || '|' || coalesce(to_hex(cast(seen AS varbinary)), 'NULL') || '|' || coalesce(to_hex(cast(spread AS varbinary)), 'NULL') || '|' || coalesce(label, 'NULL')",
		Found:  []string{"photo", "label"},
	})
}

// A query's result does not say what a qdigest is of.
func TestInsertsQuantiles(t *testing.T) {
	enginetest.InsertsBytes(t, enginetest.Inserted{
		DB:       open(t),
		Schema:   schema,
		PageOnly: true,
		Create:   func(table string) string { return "CREATE TABLE " + table + " (id varchar, spread qdigest(bigint))" },
		Fill:     []string{"INSERT INTO inserted_from SELECT '1', qdigest_agg(n) FROM UNNEST(SEQUENCE(1, 9)) AS t (n)"},
		Stored:   "id || '|' || to_hex(cast(spread AS varbinary))",
	})
}
