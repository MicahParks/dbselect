package mysql

import (
	"context"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

var (
	_ engine.Filler = (*MySQL)(nil)
	_ engine.Filler = (*MariaDB)(nil)
)

func (d *DB) FillWriter(ctx context.Context) (engine.FillWriter, error) {
	conn, err := d.DataConn(ctx, sqldb.DataSpec{Setup: []string{
		d.patience(),
		// A load's literals are escaped by a backslash.
		"SET SESSION sql_mode = CONCAT(REPLACE(@@SESSION.sql_mode, 'NO_BACKSLASH_ESCAPES', ''), '," + dataModes + "')",
		"SET SESSION TRANSACTION ISOLATION LEVEL READ COMMITTED",
		"START TRANSACTION",
	}})
	if err != nil {
		return nil, err
	}
	return &sqldb.FillConn{DataConn: conn, Open: func(ctx context.Context, schema, name string, columns []engine.DataColumn) (engine.RowLoad, error) {
		l, err := newLoad(ctx, conn, schema, name, columns)
		if err != nil {
			return nil, err
		}
		l.whole = true
		return l, nil
	}}, nil
}

func (l *bulkLoad) End(ctx context.Context) error { return l.flush(ctx) }

func (*bulkLoad) Stop() {}

func (*DB) FillRules(context.Context, string) (engine.FillRules, error) {
	return engine.FillRules{}, nil
}
