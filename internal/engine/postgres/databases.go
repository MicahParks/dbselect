package postgres

import (
	"context"
	"fmt"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

const databasesSQL = `
SELECT d.datname, pg_catalog.pg_get_userbyid(d.datdba),
       CASE WHEN pg_catalog.has_database_privilege(d.datname, 'CONNECT') THEN pg_catalog.pg_database_size(d.datname) ELSE 0 END,
       d.datname = pg_catalog.current_database(), d.datallowconn
FROM pg_catalog.pg_database d
WHERE NOT d.datistemplate
ORDER BY d.datname`

func (d *DB) Databases(ctx context.Context) ([]*dbselectv1.Database, error) {
	rows, err := d.pool.Query(ctx, databasesSQL)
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
