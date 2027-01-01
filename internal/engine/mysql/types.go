package mysql

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// hexBytes reads a column of bytes from the text a result shows it as: the hex after its \x, which SUBSTRING_INDEX
// finds after the text's one x without a backslash in a literal, which NO_BACKSLASH_ESCAPES would change. A
// contains filter matches the hex of its bytes, a BIT's included, which HEX would write as a number.
var hexBytes = engine.Bytes{
	Decode: func(param string) string { return "UNHEX(" + afterX(param) + ")" },
	Hex:    func(expr string) string { return "LOWER(HEX(CAST(" + expr + " AS BINARY)))" },
}

// hexBits reads a BIT as the number its hex spells: one compares bytes to it as a number.
var hexBits = engine.Bytes{
	Decode: func(param string) string { return "CAST(CONV(" + afterX(param) + ", 16, 10) AS UNSIGNED)" },
	Hex:    hexBytes.Hex,
}

func afterX(param string) string {
	return "SUBSTRING_INDEX(" + param + ", 'x', -1)"
}

const columnTypesSQL = `SELECT COLUMN_NAME, DATA_TYPE FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ?`

// typed is the dialect for the parameters bound for schema.name's columns: a column of bytes takes its text, \x and
// its hex, which the driver would bind as the text's own bytes.
func (d *DB) typed(ctx context.Context, schema, name string) (engine.Dialect, error) {
	bytes, loose, sent := map[string]engine.Bytes{}, map[string]engine.Loose{}, map[string]engine.SentText{}
	var numbers []string
	err := d.each(ctx, columnTypesSQL, []any{schema, name}, func(rows *sql.Rows) error {
		var column, dataType string
		if err := rows.Scan(&column, &dataType); err != nil {
			return err
		}
		switch strings.ToLower(dataType) {
		case "float":
			loose[column] = engine.Loose{Find: findFloat}
		case "json":
			loose[column] = engine.Loose{Equal: equalJSON}
		case "year":
			sent[column] = sendYear
		case "date", "datetime", "timestamp":
			loose[column] = engine.Loose{Equal: equalDate}
		case "vector":
			if !d.mariaDB() {
				loose[column] = engine.Loose{Equal: equalVector}
			}
		}
		switch {
		case strings.EqualFold(dataType, "bit"):
			bytes[column] = hexBits
		case categoryOf(dataType) == dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY:
			bytes[column] = hexBytes
		case categoryOf(dataType) == dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER:
			numbers = append(numbers, column)
		}
		return nil
	})
	if err != nil {
		return engine.Dialect{}, fmt.Errorf("failed to read the table's columns: %w", err)
	}
	return dialect.WithBytes(bytes).WithNumbers(numbers).WithSent(sent).WithLoose(loose), nil
}

// findFloat is a FLOAT as the DOUBLE it is compared as: 0.1 equals no FLOAT, which holds 0.10000000149011612.
func findFloat(shown string) string {
	f, err := strconv.ParseFloat(shown, 32)
	if err != nil {
		return shown
	}
	return strconv.FormatFloat(f, 'g', -1, 64)
}

// equalJSON compares a JSON by its text: a text given to it is a JSON string, which no object, list, or number equals.
func equalJSON(column, param, _ string) string {
	return "CAST(" + column + " AS CHAR) COLLATE utf8mb4_bin = " + param
}

// withZero is a date with a month or a day of zero.
var withZero = regexp.MustCompile(`^\d{4}-(00-\d\d|\d\d-00)`)

// equalDate compares a date with a zero in it by its text: a strict session refuses to read one, and in a list takes
// 2026-00-00 for 0000-00-00.
func equalDate(column, param, text string) string {
	if !withZero.MatchString(text) {
		return ""
	}
	return "CAST(" + column + " AS CHAR) = " + param
}

// equalVector compares a VECTOR by its bytes: MySQL has no = for one.
func equalVector(column, param, _ string) string {
	return "CAST(" + column + " AS BINARY) = " + param
}

const yearZero = "0000"

// sendYear gives a year of one or two zeros the four digits the server reads alike from a number and from text.
func sendYear(text string) (string, error) {
	switch text {
	case "0":
		return yearZero, nil
	case "00":
		return "2000", nil
	}
	return text, nil
}
