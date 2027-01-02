package oracle

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/sijms/go-ora/v3/network"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

const root = "CDB$ROOT"

// databasesSQL lists the pluggable databases, which a common user sees from the root. From a PDB V$PDBS has its
// own row alone, and to a login without it nothing.
const databasesSQL = `
SELECT name, open_mode, NVL(total_size, 0) FROM sys.v_$pdbs WHERE name <> 'PDB$SEED' ORDER BY name`

// Databases are the pluggable databases the login sees, and the one it is in.
func (d *DB) Databases(ctx context.Context) ([]*dbselectv1.Database, error) {
	var out []*dbselectv1.Database
	rows, err := d.db.QueryContext(ctx, databasesSQL)
	var refused *network.OracleError
	switch {
	case errors.As(err, &refused) && refused.ErrCode == 942:
	case err != nil:
		return nil, fmt.Errorf("failed to list databases: %w", err)
	default:
		defer rows.Close()
		for rows.Next() {
			var name, mode string
			var size int64
			if err := rows.Scan(&name, &mode, &size); err != nil {
				return nil, fmt.Errorf("failed to scan databases: %w", err)
			}
			out = append(out, dbselectv1.Database_builder{
				Name:             proto.String(name),
				SizeBytes:        proto.Uint64(uint64(max(size, 0))),
				Current:          proto.Bool(name == d.info.Database),
				AllowConnections: proto.Bool(mode == "READ WRITE" || mode == "READ ONLY"),
			}.Build())
		}
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("failed to list databases: %w", err)
		}
	}
	if !slices.ContainsFunc(out, func(db *dbselectv1.Database) bool { return db.GetCurrent() }) {
		current := dbselectv1.Database_builder{
			Name:             proto.String(d.info.Database),
			Current:          proto.Bool(true),
			AllowConnections: proto.Bool(true),
		}.Build()
		out = append([]*dbselectv1.Database{current}, out...)
	}
	return out, nil
}

// Clone opens another pluggable database on the same server, over the same login and tunnel settings, by its
// default service: its name with the database's domain, the root's being the database's own name.
func (d *DB) Clone(ctx context.Context, database string) (engine.DB, error) {
	return d.driver.open(ctx, d.params, d.service(database))
}

func (d *DB) service(database string) string {
	service := database
	if database == root {
		service = d.name
	}
	if d.domain != "" {
		service += "." + d.domain
	}
	return service
}
