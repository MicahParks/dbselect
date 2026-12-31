package sqldb

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/MicahParks/dbselect/internal/engine"
)

// EditSpec is how an engine opens the transaction of a commit that can be undone.
type EditSpec struct {
	DataSpec
	// Settings are the statements that put a data compare's settings on the connection, and those that put its own
	// back, asked for once it is open. Nil is an engine whose data compare sets none.
	Settings func(ctx context.Context, conn *sql.Conn) (data, own []string, err error)
	// InsertRow is EditTx.InsertRow. Nil adds RETURNING to the statement.
	InsertRow func(ctx context.Context, conn *EditConn, rel string, st engine.Statement, key []engine.DataColumn) ([][]byte, int64, error)
}

// EditConn is an engine.EditTx.
type EditConn struct {
	*DataConn
	edit      EditSpec
	data, own []string
}

var _ engine.EditTx = (*EditConn)(nil)

func (r *Runner) EditConn(ctx context.Context, spec EditSpec) (*EditConn, error) {
	conn, err := r.DataConn(ctx, spec.DataSpec)
	if err != nil {
		return nil, err
	}
	c := &EditConn{DataConn: conn, edit: spec}
	if spec.Settings != nil {
		if c.data, c.own, err = spec.Settings(ctx, conn.conn); err == nil {
			err = c.ForData(ctx)
		}
		if err != nil {
			c.Close()
			return nil, err
		}
	}
	return c, nil
}

func (c *EditConn) ForEdit(ctx context.Context) error { return c.set(ctx, c.own) }

func (c *EditConn) ForData(ctx context.Context) error { return c.set(ctx, c.data) }

func (c *EditConn) set(ctx context.Context, statements []string) error {
	for _, statement := range statements {
		if _, err := c.conn.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("%s: %w", statement, err)
		}
	}
	return nil
}

// Conn is the transaction's connection, for an engine's own InsertRow.
func (c *EditConn) Conn() *sql.Conn { return c.conn }

func (c *EditConn) InsertRow(ctx context.Context, rel string, st engine.Statement, key []engine.DataColumn) ([][]byte, int64, error) {
	if c.edit.InsertRow != nil {
		return c.edit.InsertRow(ctx, c, rel, st, key)
	}
	return engine.Returning(ctx, c, c.r.kit.Dialect, st, key)
}
