package mysql

import (
	"context"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// classes are told by the connection of a statement run under them how its session reads a backslash, which the writers
// of literals ask.
type classes struct {
	// itself is a session in whose strings a backslash stands for itself.
	itself  bool
	columns []*dbselectv1.ResultColumn
}

type classesKey struct{}

// tell says to whoever asked how the session that runs a statement reads a backslash.
func (c *conn) tell(ctx context.Context) {
	if asked, ok := ctx.Value(classesKey{}).(*classes); ok {
		asked.itself, _ = c.has(statusNoBackslashEscapes)
	}
}

// set marks the cells whose text a literal of their session's does not hold as it would elsewhere: one with a carriage
// return is written with escapes, which are no more than text there.
func (c *classes) set(rows []*dbselectv1.Row) {
	if !c.itself {
		return
	}
	for i, column := range c.columns {
		if column.GetCategory() == dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY {
			continue
		}
		for _, row := range rows {
			if cell := row.GetCells()[i]; strings.ContainsAny(cell.GetText(), "\\\x00\r") {
				cell.SetClass(dbselectv1.CellClass_CELL_CLASS_VERBATIM)
			}
		}
	}
}

// console tells the classes of the cells that its statements return.
type console struct {
	engine.Console
	engine.Transactor
	engine.CommitTeller
}

// Console opens a query tab's console.
func (d *DB) Console(ctx context.Context) (engine.Console, error) {
	opened, err := d.Runner.Console(ctx)
	if err != nil {
		return nil, err
	}
	return console{opened, opened.(engine.Transactor), opened.(engine.CommitTeller)}, nil
}

func (c console) Execute(ctx context.Context, p engine.ExecParams, send engine.Send) error {
	found := &classes{}
	return c.Console.Execute(context.WithValue(ctx, classesKey{}, found), p, func(e *dbselectv1.ExecuteQueryResponse) error {
		if e.HasColumns() {
			found.columns = e.GetColumns().GetColumns()
		}
		found.set(e.GetRows().GetRows())
		return send(e)
	})
}
