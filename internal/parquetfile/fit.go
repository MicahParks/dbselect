package parquetfile

import (
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// Fit makes of a column's text what a cell of the table column it goes into holds, nil where that is the text. to is
// nil where no table is known, as for the rows shown before an import.
//
// Only what every database would misread is changed: an instant goes in with its offset where the column keeps one,
// or as the same moment's time in UTC, and a boolean as 1 or 0 into a column of numbers.
func Fit(from Column, to *dbselectv1.ColumnDetails, engine dbselectv1.Engine) func(string) string {
	declared := strings.ToLower(to.GetDataType())
	mysql := engine == dbselectv1.Engine_ENGINE_MYSQL || engine == dbselectv1.Engine_ENGINE_MARIADB
	switch from.Kind {
	case kindInstant:
		zone := offset
		switch {
		case mysql && strings.HasPrefix(declared, "timestamp"):
			// MySQL reads an offset only where no space is before it.
			zone = strings.TrimSpace(offset)
		case engine == dbselectv1.Engine_ENGINE_CLICKHOUSE && strings.Contains(declared, "datetime"):
			// Every one of its types holds a moment. Without the offset it is read in the column's zone, or the server's.
		case to != nil && to.GetCategory() == dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME && !zoned(declared):
			return nil
		}
		return func(text string) string { return text + zone }
	case kindBoolean:
		switch {
		case to.GetCategory() == dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER:
			return func(text string) string { return bit(text, "1", "0") }
		case mysql && strings.HasPrefix(declared, "bit"):
			return func(text string) string { return bit(text, `\x01`, `\x00`) }
		}
	case kindDouble:
		if engine == dbselectv1.Engine_ENGINE_ORACLE {
			return func(text string) string { return strings.Replace(text, "Infinity", "Inf", 1) }
		}
	}
	return nil
}

func zoned(declared string) bool {
	return strings.Contains(declared, "time zone") && !strings.Contains(declared, "without time zone") ||
		strings.Contains(declared, "timestamptz") || strings.Contains(declared, "datetimeoffset")
}

func bit(text, one, zero string) string {
	if text == "true" {
		return one
	}
	return zero
}

// Shown makes rows of a file's text ones a person reads, an instant with its offset.
func Shown(columns []Column, rows []*dbselectv1.Row) []*dbselectv1.Row {
	for i, c := range columns {
		fit := Fit(c, nil, dbselectv1.Engine_ENGINE_UNSPECIFIED)
		if fit == nil {
			continue
		}
		for _, row := range rows {
			if cell := row.GetCells()[i]; !cell.GetIsNull() {
				cell.SetText(fit(cell.GetText()))
			}
		}
	}
	return rows
}
