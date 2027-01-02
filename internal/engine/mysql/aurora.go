package mysql

import (
	"context"
	"database/sql"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

const (
	// auroraSQL finds what Amazon Aurora alone has: a variable, and the lists of a cluster's and a global database's
	// instances.
	auroraSQL = `
SELECT (SELECT COUNT(*) FROM performance_schema.global_variables WHERE VARIABLE_NAME = 'aurora_version'),
       COALESCE(SUM(UPPER(TABLE_NAME) = 'REPLICA_HOST_STATUS'), 0), COALESCE(SUM(UPPER(TABLE_NAME) = 'AURORA_GLOBAL_DB_INSTANCE_STATUS'), 0)
FROM information_schema.TABLES WHERE TABLE_SCHEMA IN ('information_schema', 'INFORMATION_SCHEMA')`
	// Each instance reports every second or so: one unheard of for a day was deleted. A day is more than the difference
	// between any two time zones, since the table does not say which its times are in.
	auroraInstancesSQL = `
SELECT COALESCE(SERVER_ID, ''), COALESCE(SESSION_ID, ''), ''
FROM information_schema.replica_host_status
WHERE COALESCE(LAST_UPDATE_TIMESTAMP > UTC_TIMESTAMP() - INTERVAL 1 DAY, 1)
ORDER BY LAST_UPDATE_TIMESTAMP IS NULL, LAST_UPDATE_TIMESTAMP`
	auroraGlobalSQL = `
SELECT COALESCE(SERVER_ID, ''), COALESCE(SESSION_ID, ''), COALESCE(AWS_REGION, '')
FROM information_schema.aurora_global_db_instance_status`

	// addressSQL names one server, whatever the address it was reached by.
	addressSQL = "SELECT CONCAT_WS(':', @@server_id, @@hostname, @@port)"
)

// beside counts the servers that read beside this one. Where they can't be listed, they are missed and not none.
func (d *MySQL) beside(ctx context.Context, f *engine.IndexFacts) {
	if err := d.replicas(ctx, f); err != nil {
		f.MissReplicas(d.refused(ctx, dbselectv1.IndexReportStep_INDEX_REPORT_STEP_REPLICA, err))
	}
}

// aurora reads the other instances of an Amazon Aurora cluster, which read no log of this server's. Elsewhere it reads
// nothing.
func (d *MySQL) aurora(ctx context.Context, conn *sql.Conn, f *engine.IndexFacts) error {
	if d.mariaDB() {
		return nil
	}
	var is, lists, global int
	if err := conn.QueryRowContext(ctx, auroraSQL).Scan(&is, &lists, &global); err != nil || is+lists == 0 {
		return err
	}
	var own string
	if err := conn.QueryRowContext(ctx, "SELECT @@aurora_server_id").Scan(&own); err != nil {
		return err
	}
	cluster, err := auroraInstances(ctx, conn, auroraInstancesSQL)
	if err != nil {
		return err
	}
	var everywhere []engine.AuroraInstance
	if global > 0 {
		if everywhere, err = auroraInstances(ctx, conn, auroraGlobalSQL); err != nil {
			return err
		}
	}
	if err := f.Aurora(own, cluster, everywhere); err != nil {
		return err
	}
	// The instances of a cluster may share a server_uuid.
	f.Instance += "/" + own
	return nil
}

func auroraInstances(ctx context.Context, conn *sql.Conn, query string) ([]engine.AuroraInstance, error) {
	var out []engine.AuroraInstance
	err := sqldb.Each(ctx, conn, query, nil, func(rows *sql.Rows) error {
		var x engine.AuroraInstance
		if err := rows.Scan(&x.Name, &x.Session, &x.Region); err != nil {
			return err
		}
		out = append(out, x)
		return nil
	})
	return out, err
}

// sameServer refuses a connection that leads to another server than the report's first: what one server counted would
// pass for what each did.
func sameServer(ctx context.Context, conn *sql.Conn, address string) error {
	var now string
	if err := conn.QueryRowContext(ctx, addressSQL).Scan(&now); err != nil {
		return err
	}
	if now != address {
		return engine.ErrServersMixed
	}
	return nil
}
