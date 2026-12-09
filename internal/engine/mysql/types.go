package mysql

import (
	"context"
	"database/sql"
	"fmt"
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
	bytes := map[string]engine.Bytes{}
	var numbers []string
	err := d.each(ctx, columnTypesSQL, []any{schema, name}, func(rows *sql.Rows) error {
		var column, dataType string
		if err := rows.Scan(&column, &dataType); err != nil {
			return err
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
	return dialect.WithBytes(bytes).WithNumbers(numbers), nil
}
