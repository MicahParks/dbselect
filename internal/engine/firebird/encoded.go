package firebird

import (
	"database/sql/driver"
	"unicode/utf8"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// encoded are the cells of a read whose text is not UTF-8, which a column of no character set holds. They are shown as
// their bytes, as text of the same characters would be, so the driver beneath database/sql notes them.
type encoded struct {
	rows  int
	cells []place
}

type place struct{ row, column int }

// encodedKey is where a read's context holds its encoded.
type encodedKey struct{}

func (e *encoded) row(values []driver.Value) {
	if e == nil {
		return
	}
	for i, v := range values {
		if text, ok := v.(string); ok && !utf8.ValidString(text) {
			e.cells = append(e.cells, place{e.rows, i})
		}
	}
	e.rows++
}

func (e *encoded) set(rows []*dbselectv1.Row) {
	for _, at := range e.cells {
		if at.row < len(rows) {
			rows[at.row].GetCells()[at.column].SetClass(dbselectv1.CellClass_CELL_CLASS_ENCODED)
		}
	}
}
