package sqlite

import (
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestConditions(t *testing.T) {
	db, _ := prepared(t)
	enginetest.Conditions(t, enginetest.Conditioned{
		DB: db, Schema: Schema,
		Sought: []enginetest.Sought{
			{Type: "INTEGER", Value: "-5", Other: "5"}, {Type: "INTEGER", Value: "9223372036854775807", Other: "9223372036854775806"}, {Type: "INT", Value: "'five'", Other: "5"}, {Type: "INTEGER", Value: "x'00ff'", Other: "5"},
			{Type: "REAL", Value: "0.1", Other: "0.2"}, {Type: "REAL", Value: "862310.84976030188", Other: "862310.84976030200"}, {Type: "REAL", Value: "1e300", Other: "1e299"}, {Type: "REAL", Value: "9e999", Other: "-9e999"}, {Type: "REAL", Value: "5", Other: "6"}, {Type: "INTEGER", Value: "-9e999", Other: "5"},
			{Type: "DECIMAL(10,2)", Value: "1.5", Other: "1.51"}, {Type: "BOOLEAN", Value: "TRUE", Other: "FALSE"}, {Type: "DATETIME", Value: "'2024-01-15 10:30:00'", Other: "'2024-01-15'"}, {Type: "DATE", Value: "20240115", Other: "20240116"}, {Type: "STRING", Value: "'007'", Other: "8"},
			{Type: "TEXT", Value: "'it''s \\'", Other: "'its'"}, {Type: "TEXT", Value: "5", Other: "6"}, {Type: "VARCHAR(5)", Value: "'5.0'", Other: "'5'"}, {Type: "TEXT", Value: "x'00ff'", Other: "'00ff'"}, {Type: "TEXT", Value: "'Inf'", Other: "'-Inf'"},
			{Type: "BLOB", Value: "x'00ff'", Other: "x'00'"}, {Type: "BLOB", Value: "'text'", Other: "x'00'"}, {Type: "BLOB", Value: "5", Other: "6"}, {Type: "BLOB", Value: "'5'", Other: "6"}, {Type: "BLOB", Value: "-1.5", Other: "1.5"},
			{Type: "", Value: "5", Other: "6"}, {Type: "", Value: "'5'", Other: "6"}, {Type: "", Value: "0.1", Other: "0.2"}, {Type: "", Value: "1e300", Other: "1"}, {Type: "", Value: "'1e300'", Other: "1"}, {Type: "", Value: "'007'", Other: "7"}, {Type: "", Value: "'it''s'", Other: "1"}, {Type: "", Value: "x'00ff'", Other: "1"}, {Type: "", Value: "-9e999", Other: "1"}, {Type: "", Value: "862310.84976030188", Other: "862310.84976030200"},
			{Type: "ANY", Value: "5", Other: "6"},
		},
	})
	enginetest.Exec(t, db, "CREATE TABLE strictly (id INTEGER PRIMARY KEY, c ANY) STRICT", "INSERT INTO strictly VALUES (1, 5), (2, '5'), (3, 1.5), (4, '1.5'), (5, x'00ff')",
		"CREATE TABLE counted (n INTEGER)", "INSERT INTO counted VALUES (1), (2)", "CREATE VIEW conditioned_view AS SELECT count(*) AS n, sum(n) / 2.0 AS half, max(n) || '' AS text FROM counted")
	enginetest.Finds(t, db, Schema, "strictly", 20)
	enginetest.Finds(t, db, Schema, "conditioned_view", 20)
}
