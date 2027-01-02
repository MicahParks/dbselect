package postgres

import (
	"context"
	"slices"

	"github.com/jackc/pgx/v5"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// auroraSQL is the functions that Amazon Aurora adds to pg_catalog, where no other login can make one: none elsewhere.
const auroraSQL = `
SELECT COALESCE(pg_catalog.array_agg(p.proname::text), '{}') FROM pg_catalog.pg_proc p
WHERE p.pronamespace = 'pg_catalog'::regnamespace AND p.pronargs = 0
  AND p.proname IN ('aurora_version', 'aurora_replica_status', 'aurora_db_instance_identifier', 'aurora_global_db_instance_status')`

// auroraInstancesSQL is the cluster's instances. Each reports every second or so, the one asked with no time at all: one
// unheard of for a day was deleted.
const auroraInstancesSQL = `
SELECT COALESCE(r.server_id::text, ''), COALESCE(r.session_id::text, ''), ''
FROM pg_catalog.aurora_replica_status() r
WHERE COALESCE(r.last_update_timestamp > pg_catalog.now() - '1 day'::interval, true)
ORDER BY r.last_update_timestamp NULLS LAST`

// auroraGlobalSQL is the instances of every region's cluster, where the cluster is part of a global database.
const auroraGlobalSQL = `
SELECT COALESCE(g.server_id::text, ''), COALESCE(g.session_id::text, ''), COALESCE(g.aws_region::text, '')
FROM pg_catalog.aurora_global_db_instance_status() g`

// aurora reads the other instances of an Amazon Aurora cluster, which follow no log of this server's. Elsewhere it reads
// nothing.
func (d *DB) aurora(ctx context.Context, f *engine.IndexFacts) {
	err := d.briefly(ctx, func(tx pgx.Tx) error {
		var has []string
		if err := tx.QueryRow(ctx, auroraSQL).Scan(&has); err != nil || len(has) == 0 {
			return err
		}
		if err := sameServer(ctx, tx, f.Instance); err != nil {
			return err
		}
		var own string
		if err := tx.QueryRow(ctx, "SELECT pg_catalog.aurora_db_instance_identifier()::text").Scan(&own); err != nil {
			return err
		}
		cluster, err := auroraInstances(ctx, tx, auroraInstancesSQL)
		if err != nil {
			return err
		}
		var global []engine.AuroraInstance
		if slices.Contains(has, "aurora_global_db_instance_status") {
			if global, err = auroraInstances(ctx, tx, auroraGlobalSQL); err != nil {
				return err
			}
		}
		return f.Aurora(own, cluster, global)
	})
	if err != nil {
		f.MissReplicas(engine.UnreadPart(d, dbselectv1.IndexReportStep_INDEX_REPORT_STEP_REPLICA, err))
	}
}

func auroraInstances(ctx context.Context, tx pgx.Tx, query string) ([]engine.AuroraInstance, error) {
	rows, err := tx.Query(ctx, query)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (x engine.AuroraInstance, err error) {
		err = row.Scan(&x.Name, &x.Session, &x.Region)
		return x, err
	})
}

// sameServer refuses a connection that leads to another server than the report's first: what one server counted would
// pass for what each did.
func sameServer(ctx context.Context, tx pgx.Tx, instance string) error {
	var now string
	if err := tx.QueryRow(ctx, "SELECT "+startedSQL).Scan(&now); err != nil {
		return err
	}
	if now != instance {
		return engine.ErrServersMixed
	}
	return nil
}
