package clickhouse

import (
	"context"
	"encoding/hex"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// bytesPlace is a parameter that holds the hex of a value's bytes.
const bytesPlace = "unhex(?)"

// shownBytes is the hex of bytes that are no text, as a result shows a String or a FixedString of them: \x and the hex.
func shownBytes(text string) (string, bool) {
	digits, ok := strings.CutPrefix(text, `\x`)
	if !ok || digits == "" {
		return "", false
	}
	value, err := hex.DecodeString(digits)
	return digits, err == nil && !utf8.Valid(value)
}

// fixed reads the bytes of a FixedString as a result shows them, where it holds fewer characters than that is.
func (c *checker) fixed(text string, inside bool) (sent, error) {
	if digits, ok := shownBytes(text); ok && !inside && fills(c.typeName, digits) {
		return sent{text: digits, place: bytesPlace}, nil
	}
	return sent{text: text}, nil
}

// fills reports the hex of bytes that a FixedString holds and could not hold as the text a result shows of them, where the
// type is one. The zeros that fill it are not shown.
func fills(typeName, digits string) bool {
	if family(typeName) != "FixedString" {
		return true
	}
	size, err := strconv.Atoi(strings.Join(args(typeName), ""))
	return err == nil && len(digits)/2 <= size && len(digits)+len(`\x`) > size
}

// composed are the types whose values hold others.
var composed = []string{"Array", "Tuple", "Map", "Nested", "Point", "Ring", "LineString", "MultiLineString", "Polygon", "MultiPolygon"}

// Filtered is the dialect for filters that compare whole values of the table's columns.
func (d *DB) Filtered(ctx context.Context, schema, name string, filters []*dbselectv1.ColumnFilter) (engine.Dialect, error) {
	if !slices.ContainsFunc(filters, func(f *dbselectv1.ColumnFilter) bool { return f.HasEquals() || f.HasIn() }) {
		return dialect, nil
	}
	columns, err := d.columns(ctx, schema, name)
	if err != nil {
		return engine.Dialect{}, err
	}
	loose := map[string]engine.Loose{}
	for _, c := range columns {
		switch f := family(c.dataType); {
		case f == "String", f == "FixedString":
			loose[c.name] = engine.Loose{Equal: func(column, param, text string) string {
				if digits, ok := shownBytes(text); !ok || !fills(c.dataType, digits) {
					return ""
				}
				return column + " = unhex(substring(" + param + ", 3))"
			}}
		case f == "Float32", f == "Float64", f == "BFloat16":
			loose[c.name] = engine.Loose{Equal: equalFloat}
		case slices.Contains(composed, f):
			// IN reads each text as one of a tuple's parts, and the server makes an IN of three plain equals.
			loose[c.name] = engine.Loose{Equal: func(column, param, _ string) string { return "(" + column + " = " + param + ") = 1" }}
		case f == "JSON", f == "Variant", f == "Dynamic", strings.HasPrefix(f, "Interval"):
			loose[c.name] = engine.Loose{Equal: func(column, param, _ string) string { return "toString(" + column + ") = " + param }}
		}
	}
	return dialect.WithLoose(loose), nil
}

// equalFloat finds a NaN, which equals nothing.
func equalFloat(column, param, text string) string {
	if !strings.EqualFold(text, "nan") {
		return ""
	}
	return "(isNaN(" + column + ") AND isNaN(toFloat64(" + param + ")))"
}
