package engine

import (
	"database/sql"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// WithDecimalSize gives a decimal column the precision and scale its driver reports beside the type's name.
func WithDecimalSize(column *dbselectv1.ResultColumn, c *sql.ColumnType) *dbselectv1.ResultColumn {
	switch strings.TrimPrefix(column.GetDataType(), "unsigned ") {
	case "decimal", "numeric", "number":
	default:
		return column
	}
	// Oracle reports a NUMBER declared without them by a scale no decimal has.
	if precision, scale, ok := c.DecimalSize(); ok && precision > 0 && scale >= 0 && scale <= precision {
		column.SetPrecision(uint32(precision)) //nolint:gosec // a decimal's digits
		column.SetScale(uint32(scale))         //nolint:gosec // a decimal's digits
	}
	return column
}
