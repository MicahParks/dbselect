package clickhouse

import (
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestInsertsBytes(t *testing.T) {
	for _, protocol := range []string{"native", protocolHTTP} {
		t.Run(protocol, func(t *testing.T) {
			enginetest.InsertsBytes(t, enginetest.Inserted{
				DB:     open(t, protocol),
				Schema: "dbselect",
				Create: func(table string) string {
					return "CREATE TABLE " + table + " (id UInt8, s String, f FixedString(4), wide FixedString(16), n Nullable(String), l LowCardinality(String), ln LowCardinality(Nullable(FixedString(4))), big String) ENGINE = MergeTree ORDER BY id"
				},
				Fill: []string{
					`INSERT INTO inserted_from SELECT 1, unhex('00ff275c10'), unhex('00ff'), unhex('20010db8ff'), unhex('ff'), unhex('c328'), unhex('ffffffff'), repeat(unhex('00ff275c'), 50000)`,
					`INSERT INTO inserted_from VALUES (2, '\\x4142', 'abcd', 'it''s', NULL, '\\x', NULL, ''), (3, '', '', '', '', '', '', '\\x')`,
					`INSERT INTO inserted_from SELECT 4, unhex('eda080'), '', '', 'C:\\temp', 'é', '\\x00', unhex('ff')`,
				},
				Stored: "concat(toString(id), '|', hex(s), '|', hex(f), '|', hex(wide), '|', ifNull(hex(n), 'NULL'), '|', hex(l), '|', ifNull(hex(ln), 'NULL'), '|', toString(length(big)), lower(hex(SHA256(big))))",
				Found:  []string{"s", "f", "wide", "n", "l", "ln"},
			})
		})
	}
}

func TestInsertsStates(t *testing.T) {
	enginetest.InsertsBytes(t, enginetest.Inserted{
		DB:       open(t, "native"),
		Schema:   "dbselect",
		PageOnly: true,
		Create: func(table string) string {
			return "CREATE TABLE " + table + " (id UInt8, total AggregateFunction(sum, UInt64), seen AggregateFunction(uniq, String), least AggregateFunction(min, String)) ENGINE = MergeTree ORDER BY id"
		},
		Fill: []string{
			"INSERT INTO inserted_from SELECT 1, sumState(toUInt64(300)), uniqState('a'), minState('it''s') FROM numbers(3)",
			"INSERT INTO inserted_from SELECT 2, sumState(number), uniqState(toString(number)), minState(unhex('00ff')) FROM numbers(5)",
			// The bytes of its state are text by chance.
			"INSERT INTO inserted_from SELECT 3, sumState(toUInt64(5208208757389214273)), uniqState(''), minState('') FROM numbers(1)",
		},
		Stored: "concat(toString(id), '|', toString(finalizeAggregation(total)), '|', toString(finalizeAggregation(seen)), '|', hex(finalizeAggregation(least)))",
	})
}
