package oracle

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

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

func (w *fillWriter) FillTable(_ context.Context, schema, name string, columns []engine.DataColumn) (engine.RowLoad, error) {
	l := newLoad(w.DataConn, schema, name, columns)
	l.whole = true
	return l, nil
}

func (l *bulkLoad) End(ctx context.Context) error { return l.flush(ctx) }

func (*bulkLoad) Stop() {}

func (l *bulkLoad) run(ctx context.Context, args []any) error {
	_, err := l.conn.Conn().ExecContext(ctx, l.insert, args...)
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
