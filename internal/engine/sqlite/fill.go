package sqlite

import (
	"context"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

var _ engine.Filler = (*DB)(nil)

// FillWriter takes the write lock at once. What outgrows its cache goes to the file early, so no reader of the file may
// be open beside it.
func (d *DB) FillWriter(ctx context.Context) (engine.FillWriter, error) {
	conn, err := d.DataConn(ctx, sqldb.DataSpec{Setup: []string{"BEGIN IMMEDIATE"}})
	if err != nil {
		return nil, err
	}
	return &sqldb.FillConn{DataConn: conn, Open: func(_ context.Context, schema, name string, columns []engine.DataColumn) (engine.RowLoad, error) {
		if d.far {
			rel, err := relation(schema, name)
			if err != nil {
				return nil, err
			}
			return &sqldb.InsertLoad{Conn: conn, Dialect: dataDialect, Rel: rel, Columns: columns}, nil
		}
		l, err := newLoad(conn, schema, name, columns)
		if err != nil {
			return nil, err
		}
		return l, nil
	}}, nil
}

func (l *bulkLoad) End(context.Context) error {
	l.end()
	return nil
}

func (l *bulkLoad) Stop() { l.end() }

func (*DB) FillRules(context.Context, string) (engine.FillRules, error) {
	return engine.FillRules{Defer: "PRAGMA defer_foreign_keys = ON", Deferrable: func(string, string) bool { return true }}, nil
}
