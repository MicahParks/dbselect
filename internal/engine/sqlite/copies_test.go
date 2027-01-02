package sqlite

import (
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

var copied = []enginetest.Sought{
	{Type: "INTEGER", Value: "-5"}, {Type: "INTEGER", Value: "9223372036854775807"}, {Type: "INTEGER", Value: "-9223372036854775808"}, {Type: "INT", Value: "'five'"}, {Type: "INTEGER", Value: "x'00ff'"}, {Type: "INTEGER", Value: "-9e999"}, {Type: "INTEGER", Value: "'Inf'"}, {Type: "INTEGER", Value: "1.5"}, {Type: "INTEGER", Value: "'0x10'"},
	{Type: "REAL", Value: "0.1"}, {Type: "REAL", Value: "862310.84976030188"}, {Type: "REAL", Value: "1e300"}, {Type: "REAL", Value: "9e999"}, {Type: "REAL", Value: "5"}, {Type: "REAL", Value: "-4.9e-324"}, {Type: "REAL", Value: "-0.0"}, {Type: "REAL", Value: "'-Inf'"}, {Type: "REAL", Value: `'\x00ff'`},
	{Type: "DECIMAL(10,2)", Value: "1.5"}, {Type: "BOOLEAN", Value: "TRUE"}, {Type: "DATETIME", Value: "'2024-01-15 10:30:00'"}, {Type: "DATE", Value: "20240115"}, {Type: "STRING", Value: "'007'"}, {Type: "NUMERIC", Value: "'1e1000'"},
	{Type: "TEXT", Value: `'it''s \'`}, {Type: "TEXT", Value: "5"}, {Type: "VARCHAR(5)", Value: "'5.0'"}, {Type: "TEXT", Value: "x'00ff'"}, {Type: "TEXT", Value: `'\x00ff'`}, {Type: "TEXT", Value: `'\x00FF'`}, {Type: "TEXT", Value: "'Inf'"}, {Type: "TEXT", Value: "''"}, {Type: "TEXT", Value: "x''"}, {Type: "TEXT", Value: `'\x'`}, {Type: "TEXT", Value: "'a' || char(0) || 'b'"}, {Type: "TEXT", Value: "char(0)"}, {Type: "TEXT", Value: "CAST(x'ff41' AS TEXT)"}, {Type: "TEXT", Value: "'a' || char(13, 10) || 'b ' || char(128512)"},
	{Type: "BLOB", Value: "x'00ff'"}, {Type: "BLOB", Value: "'text'"}, {Type: "BLOB", Value: "5"}, {Type: "BLOB", Value: "'5'"}, {Type: "BLOB", Value: "-1.5"}, {Type: "BLOB", Value: `'\x00ff'`}, {Type: "BLOB", Value: `'\xABC'`}, {Type: "BLOB", Value: "-9e999"}, {Type: "BLOB", Value: "'-Inf'"}, {Type: "BLOB", Value: "x''"},
	{Type: "", Value: "5"}, {Type: "", Value: "'5'"}, {Type: "", Value: "0.1"}, {Type: "", Value: "1e300"}, {Type: "", Value: "'1e300'"}, {Type: "", Value: "'1.0e+300'"}, {Type: "", Value: "'007'"}, {Type: "", Value: "'it''s'"}, {Type: "", Value: "x'00ff'"}, {Type: "", Value: `'\x00ff'`}, {Type: "", Value: "-9e999"}, {Type: "", Value: "'Inf'"}, {Type: "", Value: "862310.84976030188"}, {Type: "", Value: "2.0"}, {Type: "", Value: "'2.0'"},
	{Type: "ANY", Value: "5"}, {Type: "ANY", Value: "'5'"},
}

func TestCopies(t *testing.T) {
	db, _ := prepared(t)
	stored := func(string) string { return "typeof(c) || '|' || quote(c) || '|' || hex(c)" }
	enginetest.Copies(t, enginetest.Copied{DB: db, Schema: Schema, Sought: copied, Stored: stored})
	t.Run("strict", func(t *testing.T) {
		enginetest.Copies(t, enginetest.Copied{DB: db, Schema: Schema, Stored: stored,
			Create: func(table, columnType string) string {
				return "CREATE TABLE " + table + " (id INT NOT NULL PRIMARY KEY, c " + columnType + ") STRICT"
			},
			Sought: []enginetest.Sought{
				{Type: "ANY", Value: "5"}, {Type: "ANY", Value: "'5'"}, {Type: "ANY", Value: "1.5"}, {Type: "ANY", Value: "'1.5'"}, {Type: "ANY", Value: "9e999"}, {Type: "ANY", Value: "'Inf'"}, {Type: "ANY", Value: "x'00ff'"}, {Type: "ANY", Value: `'\x00ff'`},
				{Type: "TEXT", Value: "'5'"}, {Type: "INTEGER", Value: "5"}, {Type: "REAL", Value: "-9e999"}, {Type: "REAL", Value: "2"}, {Type: "BLOB", Value: "x'00ff'"},
			},
		})
	})
}

func TestCopiesFilled(t *testing.T) {
	db, _ := prepared(t)
	enginetest.Fills(t, enginetest.Filled{
		DB: db, Schema: Schema, Given: "id, n", Values: "7, 21", Left: []string{"twice", "thrice"},
		Create: func(table string) string {
			return "CREATE TABLE " + table + " (id INTEGER PRIMARY KEY, n, twice AS (n * 2) STORED, thrice INT AS (n * 3) VIRTUAL)"
		},
	})
}
