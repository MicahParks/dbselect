package sqlserver

import (
	"context"
	"fmt"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// databasesSQL lists the server's databases. sys.master_files shows a database's files only to a login that may
// see its definition, so a size is zero otherwise.
const databasesSQL = `
SELECT d.name, COALESCE(SUSER_SNAME(d.owner_sid), ''),
       COALESCE((SELECT SUM(CAST(f.size AS BIGINT)) * 8192 FROM sys.master_files f WHERE f.database_id = d.database_id), 0),
       CAST(CASE WHEN d.database_id = DB_ID() THEN 1 ELSE 0 END AS BIT),
       CAST(CASE WHEN d.state = 0 AND HAS_DBACCESS(d.name) = 1 THEN 1 ELSE 0 END AS BIT)
FROM sys.databases d
ORDER BY d.name`

func (d *DB) Databases(ctx context.Context) ([]*dbselectv1.Database, error) {
	return again(func() ([]*dbselectv1.Database, error) { return d.databases(ctx) })
}

func (d *DB) databases(ctx context.Context) ([]*dbselectv1.Database, error) {
	rows, err := d.db.QueryContext(ctx, databasesSQL)
	if err != nil {
		return nil, fmt.Errorf("failed to list databases: %w", err)
	}
	defer rows.Close()
	var out []*dbselectv1.Database
	for rows.Next() {
		var name, owner string
		var size int64
		var current, allow bool
		if err := rows.Scan(&name, &owner, &size, &current, &allow); err != nil {
			return nil, fmt.Errorf("failed to scan databases: %w", err)
		}
		out = append(out, dbselectv1.Database_builder{
			Name:             proto.String(name),
			Owner:            proto.String(owner),
			SizeBytes:        proto.Uint64(uint64(max(size, 0))),
			Current:          proto.Bool(current),
			AllowConnections: proto.Bool(allow),
		}.Build())
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to list databases: %w", err)
	}
	return out, nil
}

// Clone opens another database on the same server, over the same login and tunnel settings.
func (d *DB) Clone(ctx context.Context, database string) (engine.DB, error) {
	return d.driver.open(ctx, d.params, database)
}
