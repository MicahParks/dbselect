package sqldb

import (
	"context"
	"errors"

	"github.com/MicahParks/dbselect/internal/engine"
)

// InsertLoad writes a load by inserts of many rows, for a table the engine's own bulk protocol cannot fill.
type InsertLoad struct {
	Conn    *DataConn
	Dialect engine.DataDialect
	Rel     string
	Columns []engine.DataColumn

	names []string
	batch int
	full  string
}

var (
	_ engine.BulkLoad   = (*InsertLoad)(nil)
	_ engine.RowLoad    = (*InsertLoad)(nil)
	_ engine.FillWriter = (*FillConn)(nil)
)

// FillConn is a fill's transaction, whose loads Open opens on it.
type FillConn struct {
	*DataConn
	Open func(ctx context.Context, schema, name string, columns []engine.DataColumn) (engine.RowLoad, error)
}

func (c *FillConn) FillTable(ctx context.Context, schema, name string, columns []engine.DataColumn) (engine.RowLoad, error) {
	return c.Open(ctx, schema, name, columns)
}

func (l *InsertLoad) Load(ctx context.Context, rows [][][]byte) error {
	if l.batch == 0 {
		l.names = make([]string, len(l.Columns))
		for i, c := range l.Columns {
			l.names[i] = c.Name
		}
		l.batch = max(1, min(l.Dialect.InsertBatch, l.Dialect.MaxParams/len(l.Columns)))
		l.full = l.insert(l.batch)
	}
	for len(rows) > 0 {
		batch := rows[:min(l.batch, len(rows))]
		rows = rows[len(batch):]
		args := make([]any, 0, len(batch)*len(l.Columns))
		for _, row := range batch {
			for i, v := range row {
				arg, err := Arg(&l.Columns[i], v)
				if err != nil {
					return err
				}
				args = append(args, arg)
			}
		}
		query := l.full
		if len(batch) != l.batch {
			query = l.insert(len(batch))
		}
		if _, err := l.Conn.conn.ExecContext(ctx, query, args...); err != nil {
			return err
		}
	}
	return nil
}

func (l *InsertLoad) insert(rows int) string {
	return Writes(l.Dialect.Dialect, l.Columns).InsertSQL(l.Rel, l.names, rows)
}

// Writes is d for an insert into columns, whose values it gives as each column is written.
func Writes(d engine.Dialect, columns []engine.DataColumn) engine.Dialect {
	d.Value = func(column, param string) string {
		for _, c := range columns {
			if c.Name == column && c.Write != nil {
				return c.Write(param)
			}
		}
		return param
	}
	return d
}

// Arg is a value as a statement's parameter.
func Arg(c *engine.DataColumn, v []byte) (any, error) {
	switch {
	case v == nil:
		if c.Type.Kind == engine.KindBytes {
			// Told as bytes, since SQL Server converts no NULL of text to them.
			return []byte(nil), nil
		}
		return nil, nil
	case c.Arg != nil:
		return c.Arg(v)
	case c.Type.Kind == engine.KindBytes:
		return v, nil
	}
	return string(v), nil
}

// End and Stop have nothing to do: each batch was written as it came.
func (*InsertLoad) End(context.Context) error { return nil }

func (*InsertLoad) Stop() {}

func (l *InsertLoad) Commit(ctx context.Context) error {
	if l.Conn == nil {
		return errors.New("the load has ended")
	}
	conn := l.Conn
	l.Conn = nil
	return conn.Commit(ctx)
}

func (l *InsertLoad) Rollback() {
	if l.Conn != nil {
		l.Conn.Rollback()
		l.Conn = nil
	}
}

// Again commits what the transaction holds and begins another.
func (c *DataConn) Again(ctx context.Context, begin string) error {
	err := c.r.sendCommit(ctx, func(ctx context.Context) error {
		_, err := c.conn.ExecContext(ctx, "COMMIT")
		return err
	})
	if err != nil || begin == "" {
		return err
	}
	_, err = c.conn.ExecContext(ctx, begin)
	return err
}
