package sqldb

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"time"

	"github.com/MicahParks/dbselect/internal/engine"
)

// DataSpec is how an engine opens a connection that reads or writes for a data compare.
type DataSpec struct {
	// Ready runs before Setup, whose statements run in order, the last of which begins the transaction.
	Ready func(ctx context.Context, conn *sql.Conn) error
	Setup []string
	// Moves is what DataReader.Moves reports.
	Moves string
	// Exec runs a sync's statements where the driver's own count of the rows changed will not do.
	Exec func(ctx context.Context, conn *sql.Conn, stmts []engine.DataStatement) ([]int64, error)
}

// DataConn is a transaction on a connection of its own.
type DataConn struct {
	r    *Runner
	db   *sql.DB
	conn *sql.Conn
	spec DataSpec
	done bool
}

var (
	_ engine.DataReader = (*DataConn)(nil)
	_ engine.DataWriter = (*DataConn)(nil)
)

func (r *Runner) DataConn(ctx context.Context, spec DataSpec) (*DataConn, error) {
	db := sql.OpenDB(r.connector)
	db.SetMaxOpenConns(1)
	conn, err := db.Conn(ctx)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	c := &DataConn{r: r, db: db, conn: conn, spec: spec}
	if spec.Ready != nil {
		err = spec.Ready(ctx, conn)
	}
	for _, statement := range spec.Setup {
		if err != nil {
			break
		}
		if _, err = conn.ExecContext(ctx, statement); err != nil {
			err = fmt.Errorf("%s: %w", statement, err)
		}
	}
	if err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

func (c *DataConn) Moves() string { return c.spec.Moves }

// raw takes a value as the driver hands it over: a []byte is the driver's until the next row.
type raw struct{ v any }

func (r *raw) Scan(v any) error {
	r.v = v
	return nil
}

func (c *DataConn) ReadData(ctx context.Context, st engine.DataStatement, columns []engine.DataColumn, row func([][]byte) error) error {
	// A driver that drains its rows as they close is stopped first.
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	rows, err := c.conn.QueryContext(Exactly(ctx), st.SQL, st.Args...)
	if err != nil {
		return err
	}
	defer func() {
		stop()
		_ = rows.Close()
	}()
	types, err := rows.ColumnTypes()
	if err != nil {
		return fmt.Errorf("failed to read the result's columns: %w", err)
	}
	values, dest := make([]raw, len(types)), make([]any, len(types))
	for i := range values {
		dest[i] = &values[i]
	}
	out, ends := make([][]byte, len(types)), make([]int, len(types))
	// Empty text is a slice of no bytes, and never nil, which is NULL.
	text := make([]byte, 0, 1024)
	for rows.Next() {
		if err := rows.Scan(dest...); err != nil {
			return fmt.Errorf("failed to read a row: %w", err)
		}
		// text may move as it grows, so what is in it is cut out once the row is whole.
		text = text[:0]
		for i, value := range values {
			out[i], ends[i] = nil, -1
			switch v := value.v.(type) {
			case nil:
				continue
			case []byte:
				if v == nil {
					continue
				}
				if columns[i].Tagged {
					text = append(append(text, 'b'), v...)
					break
				}
				if columns[i].Text != nil {
					text = append(text, columns[i].Text(v)...)
					break
				}
				if c.r.kit.Format == nil || columns[i].Type.Kind == engine.KindBytes {
					out[i] = v
					continue
				}
				text = append(text, c.r.kit.Format(v, types[i])...)
			case string:
				text = append(text, v...)
			default:
				var ok bool
				if c.r.kit.Format != nil {
					text = append(text, c.r.kit.Format(v, types[i])...)
				} else if text, ok = appendPlain(text, v); !ok {
					return fmt.Errorf("the driver handed over a %T", v)
				}
			}
			ends[i] = len(text)
		}
		start := 0
		for i, end := range ends {
			if end >= 0 {
				out[i], start = text[start:end:end], end
			}
		}
		if err := row(out); err != nil {
			return err
		}
	}
	return rows.Err()
}

// appendPlain writes a number, or a string of a type of its own, of a driver whose other values are text already.
func appendPlain(out []byte, v any) ([]byte, bool) {
	switch v := v.(type) {
	case int64:
		return strconv.AppendInt(out, v, 10), true
	case uint64:
		return strconv.AppendUint(out, v, 10), true
	case float32:
		return strconv.AppendFloat(out, float64(v), 'g', -1, 32), true
	case float64:
		return strconv.AppendFloat(out, v, 'g', -1, 64), true
	}
	// Its type tells Kit.Inexact more of it.
	if held := reflect.ValueOf(v); held.Kind() == reflect.String {
		return append(out, held.String()...), true
	}
	return out, false
}

func (c *DataConn) ExecData(ctx context.Context, stmts []engine.DataStatement) ([]int64, error) {
	if c.spec.Exec != nil {
		return c.spec.Exec(ctx, c.conn, stmts)
	}
	changed := make([]int64, 0, len(stmts))
	for _, st := range stmts {
		result, err := c.conn.ExecContext(ctx, st.SQL, st.Args...)
		if err != nil {
			return changed, err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return changed, err
		}
		changed = append(changed, n)
	}
	return changed, nil
}

func (c *DataConn) Commit(ctx context.Context) error {
	if c.done {
		return errors.New("the transaction has ended")
	}
	err := c.r.sendCommit(ctx, func(ctx context.Context) error {
		_, err := c.conn.ExecContext(ctx, "COMMIT")
		return err
	})
	if err != nil {
		c.Close()
		return err
	}
	c.close()
	return nil
}

func (c *DataConn) Rollback() { c.Close() }

// Close rolls back, so a driver that commits as it closes keeps nothing, and closes the connection.
func (c *DataConn) Close() {
	if c.done {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), closeRollback)
	_, _ = c.conn.ExecContext(ctx, "ROLLBACK")
	cancel()
	c.close()
}

func (c *DataConn) close() {
	if c.db == nil {
		return
	}
	c.done = true
	_ = c.conn.Close()
	_ = c.db.Close()
	c.db = nil
}

// Pause is how long a server's own limits let a connection wait, in seconds, while the other side of a compare is
// read or sorted.
const Pause = int(24 * time.Hour / time.Second)

// Conn is the transaction's connection.
func (c *DataConn) Conn() *sql.Conn { return c.conn }
