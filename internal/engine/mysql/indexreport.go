package mysql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

var (
	_ engine.IndexReporter = (*MySQL)(nil)
	_ engine.QueryLister   = (*MySQL)(nil)
)

// reportIndexesSQL is each index with a row per part. %s are what the servers differ in: a part's expression, and an
// index the planner is told to leave out. CARDINALITY is left out: reading it opens the table.
const reportIndexesSQL = `
SELECT s.TABLE_SCHEMA, s.TABLE_NAME, s.INDEX_NAME, s.NON_UNIQUE = 0, s.INDEX_TYPE, COALESCE(s.COLUMN_NAME, ''), %s,
       COALESCE(s.SUB_PART, 0), COALESCE(s.COLLATION, 'A') = 'D', %s
FROM information_schema.STATISTICS s
WHERE s.TABLE_SCHEMA IN (%s)
ORDER BY s.TABLE_SCHEMA, s.TABLE_NAME, s.INDEX_NAME, s.SEQ_IN_INDEX`

const reportTablesSQL = `
SELECT t.TABLE_SCHEMA, t.TABLE_NAME, COALESCE(t.ENGINE, '')
FROM information_schema.TABLES t
WHERE t.TABLE_SCHEMA IN (%s) AND t.TABLE_TYPE = 'BASE TABLE'`

const reportKeysSQL = `
SELECT k.TABLE_SCHEMA, k.TABLE_NAME, k.CONSTRAINT_NAME, k.COLUMN_NAME, k.REFERENCED_TABLE_SCHEMA, k.REFERENCED_TABLE_NAME
FROM information_schema.KEY_COLUMN_USAGE k
WHERE k.TABLE_SCHEMA IN (%s) AND k.REFERENCED_TABLE_NAME IS NOT NULL
ORDER BY k.TABLE_SCHEMA, k.TABLE_NAME, k.CONSTRAINT_NAME, k.ORDINAL_POSITION`

// referencedKeysSQL is the columns the foreign keys of any schema reference in these: InnoDB refuses to drop the last
// index that begins with them.
const referencedKeysSQL = `
SELECT k.REFERENCED_TABLE_SCHEMA, k.REFERENCED_TABLE_NAME, CONCAT(k.TABLE_SCHEMA, '.', k.CONSTRAINT_NAME), k.REFERENCED_COLUMN_NAME, k.TABLE_SCHEMA, k.TABLE_NAME
FROM information_schema.KEY_COLUMN_USAGE k
WHERE k.REFERENCED_TABLE_SCHEMA IN (%s)
ORDER BY k.REFERENCED_TABLE_SCHEMA, k.REFERENCED_TABLE_NAME, k.TABLE_SCHEMA, k.TABLE_NAME, k.CONSTRAINT_NAME, k.ORDINAL_POSITION`

// The sizes InnoDB keeps in tables of its own, and, for a login that may not read them, a table's estimates.
const (
	indexSizesSQL = `
SELECT database_name, table_name, index_name, SUM(stat_value) * @@innodb_page_size
FROM mysql.innodb_index_stats
WHERE stat_name = 'size' AND database_name IN (%s)
GROUP BY database_name, table_name, index_name`
	tableSizesSQL = `
SELECT database_name, table_name, SUM(n_rows), SUM(clustered_index_size) * @@innodb_page_size
FROM mysql.innodb_table_stats
WHERE database_name IN (%s)
GROUP BY database_name, table_name`
	tableEstimatesSQL = `
SELECT TABLE_SCHEMA, TABLE_NAME, COALESCE(TABLE_ROWS, 0), COALESCE(DATA_LENGTH, 0)
FROM information_schema.TABLES
WHERE TABLE_SCHEMA IN (%s) AND TABLE_TYPE = 'BASE TABLE'`
)

// The counters. A row whose INDEX_NAME is NULL is a table's reads with no index, and its inserts.
const (
	instrumentedSQL = `
SELECT (SELECT COUNT(*) FROM performance_schema.setup_instruments WHERE NAME = 'wait/io/table/sql/handler' AND ENABLED = 'YES')
     + (SELECT COUNT(*) FROM performance_schema.setup_consumers WHERE NAME = 'global_instrumentation' AND ENABLED = 'YES'),
       (SELECT COALESCE(SUM(VARIABLE_VALUE), 0) FROM performance_schema.global_status WHERE VARIABLE_NAME = 'Performance_schema_index_stat_lost')`
	setupObjectsSQL = `SELECT OBJECT_SCHEMA, OBJECT_NAME, ENABLED = 'YES' FROM performance_schema.setup_objects WHERE OBJECT_TYPE = 'TABLE'`
	indexUseSQL     = `
SELECT OBJECT_SCHEMA, OBJECT_NAME, COALESCE(INDEX_NAME, ''), COUNT_STAR, COUNT_READ, COUNT_WRITE, COUNT_DELETE
FROM performance_schema.table_io_waits_summary_by_index_usage
WHERE OBJECT_SCHEMA IN (%s)`
	// userstat counts the rows each index gave, and each table's in all.
	userstatIndexesSQL = `SELECT TABLE_SCHEMA, TABLE_NAME, INDEX_NAME, ROWS_READ FROM information_schema.INDEX_STATISTICS WHERE TABLE_SCHEMA IN (%s)`
	userstatTablesSQL  = `SELECT TABLE_SCHEMA, TABLE_NAME, ROWS_READ, ROWS_CHANGED FROM information_schema.TABLE_STATISTICS WHERE TABLE_SCHEMA IN (%s)`
)

// The replicas, and whether the server is one.
const (
	mysqlReplicasSQL = `
SELECT 0, (SELECT COUNT(*) FROM performance_schema.replication_connection_configuration WHERE CHANNEL_NAME NOT LIKE 'group\_replication\_%'),
       COALESCE((SELECT MIN(NULLIF(SOURCE_UUID, '')) FROM performance_schema.replication_connection_status
                 WHERE CHANNEL_NAME NOT LIKE 'group\_replication\_%'), @@server_uuid), @@server_uuid`
	// Each other member of a group or of a cluster serves reads of its own, and reads no log of this server's. An
	// arbitrator holds no data: a cluster counts it, with no address.
	groupSQL = `
SELECT COALESCE((SELECT VARIABLE_VALUE FROM performance_schema.global_variables WHERE VARIABLE_NAME = 'group_replication_group_name'), ''),
       (SELECT COUNT(*) FROM performance_schema.replication_group_members WHERE MEMBER_STATE IN ('ONLINE', 'RECOVERING')), ''`
	clusterSQL = `
SELECT COALESCE(MAX(CASE WHEN UPPER(VARIABLE_NAME) = 'WSREP_CLUSTER_STATE_UUID' THEN VARIABLE_VALUE END), ''),
       COALESCE(MAX(CASE WHEN UPPER(VARIABLE_NAME) = 'WSREP_CLUSTER_SIZE' THEN VARIABLE_VALUE END), 0),
       COALESCE(MAX(CASE WHEN UPPER(VARIABLE_NAME) = 'WSREP_INCOMING_ADDRESSES' THEN VARIABLE_VALUE END), '')
FROM %s WHERE UPPER(VARIABLE_NAME) LIKE 'WSREP%%'`
	// A backup or a change data capture reads the binary log as a replica does, and serves no query. Only a replica
	// names its program mysqld, or is MariaDB's. One whose name the server did not keep whole counts as a replica.
	mysqlReadersSQL = `
SELECT t.PROCESSLIST_ID, COALESCE(t.PROCESSLIST_USER, ''), COALESCE(t.PROCESSLIST_HOST, ''),
       COALESCE((SELECT a.ATTR_VALUE FROM performance_schema.session_connect_attrs a WHERE a.PROCESSLIST_ID = t.PROCESSLIST_ID AND a.ATTR_NAME = 'program_name'), '')
FROM performance_schema.threads t
WHERE t.PROCESSLIST_COMMAND LIKE 'Binlog Dump%'
  AND (EXISTS (SELECT 1 FROM performance_schema.session_connect_attrs a WHERE a.PROCESSLIST_ID = t.PROCESSLIST_ID
               AND (a.ATTR_NAME = 'program_name' AND a.ATTR_VALUE = 'mysqld' OR a.ATTR_NAME = '_truncated'))
    OR EXISTS (SELECT 1 FROM performance_schema.user_variables_by_thread v WHERE v.THREAD_ID = t.THREAD_ID
               AND v.VARIABLE_NAME = 'mariadb_slave_capability')
    OR NOT EXISTS (SELECT 1 FROM performance_schema.session_connect_attrs a WHERE a.PROCESSLIST_ID = CONNECTION_ID()))`
	// MariaDB counts its replicas itself. A login without PROCESS sees its own sessions alone, which name none of them.
	mariadbReadersSQL = `
SELECT ID, COALESCE(USER, ''), COALESCE(HOST, ''), '' FROM information_schema.PROCESSLIST
WHERE COMMAND LIKE 'Binlog Dump%'
  AND EXISTS (SELECT 1 FROM information_schema.USER_PRIVILEGES WHERE PRIVILEGE_TYPE = 'PROCESS'
              AND GRANTEE = CONCAT('''', LEFT(CURRENT_USER(), CHAR_LENGTH(CURRENT_USER()) - LOCATE('@', REVERSE(CURRENT_USER()))),
                                   '''@''', SUBSTRING_INDEX(CURRENT_USER(), '@', -1), ''''))`
	mariadbReplicasSQL = `
SELECT COALESCE(SUM(CASE WHEN VARIABLE_NAME = 'SLAVES_CONNECTED' THEN VARIABLE_VALUE END), 0),
       COALESCE(SUM(CASE WHEN VARIABLE_NAME = 'SLAVES_RUNNING' THEN VARIABLE_VALUE END), 0), '',
       CONCAT_WS(':', @@server_id, @@hostname, @@port)
FROM information_schema.GLOBAL_STATUS WHERE VARIABLE_NAME IN ('SLAVES_CONNECTED', 'SLAVES_RUNNING')`
)

func (d *MySQL) mariadb() bool { return d.info.Engine == dbselectv1.Engine_ENGINE_MARIADB }

// product names the server in a sentence.
func (d *MySQL) product() string {
	if d.mariadb() {
		return "MariaDB"
	}
	return "MySQL"
}

// briefly runs one read of the report's: a second's wait for a lock at most, and ten for the statement. The names a
// SHOW CREATE TABLE writes are quoted in backticks whatever the server's own settings.
func (d *MySQL) briefly(ctx context.Context, read func(context.Context, *sql.Conn) error) error {
	limit := "SET SESSION max_execution_time = 10000"
	if d.mariadb() {
		limit = "SET SESSION max_statement_time = 10"
	}
	return sqldb.Briefly(ctx, d.db, []string{"SET SESSION lock_wait_timeout = 1, sql_quote_show_create = 1, sql_mode = '', time_zone = '+00:00'", limit}, read)
}

// in is a list of placeholders for the schemas, and the schemas as its arguments.
func in(query string, schemas []string) (string, []any) {
	args := make([]any, len(schemas))
	for i, s := range schemas {
		args[i] = s
	}
	return strings.Replace(query, "IN (%s)", "IN ("+strings.TrimSuffix(strings.Repeat("?, ", len(schemas)), ", ")+")", 1), args
}

func (d *MySQL) eachOf(ctx context.Context, query string, schemas []string, fn func(*sql.Rows) error) error {
	query, args := in(query, schemas)
	return d.briefly(ctx, func(ctx context.Context, conn *sql.Conn) error { return sqldb.Each(ctx, conn, query, args, fn) })
}

func (d *MySQL) IndexFacts(ctx context.Context, schemas []string, step func(dbselectv1.IndexReportStep)) (*engine.IndexFacts, error) {
	f := &engine.IndexFacts{Tables: map[engine.TableName]*engine.TableFact{}, UseKept: true}
	if len(schemas) == 0 {
		return f, nil
	}
	step(dbselectv1.IndexReportStep_INDEX_REPORT_STEP_INDEXES)
	var kept, uptime int64
	err := d.briefly(ctx, func(ctx context.Context, conn *sql.Conn) error {
		status := "performance_schema.global_status"
		if d.mariadb() {
			status = "information_schema.GLOBAL_STATUS"
		}
		var now string
		err := conn.QueryRowContext(ctx, "SELECT CAST(UTC_TIMESTAMP(6) AS CHAR), @@global.performance_schema").Scan(&now, &kept)
		if err != nil {
			return err
		}
		if f.ReadTime, err = time.Parse(time.DateTime, now); err != nil {
			return err
		}
		if err := conn.QueryRowContext(ctx, addressSQL).Scan(&f.Instance); err != nil {
			return err
		}
		// MySQL lets every login read this table of the performance schema.
		return conn.QueryRowContext(ctx, "SELECT VARIABLE_VALUE FROM "+status+" WHERE VARIABLE_NAME = 'UPTIME'").Scan(&uptime)
	})
	if err != nil {
		return nil, fmt.Errorf("failed to read the server's state: %w", err)
	}
	if err := d.reportCatalog(ctx, schemas, f); err != nil {
		return nil, err
	}
	d.sizes(ctx, schemas, f)

	step(dbselectv1.IndexReportStep_INDEX_REPORT_STEP_INDEX_USE)
	f.UseSince = f.ReadTime.Add(-time.Duration(uptime) * time.Second)
	switch {
	case kept == 1:
		err = d.indexUse(ctx, schemas, f)
	case d.mariadb():
		err = d.userstat(ctx, schemas, f)
	default:
		f.Gap(d.schemaOff(dbselectv1.IndexReportStep_INDEX_REPORT_STEP_INDEX_USE))
	}
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		f.Gap(d.refused(ctx, dbselectv1.IndexReportStep_INDEX_REPORT_STEP_INDEX_USE, err))
	}
	return f, ctx.Err()
}

func (d *MySQL) reportCatalog(ctx context.Context, schemas []string, f *engine.IndexFacts) error {
	engines := map[engine.TableName]string{}
	err := d.eachOf(ctx, reportTablesSQL, schemas, func(rows *sql.Rows) error {
		var t engine.TableFact
		var storage string
		if err := rows.Scan(&t.Schema, &t.Name, &storage); err != nil {
			return err
		}
		name := engine.TableName{Schema: t.Schema, Name: t.Name}
		f.Tables[name], engines[name] = &t, storage
		return nil
	})
	if err != nil {
		return fmt.Errorf("failed to read the tables: %w", err)
	}
	expression, hidden := "COALESCE(s.EXPRESSION, '')", "s.IS_VISIBLE = 'NO'"
	if d.mariadb() {
		expression, hidden = "''", "s.IGNORED = 'YES'"
	}
	query := strings.Replace(strings.Replace(reportIndexesSQL, "%s", expression, 1), "%s", hidden, 1)
	byTable := map[engine.TableName][]*engine.IndexFact{}
	err = d.eachOf(ctx, query, schemas, func(rows *sql.Rows) error {
		var x engine.IndexFact
		var part engine.IndexPart
		var descending bool
		if err := rows.Scan(&x.Schema, &x.Table, &x.Name, &x.Unique, &x.Method, &part.Column, &part.Expression, &part.Prefix, &descending, &x.Hidden); err != nil {
			return err
		}
		if descending {
			part.Order = "DESC"
		}
		if part.Expression != "" {
			part.Column = ""
		}
		name := engine.TableName{Schema: x.Schema, Name: x.Table}
		if _, ok := f.Tables[name]; !ok {
			return nil
		}
		if last := len(f.Indexes) - 1; last >= 0 && f.Indexes[last].Name == x.Name && f.Indexes[last].Table == x.Table && f.Indexes[last].Schema == x.Schema {
			f.Indexes[last].Keys = append(f.Indexes[last].Keys, part)
			return nil
		}
		switch x.Method {
		case "BTREE":
			x.Shape = engine.IndexOrdered
		case "HASH":
			x.Shape = engine.IndexHash
		}
		if x.Name == "PRIMARY" {
			x.Owner, x.Whole = "the primary key", strings.EqualFold(engines[name], "InnoDB")
		}
		x.Keys = []engine.IndexPart{part}
		f.Indexes = append(f.Indexes, &x)
		byTable[name] = append(byTable[name], &x)
		return nil
	})
	if err != nil {
		return fmt.Errorf("failed to read the indexes: %w", err)
	}
	var referenced []engine.KeyFact
	err = d.briefly(ctx, func(ctx context.Context, conn *sql.Conn) error {
		query, args := in(reportKeysSQL, schemas)
		if f.Keys, err = sqldb.ReportKeys(ctx, conn, query, args...); err != nil {
			return err
		}
		query, args = in(referencedKeysSQL, schemas)
		referenced, err = sqldb.ReportKeys(ctx, conn, query, args...)
		return err
	})
	if err != nil {
		return fmt.Errorf("failed to read the foreign keys: %w", err)
	}
	for _, k := range referenced {
		if x := referencedIndex(byTable[engine.TableName{Schema: k.Schema, Name: k.Table}], k.Columns); x != nil && x.Owner == "" {
			x.Owner = "the foreign key " + k.Name + ", which references its columns"
		}
	}
	return nil
}

// referencedIndex is the index to keep for a foreign key that references the columns: the primary key's, a unique one,
// or else the shortest: 8.4 does not take a longer one in its place.
func referencedIndex(indexes []*engine.IndexFact, columns []string) *engine.IndexFact {
	var best *engine.IndexFact
	rank := func(x *engine.IndexFact) int {
		switch {
		case x.Owner != "":
			return 3
		case x.Unique:
			return 2
		}
		return 1
	}
	for _, x := range indexes {
		if x.Shape != engine.IndexOrdered || len(x.Keys) < len(columns) {
			continue
		}
		begins := true
		for i, c := range columns {
			begins = begins && strings.EqualFold(x.Keys[i].Column, c) && x.Keys[i].Prefix == 0
		}
		if begins && (best == nil || rank(x) > rank(best) || rank(x) == rank(best) && len(x.Keys) < len(best.Keys)) {
			best = x
		}
	}
	return best
}

// sizes fills in what the server says of a table's and an index's size. A size is context, not a finding: what cannot
// be read is left out.
func (d *MySQL) sizes(ctx context.Context, schemas []string, f *engine.IndexFacts) {
	bytes := map[[3]string]uint64{}
	_ = d.eachOf(ctx, indexSizesSQL, schemas, func(rows *sql.Rows) error {
		var name [3]string
		var size uint64
		if err := rows.Scan(&name[0], &name[1], &name[2], &size); err != nil {
			return err
		}
		// A partition's rows are its own, named as t#P#p0, or t#p#p0.
		name[1], _, _ = strings.Cut(strings.Replace(name[1], "#p#", "#P#", 1), "#P#")
		bytes[name] += size
		return nil
	})
	for _, x := range f.Indexes {
		if size, ok := bytes[[3]string{x.Schema, x.Table, x.Name}]; ok {
			x.Bytes = &size
		}
	}
	table := func(rows *sql.Rows) error {
		var name engine.TableName
		var count, size uint64
		if err := rows.Scan(&name.Schema, &name.Name, &count, &size); err != nil {
			return err
		}
		name.Name, _, _ = strings.Cut(strings.Replace(name.Name, "#p#", "#P#", 1), "#P#")
		if t, ok := f.Tables[name]; ok {
			if t.Rows != nil {
				count, size = count+*t.Rows, size+*t.Bytes
			}
			t.Rows, t.Bytes = &count, &size
		}
		return nil
	}
	_ = d.eachOf(ctx, tableSizesSQL, schemas, table)
	// InnoDB keeps none of another storage engine's tables, nor of one told to keep no statistics.
	left := map[engine.TableName]bool{}
	for name, t := range f.Tables {
		if t.Rows == nil {
			left[name] = true
		}
	}
	if len(left) > 0 {
		_ = d.eachOf(ctx, tableEstimatesSQL, schemas, func(rows *sql.Rows) error {
			var name engine.TableName
			var count, size uint64
			if err := rows.Scan(&name.Schema, &name.Name, &count, &size); err != nil {
				return err
			}
			if left[name] {
				f.Tables[name].Rows, f.Tables[name].Bytes = &count, &size
			}
			return nil
		})
	}
}

// indexUse reads the performance schema's counters.
func (d *MySQL) indexUse(ctx context.Context, schemas []string, f *engine.IndexFacts) error {
	instrumented, lost := 0, 0
	objects := map[engine.TableName]bool{}
	type count struct{ uses, reads, writes, deletes uint64 }
	uses := map[[3]string]uint64{}
	tables := map[engine.TableName]count{}
	step := dbselectv1.IndexReportStep_INDEX_REPORT_STEP_INDEX_USE
	query, args := in(indexUseSQL, schemas)
	err := d.briefly(ctx, func(ctx context.Context, conn *sql.Conn) error {
		if err := sameServer(ctx, conn, f.Instance); err != nil {
			return err
		}
		status := instrumentedSQL
		if d.mariadb() {
			status = strings.Replace(status, "performance_schema.global_status", "information_schema.GLOBAL_STATUS", 1)
		}
		if err := conn.QueryRowContext(ctx, status).Scan(&instrumented, &lost); err != nil {
			return err
		}
		if err := sqldb.Each(ctx, conn, setupObjectsSQL, nil, func(rows *sql.Rows) error {
			var name engine.TableName
			var on bool
			if err := rows.Scan(&name.Schema, &name.Name, &on); err != nil {
				return err
			}
			objects[name] = on
			return nil
		}); err != nil {
			return err
		}
		return sqldb.Each(ctx, conn, query, args, func(rows *sql.Rows) error {
			var name [3]string
			var c count
			if err := rows.Scan(&name[0], &name[1], &name[2], &c.uses, &c.reads, &c.writes, &c.deletes); err != nil {
				return err
			}
			uses[name] = c.uses
			t := engine.TableName{Schema: name[0], Name: name[1]}
			sum := tables[t]
			tables[t] = count{reads: sum.reads + c.reads, writes: sum.writes + c.writes, deletes: sum.deletes + c.deletes}
			return nil
		})
	})
	if err != nil {
		return err
	}
	if instrumented < 2 {
		f.Gap(dbselectv1.ReportGap_builder{
			Step:    step.Enum(),
			Message: new("The performance schema's instrument of table reads is off, so the server counts no index's use."),
			Remedy: new("UPDATE performance_schema.setup_instruments SET ENABLED = 'YES' WHERE NAME = 'wait/io/table/sql/handler';\n" +
				"UPDATE performance_schema.setup_consumers SET ENABLED = 'YES' WHERE NAME = 'global_instrumentation';"),
			Setting: new(true),
			Cost:    new("Lasts until the server restarts. The counters begin then, and the server does not say when that was."),
		}.Build())
		return nil
	}
	f.UseRead = true
	counted := func(t engine.TableName) bool {
		for _, name := range []engine.TableName{t, {Schema: t.Schema, Name: "%"}, {Schema: "%", Name: "%"}} {
			if on, ok := objects[name]; ok {
				return on
			}
		}
		return false
	}
	for name, t := range f.Tables {
		// A table with no row has not been opened since the server started, where the server had room for every row.
		if c, ok := tables[name]; counted(name) && (ok || lost == 0) {
			t.Reads, t.Deletes, t.Writes = new(c.reads), new(c.deletes), new(c.writes)
		}
	}
	for _, x := range f.Indexes {
		name := engine.TableName{Schema: x.Schema, Name: x.Table}
		n, ok := uses[[3]string{x.Schema, x.Table, x.Name}]
		if counted(name) && (ok || lost == 0) {
			x.Uses, x.Writes = new(n), new(tables[name].writes)
		}
	}
	d.beside(ctx, f)
	return nil
}

// userstat reads MariaDB's own counters, which it keeps where its performance schema is off.
func (d *MySQL) userstat(ctx context.Context, schemas []string, f *engine.IndexFacts) error {
	var on bool
	var origin string
	err := d.briefly(ctx, func(ctx context.Context, conn *sql.Conn) error {
		return conn.QueryRowContext(ctx, "SELECT GLOBAL_VALUE = 'ON', GLOBAL_VALUE_ORIGIN FROM information_schema.SYSTEM_VARIABLES WHERE VARIABLE_NAME = 'USERSTAT'").Scan(&on, &origin)
	})
	if err != nil {
		return err
	}
	if !on {
		f.Gap(dbselectv1.ReportGap_builder{
			Step:    dbselectv1.IndexReportStep_INDEX_REPORT_STEP_INDEX_USE.Enum(),
			Message: new("performance_schema and userstat are both off, so the server counts no index's use."),
			Remedy:  new("SET GLOBAL userstat = 1;"),
			Setting: new(true),
			Cost:    new("Lasts until the server restarts, and MariaDB does not say when it was turned on. Put userstat = 1 in the server's configuration and restart it, and the counters have a date."),
		}.Build())
		return nil
	}
	uses := map[[3]string]uint64{}
	if err := d.eachOf(ctx, userstatIndexesSQL, schemas, func(rows *sql.Rows) error {
		var name [3]string
		var n uint64
		if err := rows.Scan(&name[0], &name[1], &name[2], &n); err != nil {
			return err
		}
		uses[name] = n
		return nil
	}); err != nil {
		return err
	}
	type count struct{ reads, writes uint64 }
	tables := map[engine.TableName]count{}
	if err := d.eachOf(ctx, userstatTablesSQL, schemas, func(rows *sql.Rows) error {
		var name engine.TableName
		var c count
		if err := rows.Scan(&name.Schema, &name.Name, &c.reads, &c.writes); err != nil {
			return err
		}
		tables[name] = c
		return nil
	}); err != nil {
		return err
	}
	f.UseRead = true
	if origin == "SQL" {
		f.UseHeld = "userstat was turned on while the server ran, and MariaDB does not say when."
	}
	for name, t := range f.Tables {
		t.Reads, t.Writes = new(tables[name].reads), new(tables[name].writes)
	}
	for _, x := range f.Indexes {
		x.Uses, x.Writes = new(uses[[3]string{x.Schema, x.Table, x.Name}]), new(tables[engine.TableName{Schema: x.Schema, Name: x.Table}].writes)
	}
	d.beside(ctx, f)
	return nil
}

func (d *MySQL) replicas(ctx context.Context, f *engine.IndexFacts) error {
	query, readers := mysqlReplicasSQL, mysqlReadersSQL
	if d.mariadb() {
		query, readers = mariadbReplicasSQL, mariadbReadersSQL
	}
	return d.briefly(ctx, func(ctx context.Context, conn *sql.Conn) error {
		if err := sameServer(ctx, conn, f.Instance); err != nil {
			return err
		}
		var follows int
		if err := conn.QueryRowContext(ctx, query).Scan(&f.Replicas, &follows, &f.Server, &f.Instance); err != nil {
			return err
		}
		f.Standby = follows > 0
		if err := d.group(ctx, conn, f); err != nil {
			return err
		}
		if err := sqldb.Each(ctx, conn, readers, nil, func(rows *sql.Rows) error {
			var id uint64
			var user, host, program string
			if err := rows.Scan(&id, &user, &host, &program); err != nil {
				return err
			}
			f.LogReaders = append(f.LogReaders, engine.LogReader{Name: readerName(id, user, host, program), Replica: true})
			return nil
		}); err != nil {
			return err
		}
		if !d.mariadb() {
			f.Replicas = len(f.LogReaders)
		}
		f.LogReaders = ofReplicas(f.LogReaders, f.Replicas)
		return d.aurora(ctx, conn, f)
	})
}

// ofReplicas are the readers where each is one of the replicas the server counts. Where others read the log too, which of
// them the replicas are is not known, and the customer's word on one could let go of another.
func ofReplicas(readers []engine.LogReader, replicas int) []engine.LogReader {
	if len(readers) != replicas {
		return nil
	}
	return readers
}

// group reads the cluster or the replication group the server is a member of.
func (d *MySQL) group(ctx context.Context, conn *sql.Conn, f *engine.IndexFacts) error {
	queries := []string{groupSQL, fmt.Sprintf(clusterSQL, "performance_schema.global_status")}
	if d.mariadb() {
		queries = []string{fmt.Sprintf(clusterSQL, "information_schema.GLOBAL_STATUS")}
	}
	for _, query := range queries {
		var name, addresses string
		var members int
		if err := conn.QueryRowContext(ctx, query).Scan(&name, &members, &addresses); err != nil {
			return err
		}
		if name != "" && members > 0 {
			f.Group, f.Peers = name, others(members, addresses)
		}
	}
	return nil
}

// others is how many other members serve reads, of a cluster's members and the addresses they take clients at.
func others(members int, addresses string) int {
	n := members - 1
	if list := strings.Split(addresses, ","); len(list) == members {
		for _, a := range list {
			if strings.TrimSpace(a) == "" {
				n--
			}
		}
	}
	return max(0, n)
}

// readerName is a session as the customer knows it: its login, its host without the port, and its program, with the
// session's number, since a replica attached later may share all the rest.
func readerName(id uint64, user, host, program string) string {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	name := user + "@" + host
	if program != "" {
		name += " (" + program + ")"
	}
	return fmt.Sprintf("%s, session %d", name, id)
}

// schemaOff is a server whose performance schema is off.
func (d *MySQL) schemaOff(step dbselectv1.IndexReportStep) *dbselectv1.ReportGap {
	return dbselectv1.ReportGap_builder{
		Step:    step.Enum(),
		Message: new("performance_schema is off, so the server keeps no statistics of its statements."),
		Remedy:  new("-- In the server's configuration, under [mysqld]:\nperformance_schema = ON"),
		Setting: new(true),
		Cost:    new("Takes a restart of the server, and memory while it runs."),
	}.Build()
}

// refused is a part a statement could not read: where the login may not, with the grant it needs.
func (d *MySQL) refused(ctx context.Context, step dbselectv1.IndexReportStep, err error) *dbselectv1.ReportGap {
	gap := engine.UnreadPart(d, step, err)
	var denied *mysql.MySQLError
	// 1044 and 1142: access denied to a database, and to a table.
	if !errors.As(err, &denied) || !slices.Contains([]uint16{1044, 1142}, denied.Number) {
		return gap
	}
	gap.SetMessage("This login may not read performance_schema.")
	var account string
	if d.db.QueryRowContext(ctx, "SELECT CURRENT_USER()").Scan(&account) == nil {
		at := strings.LastIndex(account, "@")
		gap.SetRemedy("GRANT SELECT ON performance_schema.* TO " + literal(account[:at]) + "@" + literal(account[at+1:]) + ";")
	}
	return gap
}

// DefineIndexes takes each index's line of its table's SHOW CREATE TABLE, the server's own words for all it is.
func (d *MySQL) DefineIndexes(ctx context.Context, indexes []*engine.IndexFact) error {
	byTable := map[string][]*engine.IndexFact{}
	for _, x := range indexes {
		rel := quote(x.Schema, x.Table)
		byTable[rel] = append(byTable[rel], x)
	}
	for rel, indexes := range byTable {
		var name, definition string
		err := d.briefly(ctx, func(ctx context.Context, conn *sql.Conn) error {
			return conn.QueryRowContext(ctx, "SHOW CREATE TABLE "+rel).Scan(&name, &definition)
		})
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			// Its table is locked or gone: a finding with no definition has no DROP.
			continue
		}
		for _, x := range indexes {
			if line := keyLine(definition, x.Name); line != "" {
				x.Definition = "ALTER TABLE " + rel + " ADD " + line + ";"
			}
		}
	}
	return nil
}

// keyLine is an index's line of a SHOW CREATE TABLE, which writes one a line, its name in backticks.
func keyLine(definition, name string) string {
	for line := range strings.Lines(definition) {
		line = strings.TrimSuffix(strings.TrimSpace(line), ",")
		kind, _, ok := strings.Cut(line, "`")
		if name == "PRIMARY" && strings.HasPrefix(line, "PRIMARY KEY ") {
			return line
		}
		if ok && (kind == "KEY " || strings.HasSuffix(kind, " KEY ")) && strings.HasPrefix(line[len(kind):], quote(name)+" ") {
			return line
		}
	}
	return ""
}

func (d *MySQL) IndexSpelling() engine.IndexSpelling {
	hide, show := "INVISIBLE", "VISIBLE"
	if d.mariadb() {
		hide, show = "IGNORED", "NOT IGNORED"
	}
	return engine.IndexSpelling{
		Forms:       []dbselectv1.IndexStatementForm{engine.PlainForm, engine.HideForm},
		NameLimit:   64,
		KeyLimit:    keyLimit,
		NoMadeDate:  d.product() + " keeps no date an index was made, and a change of the table may clear its counters: either looks the same as an index nobody reads.",
		NoClearDate: d.product() + " does not say when its counters were last cleared, or their instrument turned on: they may be younger than the server, and then miss reads from before.",
		Create: func(x engine.NewIndex) []*dbselectv1.IndexStatement {
			rel := quote(x.Schema, x.Table)
			return []*dbselectv1.IndexStatement{engine.CreatesIndex(engine.PlainForm,
				"CREATE INDEX "+quote(x.Name)+" ON "+rel+" ("+x.Key(dialect)+");", "DROP INDEX "+quote(x.Name)+" ON "+rel+";")}
		},
		Show: func(x *engine.IndexFact) string {
			return "ALTER TABLE " + quote(x.Schema, x.Table) + " ALTER INDEX " + quote(x.Name) + " " + show + ";"
		},
		Drop: func(x *engine.IndexFact) []*dbselectv1.IndexStatement {
			rel := quote(x.Schema, x.Table)
			out := []*dbselectv1.IndexStatement{engine.DropsIndex(engine.PlainForm, "DROP INDEX "+quote(x.Name)+" ON "+rel+";", x.Definition)}
			if x.Hidden {
				return out
			}
			change := "ALTER TABLE " + rel + " ALTER INDEX " + quote(x.Name) + " "
			return append(out, engine.ChangesIndex(engine.HideForm, change+hide+";", change+show+";"))
		},
	}
}

// Statement counters, which both servers keep alike but for MySQL's sample.
const (
	digestsOnSQL = `SELECT COUNT(*) FROM performance_schema.setup_consumers WHERE NAME IN ('global_instrumentation', 'statements_digest') AND ENABLED = 'YES'`
	digestsSQL   = `
SELECT COALESCE(DIGEST, ''), COALESCE(SCHEMA_NAME, ''), COUNT_STAR, SUM_ROWS_SENT + SUM_ROWS_AFFECTED, SUM_TIMER_WAIT / 1e9, MAX_TIMER_WAIT / 1e9,
       CAST(FIRST_SEEN AS CHAR), CAST(LAST_SEEN AS CHAR)
FROM performance_schema.events_statements_summary_by_digest
WHERE COALESCE(SCHEMA_NAME, '') NOT IN ('mysql', 'sys', 'information_schema', 'performance_schema')`
	digestTextsSQL = `
SELECT DIGEST, COALESCE(SCHEMA_NAME, ''), COALESCE(DIGEST_TEXT, ''), %s
FROM performance_schema.events_statements_summary_by_digest
WHERE DIGEST IN (%s)`
)

func (d *MySQL) QueryCounters(ctx context.Context, _ bool) (*engine.QueryCounters, error) {
	step := dbselectv1.IndexReportStep_INDEX_REPORT_STEP_QUERIES
	out := &engine.QueryCounters{Source: "performance_schema", WholeServer: true}
	err := d.briefly(ctx, func(ctx context.Context, conn *sql.Conn) error {
		var now string
		var kept, on int
		if err := conn.QueryRowContext(ctx, "SELECT CAST(UTC_TIMESTAMP(6) AS CHAR), @@global.performance_schema").Scan(&now, &kept); err != nil {
			return err
		}
		read, err := time.Parse(time.DateTime, now)
		if err != nil {
			return err
		}
		out.ReadTime = read
		if kept == 0 {
			out.Gaps = append(out.Gaps, d.schemaOff(step))
			return nil
		}
		if err := conn.QueryRowContext(ctx, digestsOnSQL).Scan(&on); err != nil {
			return err
		}
		if on < 2 {
			out.Gaps = append(out.Gaps, dbselectv1.ReportGap_builder{
				Step:    step.Enum(),
				Message: new("The performance schema's statement digests are off, so the server keeps no statistics of its statements."),
				Remedy:  new("UPDATE performance_schema.setup_consumers SET ENABLED = 'YES' WHERE NAME IN ('global_instrumentation', 'statements_digest');"),
				Setting: new(true),
				Cost:    new("Lasts until the server restarts."),
			}.Build())
			return nil
		}
		return sqldb.Each(ctx, conn, digestsSQL, nil, func(rows *sql.Rows) error {
			var q engine.QueryCounter
			var longest float64
			var first, last string
			if err := rows.Scan(&q.ID, &q.Database, &q.Calls, &q.Rows, &q.Total, &longest, &first, &last); err != nil {
				return err
			}
			// A server with no more room counts the rest under no digest.
			if q.ID == "" {
				out.Unlisted += q.Calls
				return nil
			}
			q.Key, q.Max = q.ID+"/"+q.Database, &longest
			q.LastRun, _ = time.Parse(time.DateTime, last)
			if seen, err := time.Parse(time.DateTime, first); err == nil && (out.Since.IsZero() || seen.Before(out.Since)) {
				out.Since = seen
			}
			out.Queries = append(out.Queries, &q)
			return nil
		})
	})
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		out.Gaps = append(out.Gaps, d.refused(ctx, step, err))
	}
	return out, nil
}

func (d *MySQL) QueryTexts(ctx context.Context, _ bool, queries []*engine.QueryCounter) error {
	if len(queries) == 0 {
		return nil
	}
	byKey := make(map[string]*engine.QueryCounter, len(queries))
	ids := make([]string, len(queries))
	for i, q := range queries {
		byKey[q.Key], ids[i] = q, q.ID
	}
	sample := "COALESCE(QUERY_SAMPLE_TEXT, '')"
	if d.mariadb() {
		sample = "''"
	}
	return d.eachOf(ctx, strings.Replace(digestTextsSQL, "%s", sample, 1), ids, func(rows *sql.Rows) error {
		var id, schema, text, sample string
		if err := rows.Scan(&id, &schema, &text, &sample); err != nil {
			return err
		}
		// The report's own reads of the counters are no one's slow query.
		if q, ok := byKey[id+"/"+schema]; ok && !strings.Contains(text, "`performance_schema`") {
			q.Text, q.Sample = text, sample
		}
		return nil
	})
}
