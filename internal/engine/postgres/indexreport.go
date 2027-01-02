package postgres

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

var (
	_ engine.IndexReporter = (*PostgreSQL)(nil)
	_ engine.QueryLister   = (*PostgreSQL)(nil)
)

const (
	lockTimeout = "55P03"
	// lockTries is how often a read that a table's lock stopped is tried again, without the tables then locked.
	lockTries = 3
)

// reportServerSQL is what the report says of the server. A crash loses the counters and with them the database's own
// reset time, which is then NULL, and starts the background writer's again: the later of the two is when the counters
// began.
const reportServerSQL = `
SELECT pg_catalog.now(), pg_catalog.current_setting('server_version_num')::int4, pg_catalog.pg_is_in_recovery(),
       GREATEST(pg_catalog.pg_stat_get_db_stat_reset_time((SELECT oid FROM pg_catalog.pg_database WHERE datname = pg_catalog.current_database())),
                pg_catalog.pg_stat_get_bgwriter_stat_reset_time()),
       pg_catalog.current_setting('track_counts') = 'on',
       (SELECT pg_catalog.count(*) FROM pg_catalog.pg_stat_replication r
        WHERE COALESCE(r.state, '') <> 'backup' AND COALESCE(r.application_name, '') NOT IN ('pg_receivewal', 'pg_basebackup')
          AND NOT EXISTS (SELECT FROM pg_catalog.pg_replication_slots s WHERE s.active_pid = r.pid AND s.slot_type = 'logical')),
       ` + startedSQL

// startedSQL names one server, which shares its system identifier with its replicas.
const startedSQL = `pg_catalog.date_part('epoch', pg_catalog.pg_postmaster_start_time())::text`

const systemIdentifierSQL = `SELECT system_identifier::text FROM pg_catalog.pg_control_system()`

// lockedSQL is the tables another session holds, or waits to hold, against every reader: a function that deparses an
// index opens its table, and would wait behind it.
const lockedSQL = `
SELECT DISTINCT l.relation::int8, n.nspname || '.' || c.relname
FROM pg_catalog.pg_locks l
JOIN pg_catalog.pg_class c ON c.oid = l.relation
JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
WHERE l.locktype = 'relation' AND l.mode = 'AccessExclusiveLock' AND l.pid <> pg_catalog.pg_backend_pid()
  AND l.database = (SELECT oid FROM pg_catalog.pg_database WHERE datname = pg_catalog.current_database())
  AND c.relkind IN ('r', 'p', 'm')
ORDER BY 2`

// wholeSQL pairs each table and index of the schemas with the ones that hold its rows: itself, or a partitioned one's
// partitions, whatever schema they are in.
const wholeSQL = `
WITH RECURSIVE tree (root, part, kind, partitioned) AS (
  SELECT c.oid, c.oid, c.relkind, c.relkind IN ('p', 'I')
  FROM pg_catalog.pg_class c
  JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
  WHERE n.nspname = ANY ($1) AND c.relkind = ANY (%s::"char"[])
  UNION ALL
  SELECT t.root, h.inhrelid, c.relkind, true
  FROM tree t
  JOIN pg_catalog.pg_inherits h ON h.inhparent = t.part
  JOIN pg_catalog.pg_class c ON c.oid = h.inhrelid
  WHERE t.partitioned
), whole AS (SELECT root, part FROM tree WHERE kind NOT IN ('p', 'I'))`

// reportTablesSQL is the schemas' tables, an extension's left out. A size is the catalog's pages, which take no lock to
// read where pg_relation_size does.
var reportTablesSQL = fmt.Sprintf(wholeSQL, "'{r,p,m}'") + `
SELECT n.nspname, c.relname, c.oid::int8, c.relkind = 'p', COALESCE(held.live, 0)::int8,
       COALESCE(held.pages, 0)::int8 * pg_catalog.current_setting('block_size')::int8
FROM pg_catalog.pg_class c
JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
LEFT JOIN (SELECT w.root, pg_catalog.sum(p.relpages::int8) AS pages,
                  pg_catalog.sum(CASE WHEN pg_catalog.pg_stat_get_live_tuples(p.oid) > 0 THEN pg_catalog.pg_stat_get_live_tuples(p.oid)
                           ELSE GREATEST(p.reltuples, 0)::int8 END) AS live
           FROM whole w JOIN pg_catalog.pg_class p ON p.oid = w.part GROUP BY w.root) held ON held.root = c.oid
WHERE n.nspname = ANY ($1) AND c.relkind IN ('r', 'p', 'm')
  AND NOT EXISTS (SELECT FROM pg_catalog.pg_depend d
                  WHERE d.classid = 'pg_catalog.pg_class'::regclass AND d.objid = c.oid AND d.deptype = 'e')`

// reportIndexesSQL is a schema's indexes whole. $2 are the tables another session has locked, whose expressions and
// conditions are not deparsed. %s is a unique index that takes NULLs as equal, 15's.
const reportIndexesSQL = `
SELECT i.indexrelid::int8, n.nspname, t.relname, c.relname, am.amname, i.indnkeyatts::int4, i.indisunique, i.indisvalid,
       i.indisclustered, i.indisreplident AND t.relreplident = 'i', c.relkind = 'I', h.inhparent IS NOT NULL,
       COALESCE(con.contype::text, ''), COALESCE(con.conname, ''), COALESCE(f.conname, ''), COALESCE(p.pid, 0)::int8,
       c.relpages::int8 * pg_catalog.current_setting('block_size')::int8,
       ARRAY(SELECT COALESCE(a.attname, '') FROM pg_catalog.unnest(i.indkey) WITH ORDINALITY k(attnum, ord)
             LEFT JOIN pg_catalog.pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = k.attnum AND k.attnum <> 0 ORDER BY k.ord),
       i.indoption::int2[]::int4[],
       ARRAY(SELECT CASE WHEN k.coll = 0 OR k.coll = a.attcollation THEN '' ELSE pg_catalog.quote_ident(co.collname) END
             FROM ROWS FROM (pg_catalog.unnest(i.indcollation), pg_catalog.unnest(i.indkey)) WITH ORDINALITY k(coll, attnum, ord)
             LEFT JOIN pg_catalog.pg_collation co ON co.oid = k.coll
             LEFT JOIN pg_catalog.pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = k.attnum AND k.attnum <> 0
             WHERE k.ord <= i.indnkeyatts ORDER BY k.ord),
       ARRAY(SELECT CASE WHEN o.opcdefault THEN '' ELSE o.opcname::text END || COALESCE(ia.attoptions::text, '')
             FROM pg_catalog.unnest(i.indclass) WITH ORDINALITY k(opc, ord)
             JOIN pg_catalog.pg_opclass o ON o.oid = k.opc
             LEFT JOIN pg_catalog.pg_attribute ia ON ia.attrelid = i.indexrelid AND ia.attnum = k.ord ORDER BY k.ord),
       i.indrelid = ANY ($2::int8[]::oid[]) AND (i.indexprs IS NOT NULL OR i.indpred IS NOT NULL),
       CASE WHEN i.indexprs IS NULL OR i.indrelid = ANY ($2::int8[]::oid[]) THEN '{}'
            ELSE ARRAY(SELECT CASE WHEN i.indkey[k - 1] = 0 THEN pg_catalog.pg_get_indexdef(i.indexrelid, k, true) ELSE '' END
                       FROM pg_catalog.generate_series(1, i.indnkeyatts) k ORDER BY k) END,
       CASE WHEN i.indpred IS NULL OR i.indrelid = ANY ($2::int8[]::oid[]) THEN '' ELSE pg_catalog.pg_get_expr(i.indpred, i.indrelid) END,
       %s
FROM pg_catalog.pg_index i
JOIN pg_catalog.pg_class c ON c.oid = i.indexrelid
JOIN pg_catalog.pg_class t ON t.oid = i.indrelid
JOIN pg_catalog.pg_namespace n ON n.oid = t.relnamespace
JOIN pg_catalog.pg_am am ON am.oid = c.relam
LEFT JOIN pg_catalog.pg_inherits h ON h.inhrelid = i.indexrelid
LEFT JOIN pg_catalog.pg_constraint con ON con.conindid = i.indexrelid AND con.contype IN ('p', 'u', 'x')
LEFT JOIN (SELECT conindid, pg_catalog.min(conname) AS conname FROM pg_catalog.pg_constraint WHERE contype = 'f' GROUP BY conindid) f ON f.conindid = i.indexrelid
LEFT JOIN pg_catalog.pg_stat_progress_create_index p ON p.index_relid = i.indexrelid
WHERE n.nspname = ANY ($1)
ORDER BY n.nspname, t.relname, c.relname`

// indexUseSQL counts what read each index. %s is the time of the last read, 16's.
var indexUseSQL = fmt.Sprintf(wholeSQL, "'{i,I}'") + `
SELECT w.root::int8, pg_catalog.sum(pg_catalog.pg_stat_get_numscans(w.part))::int8, pg_catalog.sum(c.relpages::int8)::int8 * pg_catalog.current_setting('block_size')::int8,
       pg_catalog.max(%s)
FROM whole w
JOIN pg_catalog.pg_class c ON c.oid = w.part
GROUP BY w.root`

// tableUseSQL counts what read each table, by a scan or an index, its deletes, and the writes that reached its indexes:
// an update that moved no indexed value within a page reaches none.
var tableUseSQL = fmt.Sprintf(wholeSQL, "'{r,p,m}'") + `
SELECT w.root::int8,
       pg_catalog.sum(pg_catalog.pg_stat_get_numscans(w.part)
           + COALESCE((SELECT pg_catalog.sum(pg_catalog.pg_stat_get_numscans(i.indexrelid)) FROM pg_catalog.pg_index i WHERE i.indrelid = w.part), 0))::int8,
       pg_catalog.sum(pg_catalog.pg_stat_get_tuples_deleted(w.part))::int8,
       pg_catalog.sum(pg_catalog.pg_stat_get_tuples_inserted(w.part) + pg_catalog.pg_stat_get_tuples_updated(w.part)
           - pg_catalog.pg_stat_get_tuples_hot_updated(w.part))::int8
FROM whole w
GROUP BY w.root`

// reportKeysSQL is a schema's foreign keys, a partition's copy of its parent's left out.
const reportKeysSQL = `
SELECT con.conname, n.nspname, c.relname,
       ARRAY(SELECT a.attname FROM pg_catalog.unnest(con.conkey) WITH ORDINALITY k(attnum, ord)
             JOIN pg_catalog.pg_attribute a ON a.attrelid = con.conrelid AND a.attnum = k.attnum ORDER BY k.ord),
       rn.nspname, r.relname
FROM pg_catalog.pg_constraint con
JOIN pg_catalog.pg_class c ON c.oid = con.conrelid
JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
JOIN pg_catalog.pg_class r ON r.oid = con.confrelid
JOIN pg_catalog.pg_namespace rn ON rn.oid = r.relnamespace
WHERE con.contype = 'f' AND con.conparentid = 0 AND n.nspname = ANY ($1)
ORDER BY n.nspname, c.relname, con.conname`

// defineSQL is what makes an index as it is, and what a CREATE INDEX leaves out: its tablespace, its comment, and the
// statistics targets of its expressions.
const defineSQL = `
SELECT i.indexrelid::int8, n.nspname, c.relname, c.relkind = 'I', pg_catalog.pg_get_indexdef(i.indexrelid), COALESCE(s.spcname, ''),
       COALESCE(pg_catalog.obj_description(c.oid, 'pg_class'), ''),
       ARRAY(SELECT a.attnum::int4 FROM pg_catalog.pg_attribute a WHERE a.attrelid = c.oid AND a.attstattarget >= 0 ORDER BY a.attnum),
       ARRAY(SELECT a.attstattarget::int4 FROM pg_catalog.pg_attribute a WHERE a.attrelid = c.oid AND a.attstattarget >= 0 ORDER BY a.attnum)
FROM pg_catalog.pg_index i
JOIN pg_catalog.pg_class c ON c.oid = i.indexrelid
JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
LEFT JOIN pg_catalog.pg_tablespace s ON s.oid = c.reltablespace
WHERE i.indexrelid = ANY ($1::int8[]::oid[]) AND NOT i.indrelid = ANY ($2::int8[]::oid[])`

// briefly runs one read of the report's in a transaction of its own, so the locks it takes on what it reads go with
// it: read only, a second's wait for a lock at most, and ten for the statement. The names it reads back are whole,
// whatever the login's search path.
func (d *DB) briefly(ctx context.Context, read func(pgx.Tx) error) error {
	return pgx.BeginTxFunc(ctx, d.pool, pgx.TxOptions{AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT pg_catalog.set_config('lock_timeout', '1s', true), pg_catalog.set_config('statement_timeout', '10s', true), pg_catalog.set_config('search_path', '', true)"); err != nil {
			return err
		}
		return read(tx)
	})
}

// unlocked runs a read that opens the tables it names, given those another session has locked. A table locked after
// they were listed stops the read, which is then tried again.
func (d *DB) unlocked(ctx context.Context, read func(tx pgx.Tx, locked []int64) error) (names []string, err error) {
	for range lockTries {
		err = d.briefly(ctx, func(tx pgx.Tx) error {
			names = nil
			locked := []int64{}
			rows, err := tx.Query(ctx, lockedSQL)
			if err != nil {
				return err
			}
			var id int64
			var name string
			if _, err := pgx.ForEachRow(rows, []any{&id, &name}, func() error {
				locked, names = append(locked, id), append(names, name)
				return nil
			}); err != nil {
				return err
			}
			return read(tx, locked)
		})
		var refused *pgconn.PgError
		if !errors.As(err, &refused) || refused.Code != lockTimeout {
			return names, err
		}
	}
	return names, err
}

func (d *PostgreSQL) IndexFacts(ctx context.Context, schemas []string, step func(dbselectv1.IndexReportStep)) (*engine.IndexFacts, error) {
	f := &engine.IndexFacts{Tables: map[engine.TableName]*engine.TableFact{}, UseKept: true}
	step(dbselectv1.IndexReportStep_INDEX_REPORT_STEP_INDEXES)
	var version int32
	var since *time.Time
	var counts bool
	err := d.briefly(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, reportServerSQL).Scan(&f.ReadTime, &version, &f.Standby, &since, &counts, &f.Replicas, &f.Instance)
	})
	if err != nil {
		return nil, fmt.Errorf("failed to read the server's state: %w", err)
	}
	if since != nil {
		f.UseSince = *since
	}
	// A managed service may keep the function for itself: a replica is then not checked.
	_ = d.briefly(ctx, func(tx pgx.Tx) error { return tx.QueryRow(ctx, systemIdentifierSQL).Scan(&f.Server) })
	d.aurora(ctx, f)

	tables := map[int64]*engine.TableFact{}
	err = d.briefly(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, reportTablesSQL, schemas)
		if err != nil {
			return err
		}
		var id, count, bytes int64
		var schema, table string
		var partitioned bool
		_, err = pgx.ForEachRow(rows, []any{&schema, &table, &id, &partitioned, &count, &bytes}, func() error {
			t := &engine.TableFact{Schema: schema, Name: table, Rows: unsigned(count), Bytes: unsigned(bytes), Partitioned: partitioned}
			tables[id], f.Tables[engine.TableName{Schema: schema, Name: table}] = t, t
			return nil
		})
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("failed to read the tables: %w", err)
	}

	indexes, locked, err := d.reportIndexes(ctx, schemas, version)
	if err != nil {
		return nil, fmt.Errorf("failed to read the indexes: %w", err)
	}
	if len(locked) > 0 {
		f.Notes = append(f.Notes, "Another session has locked "+strings.Join(locked, ", ")+", so an index there that is partial or on an expression was not compared.")
	}
	for _, x := range indexes {
		// An extension's table is the extension's own.
		if _, ok := f.Tables[engine.TableName{Schema: x.Schema, Name: x.Table}]; ok {
			f.Indexes = append(f.Indexes, x)
		}
	}

	step(dbselectv1.IndexReportStep_INDEX_REPORT_STEP_INDEX_USE)
	if !counts {
		f.Gap(dbselectv1.ReportGap_builder{
			Step:    dbselectv1.IndexReportStep_INDEX_REPORT_STEP_INDEX_USE.Enum(),
			Message: new("track_counts is off, so the server counts no index's use."),
			Remedy:  new("ALTER SYSTEM SET track_counts = on;\nSELECT pg_reload_conf();"),
			Setting: new(true),
		}.Build())
	} else if err := d.indexUse(ctx, schemas, version, f, tables); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		f.Gap(engine.UnreadPart(d, dbselectv1.IndexReportStep_INDEX_REPORT_STEP_INDEX_USE, err))
	} else {
		f.UseRead = true
	}

	step(dbselectv1.IndexReportStep_INDEX_REPORT_STEP_FOREIGN_KEYS)
	err = d.briefly(ctx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, reportKeysSQL, schemas)
		if err != nil {
			return err
		}
		f.Keys, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (k engine.KeyFact, err error) {
			err = row.Scan(&k.Name, &k.Schema, &k.Table, &k.Columns, &k.RefSchema, &k.RefTable)
			return k, err
		})
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("failed to read the foreign keys: %w", err)
	}
	return f, nil
}

func unsigned(n int64) *uint64 {
	return new(uint64(max(n, 0)))
}

// reportIndexes reads the schemas' indexes, and names the tables whose partial and expression indexes it could not.
func (d *DB) reportIndexes(ctx context.Context, schemas []string, version int32) ([]*engine.IndexFact, []string, error) {
	equalNulls := "false"
	if version >= 150000 {
		equalNulls = "i.indnullsnotdistinct"
	}
	var out []*engine.IndexFact
	var skipped []string
	_, err := d.unlocked(ctx, func(tx pgx.Tx, locked []int64) error {
		out, skipped = nil, nil
		rows, err := tx.Query(ctx, fmt.Sprintf(reportIndexesSQL, equalNulls), schemas, locked)
		if err != nil {
			return err
		}
		_, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (struct{}, error) {
			var id, builder, bytes int64
			var keyed int32
			var valid, clustered, identity, unread, nulls bool
			var contype, constraint, references string
			var columns, collations, classes, expressions []string
			var options []int32
			x := &engine.IndexFact{}
			err := row.Scan(&id, &x.Schema, &x.Table, &x.Name, &x.Method, &keyed, &x.Unique, &valid,
				&clustered, &identity, &x.Partitioned, &x.Attached,
				&contype, &constraint, &references, &builder, &bytes,
				&columns, &options, &collations, &classes, &unread, &expressions, &x.Filter, &nulls)
			if err != nil {
				return struct{}{}, err
			}
			if unread {
				if name := x.Schema + "." + x.Table; !slices.Contains(skipped, name) {
					skipped = append(skipped, name)
				}
				return struct{}{}, nil
			}
			x.ID, x.Bytes = uint64(id), unsigned(bytes)
			switch x.Method {
			case "btree":
				x.Shape = engine.IndexOrdered
			case "hash":
				x.Shape = engine.IndexHash
			}
			for i := range int(keyed) {
				part := engine.IndexPart{Column: columns[i], Collation: collations[i], Class: classes[i], Order: direction(options[i])}
				if part.Column == "" {
					part.Expression = expressions[i]
				}
				x.Keys = append(x.Keys, part)
			}
			x.Include = columns[keyed:]
			if nulls {
				x.Options = "NULLS NOT DISTINCT"
			}
			switch {
			case contype != "":
				x.Owner = owners[contype] + " " + constraint
			case references != "":
				x.Owner = "the foreign key " + references + ", which references its columns"
			case identity:
				x.Owner = "the table's replica identity"
			case clustered:
				x.Owner = "the order the table was last clustered in"
			}
			switch {
			case valid:
			case builder != 0:
				x.Invalid, x.Wait = "Its build has not finished.", "A session is building it now."
			case x.Partitioned:
				x.Invalid, x.Wait = "It is not attached to an index on every partition.", "Attaching an index of each partition makes it valid."
			default:
				x.Invalid = "Its build did not finish. It is written to and never read."
			}
			out = append(out, x)
			return struct{}{}, nil
		})
		return err
	})
	return out, skipped, err
}

// owners names a constraint's kind by pg_constraint.contype.
var owners = map[string]string{"p": "the primary key", "u": "the unique constraint", "x": "the exclusion constraint"}

// direction spells a key column's pg_index.indoption where it is not the default, ascending with NULLs last.
func direction(option int32) string {
	switch option & 3 {
	case 1:
		return "DESC NULLS LAST"
	case 2:
		return "NULLS FIRST"
	case 3:
		return "DESC"
	}
	return ""
}

// indexUse reads the counters of each index and table, by its oid.
func (d *DB) indexUse(ctx context.Context, schemas []string, version int32, f *engine.IndexFacts, tables map[int64]*engine.TableFact) error {
	last := "NULL::timestamptz"
	if version >= 160000 {
		last = "pg_catalog.pg_stat_get_lastscan(w.part)"
	}
	writes := map[engine.TableName]*uint64{}
	err := d.briefly(ctx, func(tx pgx.Tx) error {
		if err := sameServer(ctx, tx, f.Instance); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, tableUseSQL, schemas)
		if err != nil {
			return err
		}
		var id, reads, deletes, written int64
		_, err = pgx.ForEachRow(rows, []any{&id, &reads, &deletes, &written}, func() error {
			if t, ok := tables[id]; ok {
				t.Reads, t.Deletes, t.Writes = unsigned(reads), unsigned(deletes), unsigned(written)
				writes[engine.TableName{Schema: t.Schema, Name: t.Name}] = t.Writes
			}
			return nil
		})
		return err
	})
	if err != nil {
		return err
	}
	byID := make(map[uint64]*engine.IndexFact, len(f.Indexes))
	for _, x := range f.Indexes {
		byID[x.ID] = x
	}
	return d.briefly(ctx, func(tx pgx.Tx) error {
		if err := sameServer(ctx, tx, f.Instance); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, fmt.Sprintf(indexUseSQL, last), schemas)
		if err != nil {
			return err
		}
		var id, uses, bytes int64
		var read *time.Time
		_, err = pgx.ForEachRow(rows, []any{&id, &uses, &bytes, &read}, func() error {
			x, ok := byID[uint64(id)]
			if !ok {
				return nil
			}
			x.Uses, x.Bytes, x.Writes = unsigned(uses), unsigned(bytes), writes[engine.TableName{Schema: x.Schema, Name: x.Table}]
			if read != nil {
				x.LastUsed = *read
			}
			return nil
		})
		return err
	})
}

// DefineIndexes reads each index's own definition, and what it leaves out.
func (d *PostgreSQL) DefineIndexes(ctx context.Context, indexes []*engine.IndexFact) error {
	byID := make(map[uint64]*engine.IndexFact, len(indexes))
	ids := make([]int64, 0, len(indexes))
	for _, x := range indexes {
		if _, ok := byID[x.ID]; !ok {
			byID[x.ID] = x
			ids = append(ids, int64(x.ID))
		}
	}
	_, err := d.unlocked(ctx, func(tx pgx.Tx, locked []int64) error {
		rows, err := tx.Query(ctx, defineSQL, ids, locked)
		if err != nil {
			return err
		}
		var id int64
		var schema, name, definition, tablespace, comment string
		var partitioned bool
		var numbers, targets []int32
		_, err = pgx.ForEachRow(rows, []any{&id, &schema, &name, &partitioned, &definition, &tablespace, &comment, &numbers, &targets}, func() error {
			if partitioned {
				// The server writes a partitioned index's own part alone: without ONLY it makes the partitions' too.
				definition = strings.Replace(definition, " ON ONLY ", " ON ", 1)
			}
			lines := []string{definition}
			index := ident(schema, name)
			if tablespace != "" {
				lines = append(lines, "ALTER INDEX "+index+" SET TABLESPACE "+ident(tablespace))
			}
			for i, n := range numbers {
				lines = append(lines, fmt.Sprintf("ALTER INDEX %s ALTER COLUMN %d SET STATISTICS %d", index, n, targets[i]))
			}
			if comment != "" {
				lines = append(lines, "COMMENT ON INDEX "+index+" IS "+literal(comment))
			}
			byID[uint64(id)].Definition = strings.Join(lines, ";\n") + ";"
			return nil
		})
		return err
	})
	if err != nil {
		return fmt.Errorf("failed to read the indexes' definitions: %w", err)
	}
	return nil
}

func (*PostgreSQL) IndexSpelling() engine.IndexSpelling {
	return engine.IndexSpelling{
		Forms:             []dbselectv1.IndexStatementForm{engine.PlainForm, engine.ConcurrentlyForm},
		NameLimit:         63,
		KeyLimit:          keyLimit,
		ExpressionCaution: "An index on an expression also gives the planner that expression's statistics.",
		NoMadeDate:        "PostgreSQL keeps no date an index was made, so one made lately looks the same.",
		Create: func(x engine.NewIndex) []*dbselectv1.IndexStatement {
			on := ident(x.Name) + " ON " + ident(x.Schema, x.Table) + " (" + x.Key(dialect) + ");"
			out := []*dbselectv1.IndexStatement{engine.CreatesIndex(engine.PlainForm,
				"CREATE INDEX "+on, "DROP INDEX "+ident(x.Schema, x.Name)+";")}
			if x.Partitioned {
				return out
			}
			return append(out, engine.CreatesIndex(engine.ConcurrentlyForm,
				"CREATE INDEX CONCURRENTLY "+on, "DROP INDEX CONCURRENTLY "+ident(x.Schema, x.Name)+";"))
		},
		Drop: func(x *engine.IndexFact) []*dbselectv1.IndexStatement {
			out := []*dbselectv1.IndexStatement{engine.DropsIndex(engine.PlainForm,
				"DROP INDEX "+ident(x.Schema, x.Name)+";", x.Definition)}
			if x.Partitioned {
				return out
			}
			return append(out, engine.DropsIndex(engine.ConcurrentlyForm,
				"DROP INDEX CONCURRENTLY "+ident(x.Schema, x.Name)+";", strings.Replace(x.Definition, "INDEX ", "INDEX CONCURRENTLY ", 1)))
		},
	}
}

// statementsSQL finds pg_stat_statements: where the extension is, its version, and whether its library is loaded, which
// its own setting tells a login that may not read shared_preload_libraries.
const statementsSQL = `
SELECT COALESCE(n.nspname, ''), COALESCE(e.extversion, ''), pg_catalog.current_setting('pg_stat_statements.max', true) IS NOT NULL,
       pg_catalog.pg_has_role(current_user, 'pg_read_all_stats', 'MEMBER'), current_user::text
FROM (VALUES (1)) one
LEFT JOIN pg_catalog.pg_extension e ON e.extname = 'pg_stat_statements'
LEFT JOIN pg_catalog.pg_namespace n ON n.oid = e.extnamespace`

// countersSQL reads this database's statements without their text, which the server reads from a file. %s is the
// extension's schema. A statement another login ran has no id for a login that may not read it.
const countersSQL = `
SELECT COALESCE(s.queryid, 0), s.userid::int8, COALESCE(pg_catalog.pg_get_userbyid(s.userid), ''),
       pg_catalog.sum(s.calls)::int8, pg_catalog.sum(s.rows)::int8, pg_catalog.sum(s.total_exec_time)::float8, pg_catalog.max(s.max_exec_time)::float8
FROM %s.pg_stat_statements(false) s
WHERE s.dbid = (SELECT oid FROM pg_catalog.pg_database WHERE datname = pg_catalog.current_database())
GROUP BY 1, 2, 3`

const textsSQL = `
SELECT s.queryid, s.userid::int8, s.query
FROM %s.pg_stat_statements(true) s
WHERE s.dbid = (SELECT oid FROM pg_catalog.pg_database WHERE datname = pg_catalog.current_database()) AND s.queryid = ANY ($1)`

func (d *PostgreSQL) QueryCounters(ctx context.Context, _ bool) (*engine.QueryCounters, error) {
	out := &engine.QueryCounters{Source: "pg_stat_statements"}
	var schema, version, user string
	var loaded, all bool
	err := d.briefly(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, statementsSQL).Scan(&schema, &version, &loaded, &all, &user)
	})
	if err != nil {
		return nil, fmt.Errorf("failed to look for pg_stat_statements: %w", err)
	}
	gap := dbselectv1.ReportGap_builder{Step: dbselectv1.IndexReportStep_INDEX_REPORT_STEP_QUERIES.Enum(), Setting: new(true)}
	switch {
	case !loaded:
		gap.Message = new("The library pg_stat_statements is not loaded, so the server keeps no statistics of its statements.")
		gap.Remedy = new("ALTER SYSTEM SET shared_preload_libraries = 'pg_stat_statements';\n-- Restart the server, then:\nCREATE EXTENSION pg_stat_statements;")
		gap.Cost = new("Takes a restart of the server. Name the libraries already in shared_preload_libraries too: this replaces the list.")
	case schema == "":
		gap.Message = new("The library pg_stat_statements is loaded, but this database does not have its extension.")
		gap.Remedy = new("CREATE EXTENSION pg_stat_statements;")
	case older(version, 1, 9):
		gap.Message = new("The extension pg_stat_statements is version " + version + ", from an older server.")
		gap.Remedy = new("ALTER EXTENSION pg_stat_statements UPDATE;")
	}
	if gap.Message != nil {
		out.Gaps = append(out.Gaps, gap.Build())
		return out, nil
	}
	hidden := false
	err = d.briefly(ctx, func(tx pgx.Tx) error {
		var since *time.Time
		var dropped int64
		err := tx.QueryRow(ctx, "SELECT pg_catalog.now(), stats_reset, dealloc FROM "+ident(schema)+".pg_stat_statements_info").Scan(&out.ReadTime, &since, &dropped)
		if err != nil {
			return err
		}
		if since != nil {
			out.Since = *since
		}
		out.Dropped = uint64(dropped)
		rows, err := tx.Query(ctx, fmt.Sprintf(countersSQL, ident(schema)))
		if err != nil {
			return err
		}
		var id, userID, calls, returned int64
		var name string
		var total, longest float64
		_, err = pgx.ForEachRow(rows, []any{&id, &userID, &name, &calls, &returned, &total, &longest}, func() error {
			if id == 0 {
				hidden = true
				return nil
			}
			out.Queries = append(out.Queries, &engine.QueryCounter{
				ID: fmt.Sprint(id), Key: fmt.Sprint(id, "/", userID), Database: d.info.Database, Username: name,
				Calls: uint64(calls), Rows: uint64(returned), Total: total, Max: new(longest),
			})
			return nil
		})
		return err
	})
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		out.Gaps = append(out.Gaps, engine.UnreadPart(d, dbselectv1.IndexReportStep_INDEX_REPORT_STEP_QUERIES, err))
		return out, nil
	}
	if hidden && !all {
		out.Gaps = append(out.Gaps, dbselectv1.ReportGap_builder{
			Step:    dbselectv1.IndexReportStep_INDEX_REPORT_STEP_QUERIES.Enum(),
			Message: new("The statements of other logins are left out: this login may read its own alone."),
			Remedy:  new("GRANT pg_read_all_stats TO " + ident(user) + ";"),
		}.Build())
	}
	return out, nil
}

// older reports an extension's version below major.minor.
func older(version string, major, minor int) bool {
	var a, b int
	_, _ = fmt.Sscanf(version, "%d.%d", &a, &b)
	return a < major || a == major && b < minor
}

func (d *PostgreSQL) QueryTexts(ctx context.Context, _ bool, queries []*engine.QueryCounter) error {
	if len(queries) == 0 {
		return nil
	}
	ids := make([]int64, 0, len(queries))
	byKey := make(map[string]*engine.QueryCounter, len(queries))
	for _, q := range queries {
		var id int64
		if _, err := fmt.Sscan(q.ID, &id); err != nil {
			return err
		}
		ids, byKey[q.Key] = append(ids, id), q
	}
	return d.briefly(ctx, func(tx pgx.Tx) error {
		var schema, version, user string
		var loaded, all bool
		if err := tx.QueryRow(ctx, statementsSQL).Scan(&schema, &version, &loaded, &all, &user); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, fmt.Sprintf(textsSQL, ident(schema)), ids)
		if err != nil {
			return err
		}
		var id, userID int64
		var text *string
		_, err = pgx.ForEachRow(rows, []any{&id, &userID, &text}, func() error {
			// The report's own reads of the list are no one's slow query.
			if q := byKey[fmt.Sprint(id, "/", userID)]; q != nil && text != nil && !strings.Contains(*text, "pg_stat_statements") {
				q.Text = *text
			}
			return nil
		})
		return err
	})
}
