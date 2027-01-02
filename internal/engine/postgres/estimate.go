package postgres

// ownRowsSQL is about how many rows the relation c holds itself, and -1 where nothing tells. It takes no lock.
//
// Two counts are kept. reltuples is the last VACUUM's, ANALYZE's, or index build's, and -1 before the first. The
// statistics' live count follows every write, but it is lost with the statistics in a crash, a promotion, and an
// upgrade, and then counts from zero. They saw the relation from its first row where they saw about as many inserts as
// reltuples counts, or more. Else they count from live where they saw a VACUUM or an ANALYZE, and from reltuples where
// they saw none. What a transaction that was rolled back did is in ins and del, and in dead for its inserts alone.
//
// A session sends its counts up to a second late, and an ANALYZE within that second counts its rows too: live then has
// them twice, or is without twice those it deleted. So it is held between what the inserts allow. An ANALYZE in the
// transaction that wrote the rows leaves them out of live until then, so there are no fewer than it counted, without the
// deletes.
const ownRowsSQL = `(
  SELECT CASE
      WHEN c.reltuples < 0 AND (s.ins = 0 OR s.ins < s.gone) THEN -1
      WHEN s.ins >= 0.9 * c.reltuples THEN LEAST(GREATEST(s.live, LEAST(c.reltuples, s.ins - s.del)), s.ins)
      WHEN s.counted THEN GREATEST(s.live, c.reltuples - s.del)
      ELSE GREATEST(c.reltuples + s.ins - s.gone, 0) END
  FROM (SELECT a.*, LEAST(a.dead, GREATEST(a.del, a.dead - a.upd)) AS gone
        FROM (SELECT pg_catalog.pg_stat_get_live_tuples(c.oid)::float8 AS live, pg_catalog.pg_stat_get_dead_tuples(c.oid)::float8 AS dead,
                     pg_catalog.pg_stat_get_tuples_inserted(c.oid)::float8 AS ins, pg_catalog.pg_stat_get_tuples_updated(c.oid)::float8 AS upd,
                     pg_catalog.pg_stat_get_tuples_deleted(c.oid)::float8 AS del,
                     COALESCE(pg_catalog.pg_stat_get_last_analyze_time(c.oid), pg_catalog.pg_stat_get_last_autoanalyze_time(c.oid),
                              pg_catalog.pg_stat_get_last_vacuum_time(c.oid), pg_catalog.pg_stat_get_last_autovacuum_time(c.oid)) IS NOT NULL AS counted
              OFFSET 0) a) s)`

// treeSQL begins a query of the relation c and every one that inherits from it, as a partition does.
const treeSQL = `WITH RECURSIVE tree (oid) AS (
    SELECT c.oid UNION SELECT i.inhrelid FROM tree JOIN pg_catalog.pg_inherits i ON i.inhparent = tree.oid)`

// estimateSQL is about how many rows a query of the relation c reads, and -1 where nothing tells.
const estimateSQL = `CASE WHEN c.relhassubclass THEN COALESCE((
  ` + treeSQL + `
  SELECT pg_catalog.sum(r.own) FROM tree JOIN pg_catalog.pg_class c ON c.oid = tree.oid CROSS JOIN LATERAL (SELECT ` + ownRowsSQL + `::float8) r (own)
  WHERE c.relkind <> 'p' AND r.own >= 0), c.reltuples)::float8 ELSE ` + ownRowsSQL + `::float8 END`

// sizedEstimateSQL is estimateSQL where the relation's size may be read, which waits for a lock on it. A table has no
// more pages than it had when it was counted and rows written since, or the statistics lost some of them: then it holds as
// many rows a page as when it was counted.
const sizedEstimateSQL = `CASE
           WHEN c.relkind NOT IN ('r', 'm') OR c.relhassubclass THEN ` + estimateSQL + `
           WHEN pg_catalog.pg_relation_size(c.oid) = 0 THEN 0
           WHEN ` + pagesSQL + ` <= c.relpages + pg_catalog.pg_stat_get_tuples_inserted(c.oid) + pg_catalog.pg_stat_get_tuples_updated(c.oid) THEN ` + ownRowsSQL + `::float8
           WHEN c.reltuples > 0 AND c.relpages > 0 THEN pg_catalog.round(c.reltuples::float8 * ` + pagesSQL + ` / c.relpages)
           ELSE -1 END`

const pagesSQL = `(pg_catalog.pg_relation_size(c.oid) / pg_catalog.current_setting('block_size')::int8)`
