package trino

import (
	"context"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// Databases are the server's catalogs, each a database to the app: a connection opens one, and a statement
// reaches another by naming it.
func (d *DB) Databases(ctx context.Context) ([]*dbselectv1.Database, error) {
	names, err := catalogs(ctx, d.db)
	if err != nil {
		return nil, err
	}
	out := make([]*dbselectv1.Database, len(names))
	for i, name := range names {
		out[i] = dbselectv1.Database_builder{
			Name:             new(name),
			Current:          new(name == d.catalog),
			AllowConnections: new(true),
		}.Build()
	}
	return out, nil
}

// Clone opens another catalog of the same server, over the same sign-in and tunnel settings.
func (d *DB) Clone(ctx context.Context, database string) (engine.DB, error) {
	return d.driver.open(ctx, d.params, database)
}
