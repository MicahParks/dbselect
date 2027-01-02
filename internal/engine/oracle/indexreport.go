package oracle

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/sijms/go-ora/v3/network"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

var (
	_ engine.IndexReporter = (*DB)(nil)
	_ engine.QueryLister   = (*DB)(nil)
)

// reportWait is how long one read of the report may take: a dictionary view is slow on a cold server.
const reportWait = 30 * time.Second

// Every view here is free to read. Oracle counts reading a view of the Diagnostics or Tuning Pack as using it, lets
// any login with the role read one, and bills for it: TestIndexReportReadsNoPack holds this package to that.
const (
	reportTablesSQL = `
SELECT t.owner, t.table_name, NVL(t.num_rows, -1), CASE t.partitioned WHEN 'YES' THEN 1 ELSE 0 END
FROM sys.all_tables t
WHERE t.owner IN (%s) AND t.nested = 'NO' AND t.secondary = 'N' AND t.dropped = 'NO' AND (t.iot_type IS NULL OR t.iot_type = 'IOT')
  AND NOT EXISTS (SELECT 1 FROM sys.all_mviews m WHERE m.owner = t.owner AND m.mview_name = t.table_name)`

	// reportIndexesSQL is each index with a row per part. A descending part is an expression, the column's quoted name.
	reportIndexesSQL = `
SELECT i.table_owner, i.table_name, i.index_name, i.owner, i.index_type, i.uniqueness, i.status, i.visibility, i.partitioned, i.indexing,
       ic.column_name, ic.descend, ic.column_position
FROM sys.all_indexes i
JOIN sys.all_ind_columns ic ON ic.index_owner = i.owner AND ic.index_name = i.index_name
WHERE i.table_owner IN (%s) AND i.index_type NOT IN ('LOB', 'CLUSTER')
ORDER BY i.table_owner, i.table_name, i.index_name, i.owner, ic.column_position`

	reportExpressionsSQL = `
SELECT e.table_owner, e.table_name, e.index_name, e.column_position, e.column_expression
FROM sys.all_ind_expressions e
WHERE e.table_owner IN (%s) AND e.index_owner = e.table_owner`

	reportLocalSQL = `
SELECT p.owner, p.index_name, p.locality FROM sys.all_part_indexes p WHERE p.owner IN (%s)`

	reportMadeSQL = `
SELECT o.owner, o.object_name, o.object_id, FROM_TZ(CAST(o.created AS TIMESTAMP), TO_CHAR(SYSTIMESTAMP, 'TZH:TZM'))
FROM sys.all_objects o
WHERE o.owner IN (%s) AND o.object_type = 'INDEX'`

	// reportOwnersSQL is the index that holds each primary and unique key, which may be neither unique nor of its name.
	reportOwnersSQL = `
SELECT c.owner, c.table_name, c.index_name, c.constraint_name, c.constraint_type
FROM sys.all_constraints c
WHERE c.owner IN (%s) AND c.constraint_type IN ('P', 'U') AND c.index_name IS NOT NULL`

	// reportKeysSQL has no name for a parent the login may not see.
	reportKeysSQL = `
SELECT c.owner, c.table_name, c.constraint_name, cc.column_name, c.r_owner, rc.table_name
FROM sys.all_constraints c
JOIN sys.all_cons_columns cc ON cc.owner = c.owner AND cc.constraint_name = c.constraint_name AND cc.table_name = c.table_name
LEFT JOIN sys.all_cons_columns rc ON rc.owner = c.r_owner AND rc.constraint_name = c.r_constraint_name AND rc.position = cc.position
WHERE c.owner IN (%s) AND c.constraint_type = 'R' AND c.table_name NOT LIKE 'BIN$%%'
ORDER BY c.owner, c.table_name, c.constraint_name, cc.position`

	reportSizesSQL = `
SELECT s.owner, s.segment_name, SUM(s.bytes)
FROM sys.dba_segments s
WHERE s.owner IN (%s) AND s.segment_type NOT LIKE 'LOB%%'
GROUP BY s.owner, s.segment_name`

	// sinceSQL is the last time index use can have begun: as the database was made, as a pluggable one was, or as an
	// upgrade ran, since only 12.2 and later keep it.
	sinceSQL = `
SELECT FROM_TZ(CAST(GREATEST(d.created, NVL((SELECT MAX(p.creation_time) FROM sys.v_$pdbs p WHERE p.con_id = SYS_CONTEXT('USERENV', 'CON_ID')), d.created),
                NVL((SELECT CAST(MAX(h.action_time) AS DATE) FROM sys.dba_registry_history h WHERE h.action = 'UPGRADE'), d.created)) AS TIMESTAMP),
              TO_CHAR(SYSTIMESTAMP, 'TZH:TZM')),
       d.database_role, TO_CHAR(d.dbid),
       (SELECT COUNT(*) FROM sys.v_$archive_dest_status a WHERE a.status = 'VALID' AND a.database_mode LIKE 'OPEN_READ-ONLY%%'),
       NVL((SELECT MIN(u.index_stats_enabled) FROM sys.v_$index_usage_info u), 0),
       NVL((SELECT MIN(u.index_stats_collection_type) FROM sys.v_$index_usage_info u), 0)
FROM sys.v_$database d`

	indexUseSQL = `
SELECT u.object_id, u.total_access_count, FROM_TZ(CAST(u.last_used AS TIMESTAMP), TO_CHAR(SYSTIMESTAMP, 'TZH:TZM'))
FROM sys.dba_index_usage u
WHERE u.owner IN (%s)`
)

// in fills a query's %s with a bind for each value.
func in(query string, values []string) (string, []any) {
	args := make([]any, len(values))
	names := make([]string, len(values))
	for i, v := range values {
		args[i], names[i] = v, fmt.Sprintf(":%d", i+1)
	}
	return strings.ReplaceAll(strings.Replace(query, "%s", strings.Join(names, ", "), 1), "%%", "%"), args
}

func (d *DB) eachBriefly(ctx context.Context, conn sqldb.Queryer, query string, values []string, fn func(*sql.Rows) error) error {
	ctx, cancel := context.WithTimeout(ctx, reportWait)
	defer cancel()
	query, args := in(query, values)
	return sqldb.Each(ctx, conn, query, args, fn)
}

// IndexFacts reads the dictionary, whose reads take no lock.
func (d *DB) IndexFacts(ctx context.Context, schemas []string, step func(dbselectv1.IndexReportStep)) (*engine.IndexFacts, error) {
	f := &engine.IndexFacts{Tables: map[engine.TableName]*engine.TableFact{}, UseKept: true}
	if len(schemas) == 0 {
		return f, nil
	}
	step(dbselectv1.IndexReportStep_INDEX_REPORT_STEP_INDEXES)
	conn, release, err := d.catalogConn(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	if err := d.reportCatalog(ctx, conn, schemas, f, step); err != nil {
		return nil, err
	}
	step(dbselectv1.IndexReportStep_INDEX_REPORT_STEP_INDEX_USE)
	if err := d.indexUse(ctx, conn, schemas, f); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		f.UseRead = false
		f.Gap(d.refused(ctx, conn, dbselectv1.IndexReportStep_INDEX_REPORT_STEP_INDEX_USE, err))
	}
	return f, nil
}

func (d *DB) reportCatalog(ctx context.Context, conn *sql.Conn, schemas []string, f *engine.IndexFacts, step func(dbselectv1.IndexReportStep)) error {
	if err := conn.QueryRowContext(ctx, "SELECT SYSTIMESTAMP FROM sys.dual").Scan(&f.ReadTime); err != nil {
		return fmt.Errorf("failed to read the server's time: %w", err)
	}
	if err := d.eachBriefly(ctx, conn, reportTablesSQL, schemas, func(rows *sql.Rows) error {
		var t engine.TableFact
		var count int64
		if err := rows.Scan(&t.Schema, &t.Name, &count, &t.Partitioned); err != nil {
			return err
		}
		if count >= 0 {
			t.Rows = new(uint64(count))
		}
		f.Tables[engine.TableName{Schema: t.Schema, Name: t.Name}] = &t
		return nil
	}); err != nil {
		return fmt.Errorf("failed to read the tables: %w", err)
	}
	byName := map[[2]string]*engine.IndexFact{}
	elsewhere := map[string]bool{}
	if err := d.eachBriefly(ctx, conn, reportIndexesSQL, schemas, func(rows *sql.Rows) error {
		var x engine.IndexFact
		var part engine.IndexPart
		var owner, uniqueness, status, visibility, partitioned, indexing, descend string
		var position int
		if err := rows.Scan(&x.Schema, &x.Table, &x.Name, &owner, &x.Method, &uniqueness, &status, &visibility, &partitioned, &indexing,
			&part.Column, &descend, &position); err != nil {
			return err
		}
		if _, ok := f.Tables[engine.TableName{Schema: x.Schema, Name: x.Table}]; !ok {
			return nil
		}
		if owner != x.Schema {
			elsewhere[owner+"."+x.Name] = true
			return nil
		}
		if descend == "DESC" {
			part.Order = "DESC"
		}
		name := [2]string{x.Schema, x.Name}
		if at, ok := byName[name]; ok {
			at.Keys = append(at.Keys, part)
			return nil
		}
		x.Method = strings.TrimPrefix(x.Method, "FUNCTION-BASED ")
		switch x.Method {
		case "NORMAL", "IOT - TOP":
			x.Method, x.Whole = "NORMAL", x.Method == "IOT - TOP"
			x.Shape = engine.IndexOrdered
		case "NORMAL/REV", "BITMAP":
			// Neither is read by the start of its key as a B-tree is, but each finds a whole one: Oracle uses it for a
			// foreign key's, and refuses a second index on the same columns.
			x.Shape = engine.IndexHash
		}
		x.Unique, x.Hidden, x.Keys = uniqueness == "UNIQUE", visibility == "INVISIBLE", []engine.IndexPart{part}
		if partitioned == "YES" {
			x.Options = "PARTITIONED"
		}
		if indexing == "PARTIAL" {
			x.Options += " INDEXING PARTIAL"
		}
		if status == "UNUSABLE" {
			x.Invalid = "It is unusable: no query reads it, and no change of a row keeps it."
		}
		f.Indexes = append(f.Indexes, &x)
		byName[name] = &x
		return nil
	}); err != nil {
		return fmt.Errorf("failed to read the indexes: %w", err)
	}
	if len(elsewhere) > 0 {
		f.Notes = append(f.Notes, fmt.Sprintf("%d indexes of these tables belong to another schema and were not compared: %s.", len(elsewhere), strings.Join(slices.Sorted(maps.Keys(elsewhere)), ", ")))
	}
	if err := d.eachBriefly(ctx, conn, reportExpressionsSQL, schemas, func(rows *sql.Rows) error {
		var schema, table, index string
		var position int
		var expression sql.NullString
		if err := rows.Scan(&schema, &table, &index, &position, &expression); err != nil {
			return err
		}
		x, ok := byName[[2]string{schema, index}]
		if !ok || position > len(x.Keys) {
			return nil
		}
		part := &x.Keys[position-1]
		text := expression.String
		if part.Order != "" && len(text) > 2 && text[0] == '"' && strings.IndexByte(text[1:], '"') == len(text)-2 {
			part.Column = text[1 : len(text)-1]
			return nil
		}
		part.Column, part.Expression = "", text
		return nil
	}); err != nil {
		return fmt.Errorf("failed to read the indexes' expressions: %w", err)
	}
	for _, read := range []struct {
		query string
		row   func(*sql.Rows) error
	}{
		{reportLocalSQL, func(rows *sql.Rows) error {
			var name [2]string
			var locality string
			if err := rows.Scan(&name[0], &name[1], &locality); err != nil {
				return err
			}
			if x, ok := byName[name]; ok {
				x.Options = locality + " " + x.Options
			}
			return nil
		}},
		{reportOwnersSQL, func(rows *sql.Rows) error {
			var schema, table, index, constraint, kind string
			if err := rows.Scan(&schema, &table, &index, &constraint, &kind); err != nil {
				return err
			}
			if x, ok := byName[[2]string{schema, index}]; ok && x.Table == table {
				x.Owner = "the unique constraint " + constraint
				if kind == "P" {
					x.Owner = "the primary key"
				}
			}
			return nil
		}},
		{reportMadeSQL, func(rows *sql.Rows) error {
			var name [2]string
			var id int64
			var made time.Time
			if err := rows.Scan(&name[0], &name[1], &id, &made); err != nil {
				return err
			}
			if x, ok := byName[name]; ok {
				x.ID, x.Made = uint64(id), made
			}
			return nil
		}},
	} {
		if err := d.eachBriefly(ctx, conn, read.query, schemas, read.row); err != nil {
			return fmt.Errorf("failed to read the indexes: %w", err)
		}
	}
	step(dbselectv1.IndexReportStep_INDEX_REPORT_STEP_FOREIGN_KEYS)
	query, args := in(reportKeysSQL, schemas)
	keys, err := sqldb.ReportKeys(ctx, conn, query, args...)
	if err != nil {
		return fmt.Errorf("failed to read the foreign keys: %w", err)
	}
	f.Keys = keys
	// A size is context, not a finding: a login without the role has none.
	_ = d.eachBriefly(ctx, conn, reportSizesSQL, schemas, func(rows *sql.Rows) error {
		var name [2]string
		var size int64
		if err := rows.Scan(&name[0], &name[1], &size); err != nil {
			return err
		}
		if x, ok := byName[name]; ok {
			x.Bytes = new(uint64(size))
		}
		if t, ok := f.Tables[engine.TableName{Schema: name[0], Name: name[1]}]; ok {
			t.Bytes = new(uint64(size))
		}
		return nil
	})
	return ctx.Err()
}

// indexUse reads what Oracle has counted since 12.2, which it writes down every 15 minutes. An index it has not
// counted has no row.
func (d *DB) indexUse(ctx context.Context, conn *sql.Conn, schemas []string, f *engine.IndexFacts) error {
	var role string
	var standbys, enabled, collection int
	bounded, cancel := context.WithTimeout(ctx, reportWait)
	defer cancel()
	if err := conn.QueryRowContext(bounded, strings.ReplaceAll(sinceSQL, "%%", "%")).Scan(&f.UseSince, &role, &f.Server, &standbys, &enabled, &collection); err != nil {
		return err
	}
	if enabled == 0 {
		f.Gap(dbselectv1.ReportGap_builder{
			Step:    dbselectv1.IndexReportStep_INDEX_REPORT_STEP_INDEX_USE.Enum(),
			Message: new("Index usage tracking is off on this server, so it counts no index's use."),
		}.Build())
		return nil
	}
	byID := make(map[uint64]*engine.IndexFact, len(f.Indexes))
	for _, x := range f.Indexes {
		byID[x.ID], x.Uses = x, new(uint64(0))
	}
	if err := d.eachBriefly(ctx, conn, indexUseSQL, schemas, func(rows *sql.Rows) error {
		var id, uses int64
		var last sql.NullTime
		if err := rows.Scan(&id, &uses, &last); err != nil {
			return err
		}
		if x, ok := byID[uint64(id)]; ok {
			x.Uses, x.LastUsed = new(uint64(uses)), last.Time
		}
		return nil
	}); err != nil {
		return err
	}
	f.UseRead = true
	f.Standby = role != "PRIMARY"
	if standbys > 0 {
		f.UseHeld = "A standby of this database is open to queries, and Oracle does not count what reads an index there."
	}
	if collection == 1 {
		f.Notes = append(f.Notes, "Oracle samples index use by default, so an index read only now and then may be missing from its counters.")
	}
	return nil
}

// refused is a part a statement could not read: where the login may not, with the role it needs.
func (d *DB) refused(ctx context.Context, q sqldb.Queryer, step dbselectv1.IndexReportStep, err error) *dbselectv1.ReportGap {
	gap := engine.UnreadPart(d, step, err)
	var denied *network.OracleError
	// ORA-00942 is a view the login may not see, ORA-01031 and 26ai's ORA-41900 a missing privilege.
	if errors.As(err, &denied) && slices.Contains([]int{942, 1031, 41900}, denied.ErrCode) {
		var user string
		if sqldb.Each(ctx, q, "SELECT USER FROM sys.dual", nil, func(rows *sql.Rows) error { return rows.Scan(&user) }) != nil {
			return gap
		}
		gap.SetMessage("This login does not have SELECT_CATALOG_ROLE.")
		gap.SetRemedy("GRANT SELECT_CATALOG_ROLE TO " + quote(user) + ";")
	}
	return gap
}

// indexTransforms ask DBMS_METADATA for an index as it stands, its tablespace included, without its storage's sizes.
const indexTransforms = `
BEGIN
  SYS.DBMS_METADATA.SET_TRANSFORM_PARAM(SYS.DBMS_METADATA.SESSION_TRANSFORM, 'DEFAULT');
  SYS.DBMS_METADATA.SET_TRANSFORM_PARAM(SYS.DBMS_METADATA.SESSION_TRANSFORM, 'STORAGE', FALSE);
  SYS.DBMS_METADATA.SET_TRANSFORM_PARAM(SYS.DBMS_METADATA.SESSION_TRANSFORM, 'SQLTERMINATOR', FALSE);
END;`

// DefineIndexes asks for each index's DDL on one session, since asking for the transforms is the slowest part of it.
func (d *DB) DefineIndexes(ctx context.Context, indexes []*engine.IndexFact) error {
	conn, release, err := d.catalogConn(ctx)
	if err != nil {
		return err
	}
	defer release()
	// The transforms are the session's, which the pool keeps no longer than this.
	defer func() { _ = conn.Raw(func(any) error { return driver.ErrBadConn }) }()
	if _, err := conn.ExecContext(ctx, unplanted(indexTransforms)); err != nil {
		return fmt.Errorf("failed to ask for the indexes' definitions: %w", err)
	}
	for _, x := range indexes {
		text, err := definition(ctx, conn, x)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// An index that is gone, or another login's: a finding with no definition has no DROP.
		if err == nil && text != "" {
			x.Definition = text + ";"
		}
	}
	return nil
}

func definition(ctx context.Context, conn *sql.Conn, x *engine.IndexFact) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, reportWait)
	defer cancel()
	var text sql.NullString
	err := conn.QueryRowContext(ctx, "SELECT SYS.DBMS_METADATA.GET_DDL('INDEX', :1, :2) FROM sys.dual", x.Name, x.Schema).Scan(&text)
	return strings.TrimSpace(text.String), err
}

func (d *DB) IndexSpelling() engine.IndexSpelling {
	return engine.IndexSpelling{
		Forms:     []dbselectv1.IndexStatementForm{engine.PlainForm, engine.OnlineForm, engine.HideForm},
		NameLimit: 128,
		KeyLimit:  keyLimit,
		LooksUp:   true,
		Create: func(x engine.NewIndex) []*dbselectv1.IndexStatement {
			name := quote(x.Schema, x.Name)
			make := "CREATE INDEX " + name + " ON " + quote(x.Schema, x.Table) + " (" + x.Key(dialect) + ")"
			return []*dbselectv1.IndexStatement{
				engine.CreatesIndex(engine.PlainForm, make+";", "DROP INDEX "+name+";"),
				engine.CreatesIndex(engine.OnlineForm, make+" ONLINE;", "DROP INDEX "+name+" ONLINE;"),
			}
		},
		Drop: func(x *engine.IndexFact) []*dbselectv1.IndexStatement {
			name := quote(x.Schema, x.Name)
			out := []*dbselectv1.IndexStatement{
				engine.DropsIndex(engine.PlainForm, "DROP INDEX "+name+";", x.Definition),
				engine.DropsIndex(engine.OnlineForm, "DROP INDEX "+name+" ONLINE;", x.Definition),
			}
			if x.Hidden {
				return out
			}
			return append(out, engine.ChangesIndex(engine.HideForm, "ALTER INDEX "+name+" INVISIBLE;", "ALTER INDEX "+name+" VISIBLE;"))
		},
		Show: func(x *engine.IndexFact) string {
			return "ALTER INDEX " + quote(x.Schema, x.Name) + " VISIBLE;"
		},
		Repair: func(x *engine.IndexFact) []*dbselectv1.IndexStatement {
			change := "ALTER INDEX " + quote(x.Schema, x.Name)
			return []*dbselectv1.IndexStatement{
				engine.ChangesIndex(engine.PlainForm, change+" REBUILD;", change+" UNUSABLE;"),
				engine.ChangesIndex(engine.OnlineForm, change+" REBUILD ONLINE;", change+" UNUSABLE;"),
			}
		},
	}
}

// The statements the server still holds, a row for each plan. V$SQLSTATS keeps one after its cursors go, and V$SQL says
// whose it was: Oracle's own are left out.
const (
	statementsSQL = `
SELECT s.sql_id, MIN(q.username), SUM(s.executions), SUM(s.rows_processed), SUM(s.elapsed_time) / 1000,
       FROM_TZ(CAST(MAX(s.last_active_time) AS TIMESTAMP), TO_CHAR(SYSTIMESTAMP, 'TZH:TZM'))
FROM sys.v_$sqlstats s
LEFT JOIN (SELECT sql_id, MIN(parsing_schema_name) AS username FROM sys.v_$sql GROUP BY sql_id) q ON q.sql_id = s.sql_id
WHERE NOT EXISTS (SELECT 1 FROM sys.all_users u WHERE u.username = q.username AND u.oracle_maintained = 'Y')
GROUP BY s.sql_id`
	statementTextsSQL = `
SELECT s.sql_id, s.sql_fulltext FROM sys.v_$sqlstats s WHERE s.sql_id IN (%s)`
)

func (d *DB) QueryCounters(ctx context.Context, _ bool) (*engine.QueryCounters, error) {
	out := &engine.QueryCounters{Source: "V$SQLSTATS"}
	err := d.db.QueryRowContext(ctx, "SELECT SYSTIMESTAMP FROM sys.dual").Scan(&out.ReadTime)
	if err == nil {
		err = d.eachBriefly(ctx, d.db, statementsSQL, nil, func(rows *sql.Rows) error {
			var q engine.QueryCounter
			var user sql.NullString
			var last sql.NullTime
			if err := rows.Scan(&q.ID, &user, &q.Calls, &q.Rows, &q.Total, &last); err != nil {
				return err
			}
			q.Key, q.Username, q.LastRun = q.ID, user.String, last.Time
			out.Queries = append(out.Queries, &q)
			return nil
		})
	}
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		out.Queries = nil
		out.Gaps = append(out.Gaps, d.refused(ctx, d.db, dbselectv1.IndexReportStep_INDEX_REPORT_STEP_QUERIES, err))
	}
	return out, nil
}

func (d *DB) QueryTexts(ctx context.Context, _ bool, queries []*engine.QueryCounter) error {
	if len(queries) == 0 {
		return nil
	}
	byID := make(map[string]*engine.QueryCounter, len(queries))
	ids := make([]string, len(queries))
	for i, q := range queries {
		byID[q.ID], ids[i] = q, q.ID
	}
	return d.eachBriefly(ctx, d.db, statementTextsSQL, ids, func(rows *sql.Rows) error {
		var id string
		var text sql.NullString
		if err := rows.Scan(&id, &text); err != nil {
			return err
		}
		// The report's own reads of the counters are no one's slow query.
		if q, ok := byID[id]; ok && !strings.Contains(text.String, "v$sqlstats") && !strings.Contains(text.String, "dba_index_usage") {
			q.Text = text.String
		}
		return nil
	})
}
