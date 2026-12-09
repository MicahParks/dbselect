package engine

import (
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// ErrNotHex is text for a column of bytes that is not their hex, as a result shows it after its \x.
var ErrNotHex = errors.New("a column of bytes takes their hex, with or without \\x")

// Bytes is how an engine reads a column of bytes from the text a result shows it as, \x and its hex, and matches
// it against a contains filter.
type Bytes struct {
	// Decode renders a parameter holding hex, with or without its \x, as the bytes it spells.
	Decode func(param string) string
	// Hex renders the column as its hex in lower case.
	Hex func(expr string) string
}

// WithBytes is d for a relation whose columns of bytes are those named: a parameter bound for one is decoded from
// its hex (Value), text that is not hex is refused before it reaches the database, and a contains filter matches
// the column's hex, so it finds what a result shows.
func (d Dialect) WithBytes(columns map[string]Bytes) Dialect {
	d.bytes = columns
	return d
}

// checkBytes refuses text for a column of bytes that is not an even number of hex digits after an optional \x: a
// database's own decoding may make it NULL or pad it.
func (d Dialect) checkBytes(column string, c *dbselectv1.Cell) error {
	if _, ok := d.bytes[column]; !ok || c == nil || c.GetIsNull() {
		return nil
	}
	if _, err := hex.DecodeString(strings.TrimPrefix(c.GetText(), `\x`)); err != nil {
		return fmt.Errorf("%w: %q for %s", ErrNotHex, c.GetText(), column)
	}
	return nil
}

// CheckBytes refuses a row whose text for a column of bytes is not hex. first is the number of the first row.
func (d Dialect) CheckBytes(columns []string, rows []*dbselectv1.Row, first uint64) error {
	for i, row := range rows {
		for j, c := range row.GetCells() {
			if err := d.checkBytes(columns[j], c); err != nil {
				return &RowError{Row: first + uint64(i), Err: err}
			}
		}
	}
	return nil
}

// hexPattern is what a contains filter on a column of bytes matches its hex against: the text in lower case, past
// its \x.
func hexPattern(contains string) string {
	return strings.TrimPrefix(strings.ToLower(contains), `\x`)
}
