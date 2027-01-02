package sqlite

import (
	"context"
	"database/sql/driver"
	"strings"
	"unicode/utf8"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// classes are the cells of a read whose class neither their text nor their column's type tells: 42 and '42' are shown
// alike. The driver beneath database/sql, which knows each value's, notes them in the order of the rows.
type classes struct {
	// declared are the columns' types where a table has them. nil has a column be of its first row's.
	declared []string
	// kept is the most rows the reader keeps.
	kept int

	// text are the columns whose type makes text of a number.
	text  []bool
	rows  int
	found []classed
}

type classed struct {
	row, column int
	class       dbselectv1.CellClass
}

type classesKey struct{}

func withClasses(ctx context.Context, c *classes) context.Context {
	return context.WithValue(ctx, classesKey{}, c)
}

// classesOf readies the classes that ctx asks for, nil where it asks for none, for a statement whose first row is read.
func classesOf(ctx context.Context, rows driver.RowsColumnTypeDatabaseTypeName) *classes {
	c, ok := ctx.Value(classesKey{}).(*classes)
	if !ok {
		return nil
	}
	c.rows, c.found = 0, nil
	c.text = make([]bool, len(rows.Columns()))
	for i := range c.text {
		switch {
		case c.declared == nil:
			c.text[i] = rows.ColumnTypeDatabaseTypeName(i) == "TEXT"
		case i < len(c.declared):
			c.text[i] = affinity(c.declared[i]) == "text"
		}
	}
	return c
}

// row begins the next row, which the cells noted until the one after are of.
func (c *classes) row() {
	if c != nil {
		c.rows++
	}
}

func (c *classes) number(column int) {
	if c != nil && c.text[column] {
		c.note(column, dbselectv1.CellClass_CELL_CLASS_NUMBER)
	}
}

func (c *classes) string(column int, text string) {
	if c == nil {
		return
	}
	if !utf8.ValidString(text) {
		c.note(column, dbselectv1.CellClass_CELL_CLASS_ENCODED)
		return
	}
	if !c.text[column] && likeNumber(text) {
		c.note(column, dbselectv1.CellClass_CELL_CLASS_TEXT)
		return
	}
	if digits, ok := strings.CutPrefix(text, `\x`); ok && strings.Trim(digits, "0123456789abcdefABCDEF") == "" {
		c.note(column, dbselectv1.CellClass_CELL_CLASS_TEXT)
	}
}

func (c *classes) note(column int, class dbselectv1.CellClass) {
	if c.rows <= c.kept {
		c.found = append(c.found, classed{c.rows - 1, column, class})
	}
}

// set tells the classes of rows, the first of which is the read's row at.
func (c *classes) set(rows []*dbselectv1.Row, at int) {
	n := 0
	for ; n < len(c.found) && c.found[n].row < at+len(rows); n++ {
		if f := c.found[n]; f.row >= at {
			rows[f.row-at].GetCells()[f.column].SetClass(f.class)
		}
	}
	c.found = c.found[n:]
}

// likeNumber reports a text written as SQLite prints a number: 42, -1.5, 1.0e+300, Inf.
func likeNumber(text string) bool {
	rest := strings.TrimPrefix(text, "-")
	if rest == "Inf" {
		return true
	}
	digits := func() string {
		n := 0
		for n < len(rest) && rest[n] >= '0' && rest[n] <= '9' {
			n++
		}
		out := rest[:n]
		rest = rest[n:]
		return out
	}
	if whole := digits(); whole == "" || (whole[0] == '0' && len(whole) > 1) {
		return false
	}
	if rest == "" {
		return true
	}
	if rest[0] != '.' {
		return false
	}
	rest = rest[1:]
	if digits() == "" {
		return false
	}
	if rest == "" {
		return true
	}
	if len(rest) < 3 || rest[0] != 'e' || (rest[1] != '+' && rest[1] != '-') {
		return false
	}
	rest = rest[2:]
	return digits() != "" && rest == ""
}

// console tells the classes of the cells that its statements return.
type console struct {
	engine.Console
	engine.Transactor
}

// Console opens a query tab's console.
func (d *DB) Console(ctx context.Context) (engine.Console, error) {
	opened, err := d.Runner.Console(ctx)
	if err != nil || d.info.Engine != dbselectv1.Engine_ENGINE_SQLITE {
		return opened, err
	}
	return console{opened, opened.(engine.Transactor)}, nil
}

func (c console) Execute(ctx context.Context, p engine.ExecParams, send engine.Send) error {
	found := &classes{kept: p.MaxRows}
	sent := 0
	return c.Console.Execute(withClasses(ctx, found), p, func(e *dbselectv1.ExecuteQueryResponse) error {
		if e.HasColumns() {
			sent = 0
		}
		if rows := e.GetRows().GetRows(); len(rows) > 0 {
			found.set(rows, sent)
			sent += len(rows)
		}
		return send(e)
	})
}
