package sqlserver

import (
	"context"

	mssql "github.com/microsoft/go-mssqldb"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

var _ engine.Filler = (*DB)(nil)

func (d *DB) FillWriter(ctx context.Context) (engine.FillWriter, error) {
	conn, err := d.DataConn(ctx, sqldb.DataSpec{Setup: []string{"SET XACT_ABORT ON", "BEGIN TRANSACTION"}, Exec: execData})
	if err != nil {
		return nil, err
	}
	return &sqldb.FillConn{DataConn: conn, Open: func(ctx context.Context, schema, name string, columns []engine.DataColumn) (engine.RowLoad, error) {
		l := &fillLoad{conn: conn, rel: quote(schema, name)}
		for _, c := range columns {
			l.identity = l.identity || c.Identity
		}
		if l.identity {
			if _, err := conn.Conn().ExecContext(ctx, dataDialect.IdentityInsert(l.rel, true)); err != nil {
				return nil, err
			}
		}
		if bulk := newLoad(conn, l.rel, columns); bulk != nil {
			// A bulk copy passes over both unless it is told not to, and leaves the constraints untrusted.
			bulk.options = mssql.BulkOptions{KeepNulls: true, CheckConstraints: true, FireTriggers: true}
			l.RowLoad = bulk
			return l, nil
		}
		staged, err := newStagedLoad(ctx, conn, l.rel, columns, sharedRows)
		if err != nil {
			return nil, err
		}
		if l.RowLoad = staged; staged == nil {
			l.RowLoad = &sqldb.InsertLoad{Conn: conn, Dialect: dataDialect, Rel: l.rel, Columns: columns}
		}
		return l, nil
	}}, nil
}

// fillLoad gives an identity its numbers while it is open, which a session may do for one table at a time.
type fillLoad struct {
	engine.RowLoad
	conn     *sqldb.DataConn
	rel      string
	identity bool
}

func (l *fillLoad) End(ctx context.Context) error {
	if err := l.RowLoad.End(ctx); err != nil || !l.identity {
		return err
	}
	_, err := l.conn.Conn().ExecContext(ctx, dataDialect.IdentityInsert(l.rel, false))
	return err
}

func (l *bulkLoad) End(context.Context) error {
	return l.conn.Conn().Raw(func(any) error { return l.send() })
}

func (*bulkLoad) Stop() {}

func (*DB) FillRules(context.Context, string) (engine.FillRules, error) {
	return engine.FillRules{OneNull: true}, nil
}
