package oracle

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/sijms/go-ora/v3/network"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

var _ engine.Filler = (*DB)(nil)

func (d *DB) FillWriter(ctx context.Context) (engine.FillWriter, error) {
	conn, err := d.DataConn(ctx, sqldb.DataSpec{Ready: holdTransactions, Setup: []string{dataSession}})
	if err != nil {
		return nil, err
	}
	return &fillWriter{conn}, nil
}

type fillWriter struct{ *sqldb.DataConn }

const breakWait = time.Second

// patient is ctx for one statement, which it breaks off a moment late: go-ora waits forever for the answer to one broken
// off before it was sent.
func patient(ctx context.Context) (context.Context, context.CancelFunc, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	later, cancel := context.WithCancel(context.WithoutCancel(ctx))
	stop := context.AfterFunc(ctx, func() {
		select {
		case <-time.After(breakWait):
			cancel()
		case <-later.Done():
		}
	})
	return later, func() { stop(); cancel() }, nil
}

func (w *fillWriter) ReadData(ctx context.Context, st engine.DataStatement, columns []engine.DataColumn, row func([][]byte) error) error {
	ctx, done, err := patient(ctx)
	if err != nil {
		return err
	}
	defer done()
	return w.DataConn.ReadData(ctx, st, columns, row)
}

func (w *fillWriter) ExecData(ctx context.Context, stmts []engine.DataStatement) ([]int64, error) {
	changed := make([]int64, 0, len(stmts))
	for _, st := range stmts {
		n, err := w.exec(ctx, st)
		if err != nil {
			return changed, err
		}
		changed = append(changed, n...)
	}
	return changed, nil
}

func (w *fillWriter) exec(ctx context.Context, st engine.DataStatement) ([]int64, error) {
	ctx, done, err := patient(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	return w.DataConn.ExecData(ctx, []engine.DataStatement{st})
}

func (w *fillWriter) FillTable(_ context.Context, schema, name string, columns []engine.DataColumn) (engine.RowLoad, error) {
	l := newLoad(w.DataConn, schema, name, columns)
	l.whole = true
	return l, nil
}

func (l *bulkLoad) End(ctx context.Context) error { return l.flush(ctx) }

func (*bulkLoad) Stop() {}

func (l *bulkLoad) run(ctx context.Context, args []any) error {
	ctx, done, err := patient(ctx)
	if err != nil {
		return err
	}
	defer done()
	_, err = l.conn.Conn().ExecContext(ctx, l.insert, args...)
	return err
}

func young(err error) bool {
	var refused *network.OracleError
	return errors.As(err, &refused) && refused.ErrCode == tableChanged
}

const deferrableSQL = `
SELECT table_name, constraint_name FROM all_constraints
WHERE owner = :1 AND constraint_type = 'R' AND deferrable = 'DEFERRABLE'`

func (d *DB) FillRules(ctx context.Context, schema string) (engine.FillRules, error) {
	keys := map[[2]string]bool{}
	err := d.each(ctx, deferrableSQL, []any{schema}, func(rows *sql.Rows) error {
		var at [2]string
		err := rows.Scan(&at[0], &at[1])
		keys[at] = true
		return err
	})
	if err != nil {
		return engine.FillRules{}, fmt.Errorf("failed to read which foreign keys wait for the commit: %w", err)
	}
	return engine.FillRules{Defer: "SET CONSTRAINTS ALL DEFERRED", Deferrable: engine.DeferrableKeys(keys), Young: young}, nil
}
