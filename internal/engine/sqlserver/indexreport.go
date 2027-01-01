package sqlserver

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	mssql "github.com/microsoft/go-mssqldb"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

var (
	_ engine.IndexReporter = (*DB)(nil)
	_ engine.QueryLister   = (*DB)(nil)
)

// The catalog of a schema's tables. No name is looked up by a function, such as OBJECT_NAME, which waits for a lock on
// what it names whatever the isolation.
const (
	reportTablesSQL = `
SELECT s.name, t.name
FROM sys.tables t
JOIN sys.schemas s ON s.schema_id = t.schema_id
WHERE s.name IN (%s) AND t.is_ms_shipped = 0`

	// The rows of each table: as the server counts them, which waits for no lock and needs VIEW DATABASE STATE, or as
	// the catalog does, which any login may read and one table's schema change holds up.
	countedRowsSQL = `
SELECT s.name, t.name, SUM(p.row_count)
FROM sys.dm_db_partition_stats p
JOIN sys.tables t ON t.object_id = p.object_id
JOIN sys.schemas s ON s.schema_id = t.schema_id
WHERE s.name IN (%s) AND p.index_id IN (0, 1)
GROUP BY s.name, t.name`
	catalogRowsSQL = `
SELECT s.name, t.name, SUM(p.rows)
FROM sys.partitions p
JOIN sys.tables t ON t.object_id = p.object_id
JOIN sys.schemas s ON s.schema_id = t.schema_id
WHERE s.name IN (%s) AND p.index_id IN (0, 1)
GROUP BY s.name, t.name`

	// reportIndexesSQL is each index with a row per column. A column with neither a place in the key nor a word that it
	// is included is the partitioning column, which the server adds itself.
	reportIndexesSQL = `
SELECT s.name, t.name, i.name, CAST(i.object_id AS BIGINT) * 65536 + i.index_id, i.type, i.type_desc, i.is_unique, i.is_primary_key,
       i.is_unique_constraint, i.is_disabled, i.ignore_dup_key, i.has_filter,
       COALESCE((SELECT MIN(fk.name) FROM sys.foreign_keys fk WHERE fk.referenced_object_id = i.object_id AND fk.key_index_id = i.index_id), ''),
       c.name, ic.is_descending_key, ic.is_included_column
FROM sys.indexes i
JOIN sys.tables t ON t.object_id = i.object_id
JOIN sys.schemas s ON s.schema_id = t.schema_id
JOIN sys.index_columns ic ON ic.object_id = i.object_id AND ic.index_id = i.index_id
JOIN sys.columns c ON c.object_id = ic.object_id AND c.column_id = ic.column_id
WHERE s.name IN (%s) AND t.is_ms_shipped = 0 AND i.type > 0 AND i.is_hypothetical = 0
  AND (ic.key_ordinal > 0 OR ic.is_included_column = 1 OR i.type NOT IN (1, 2, 7))
ORDER BY s.name, t.name, i.name, ic.is_included_column, ic.key_ordinal, ic.index_column_id`

	// reportFiltersSQL is what a filtered index holds. The server writes a filter out under a lock on its table, which
	// the rest of the catalog is read without.
	reportFiltersSQL = `
SELECT CAST(i.object_id AS BIGINT) * 65536 + i.index_id, i.filter_definition
FROM sys.indexes i
WHERE i.has_filter = 1 AND i.object_id IN (%s)`

	// reportKeysSQL has no name for a parent the login may not see.
	reportKeysSQL = `
SELECT s.name, t.name, fk.name, c.name, rs.name, rt.name
FROM sys.foreign_keys fk
JOIN sys.foreign_key_columns fkc ON fkc.constraint_object_id = fk.object_id
JOIN sys.tables t ON t.object_id = fk.parent_object_id
JOIN sys.schemas s ON s.schema_id = t.schema_id
JOIN sys.columns c ON c.object_id = fkc.parent_object_id AND c.column_id = fkc.parent_column_id
LEFT JOIN sys.tables rt ON rt.object_id = fk.referenced_object_id
LEFT JOIN sys.schemas rs ON rs.schema_id = rt.schema_id
WHERE s.name IN (%s)
ORDER BY s.name, t.name, fk.name, fkc.constraint_column_id`

	reportSizesSQL = `
SELECT s.name, t.name, COALESCE(i.name, ''), i.type, SUM(a.total_pages) * 8192
FROM sys.indexes i
JOIN sys.tables t ON t.object_id = i.object_id
JOIN sys.schemas s ON s.schema_id = t.schema_id
JOIN sys.partitions p ON p.object_id = i.object_id AND p.index_id = i.index_id
JOIN sys.allocation_units a ON a.container_id = CASE WHEN a.type IN (1, 3) THEN p.hobt_id ELSE p.partition_id END
WHERE s.name IN (%s)
GROUP BY s.name, t.name, i.name, i.type`
)

// utc is a server's local time as UTC.
func utc(column string) string {
	return "DATEADD(MINUTE, DATEDIFF(MINUTE, SYSDATETIME(), SYSUTCDATETIME()), " + column + ")"
}

// The counters, each of which needs VIEW SERVER PERFORMANCE STATE, VIEW SERVER STATE before 2022. They are the
// server's memory of its indexes, lost as it starts and as the database is closed.
var (
	sinceSQL = `
SELECT ` + utc("(SELECT sqlserver_start_time FROM sys.dm_os_sys_info)") + `, ` + utc("d.create_date") + `, d.is_auto_close_on
FROM sys.databases d WHERE d.database_id = DB_ID()`

	indexUseSQL = `
SELECT s.name, t.name, COALESCE(i.name, ''), u.user_seeks + u.user_scans + u.user_lookups, u.user_updates,
       ` + utc("(SELECT MAX(x.at) FROM (VALUES (u.last_user_seek), (u.last_user_scan), (u.last_user_lookup)) x (at))") + `
FROM sys.dm_db_index_usage_stats u
JOIN sys.indexes i ON i.object_id = u.object_id AND i.index_id = u.index_id
JOIN sys.tables t ON t.object_id = i.object_id
JOIN sys.schemas s ON s.schema_id = t.schema_id
WHERE u.database_id = DB_ID() AND s.name IN (%s)`
)

const (
	missingSQL = `
SELECT s.name, t.name, CAST(d.index_handle AS BIGINT), c.column_name, c.column_usage,
       g.user_seeks + g.user_scans, g.avg_total_user_cost, g.avg_user_impact
FROM sys.dm_db_missing_index_details d
JOIN sys.dm_db_missing_index_groups j ON j.index_handle = d.index_handle
JOIN sys.dm_db_missing_index_group_stats g ON g.group_handle = j.index_group_handle
JOIN sys.tables t ON t.object_id = d.object_id
JOIN sys.schemas s ON s.schema_id = t.schema_id
CROSS APPLY sys.dm_db_missing_index_columns(d.index_handle) c
WHERE d.database_id = DB_ID() AND s.name IN (%s)
ORDER BY s.name, t.name, d.index_handle, c.column_id`

	// replicasSQL is the other replicas of the database's availability group that take connections as secondaries, whose
	// reads this server does not count.
	replicasSQL = `
SELECT COUNT(CASE WHEN r.replica_server_name <> @@SERVERNAME AND r.secondary_role_allow_connections > 0 THEN 1 END),
       COALESCE(MAX(CAST(sys.fn_hadr_is_primary_replica(d.name) AS INT)), 1),
       COALESCE(MAX(CONVERT(VARCHAR(36), d.group_database_id)), ''), COALESCE(@@SERVERNAME, '')
FROM sys.databases d
LEFT JOIN sys.availability_databases_cluster c ON c.group_database_id = d.group_database_id
LEFT JOIN sys.availability_replicas r ON r.group_id = c.group_id
WHERE d.database_id = DB_ID()`
)

// clustered and nonclustered are the types of a rowstore's indexes, B-trees both, and hash a memory-optimized table's.
const (
	clustered    = 1
	nonclustered = 2
	hash         = 7
)

// in fills a query's %s with a parameter for each value.
func in(query string, values []string) (string, []any) {
	args := make([]any, len(values))
	names := make([]string, len(values))
	for i, v := range values {
		args[i], names[i] = v, fmt.Sprintf("@p%d", i+1)
	}
	return strings.Replace(query, "%s", strings.Join(names, ", "), 1), args
}

// briefly runs one read of the report's: no shared lock taken, and a second's wait at most for one it must have.
func (d *DB) briefly(ctx context.Context, read func(context.Context, *sql.Conn) error) error {
	return sqldb.Briefly(ctx, d.db, []string{"SET TRANSACTION ISOLATION LEVEL READ UNCOMMITTED; SET LOCK_TIMEOUT 1000; SET DEADLOCK_PRIORITY LOW"}, read)
}

func (d *DB) eachBriefly(ctx context.Context, query string, values []string, fn func(*sql.Rows) error) error {
	query, args := in(query, values)
	return d.briefly(ctx, func(ctx context.Context, conn *sql.Conn) error { return sqldb.Each(ctx, conn, query, args, fn) })
}

func (d *DB) IndexFacts(ctx context.Context, schemas []string, step func(dbselectv1.IndexReportStep)) (*engine.IndexFacts, error) {
	f := &engine.IndexFacts{Tables: map[engine.TableName]*engine.TableFact{}, UseKept: true, Suggests: true}
	if len(schemas) == 0 {
		return f, nil
	}
	step(dbselectv1.IndexReportStep_INDEX_REPORT_STEP_INDEXES)
	if err := d.reportCatalog(ctx, schemas, f); err != nil {
		return nil, err
	}

	step(dbselectv1.IndexReportStep_INDEX_REPORT_STEP_INDEX_USE)
	if err := d.indexUse(ctx, schemas, f); err != nil {
		f.UseRead = false
		f.Gap(d.refused(ctx, dbselectv1.IndexReportStep_INDEX_REPORT_STEP_INDEX_USE, err))
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	step(dbselectv1.IndexReportStep_INDEX_REPORT_STEP_MISSING_INDEXES)
	last := int64(0)
	err := d.eachBriefly(ctx, missingSQL, schemas, func(rows *sql.Rows) error {
		var m engine.MissingIndex
		var id int64
		var column, usage string
		if err := rows.Scan(&m.Schema, &m.Table, &id, &column, &usage, &m.Seeks, &m.Cost, &m.Impact); err != nil {
			return err
		}
		if id != last {
			f.Missing, last = append(f.Missing, m), id
		}
		at := &f.Missing[len(f.Missing)-1]
		switch usage {
		case "EQUALITY":
			at.Equality = append(at.Equality, column)
		case "INEQUALITY":
			at.Inequality = append(at.Inequality, column)
		default:
			at.Include = append(at.Include, column)
		}
		return nil
	})
	if err != nil {
		f.Missing = nil
		f.Gap(d.refused(ctx, dbselectv1.IndexReportStep_INDEX_REPORT_STEP_MISSING_INDEXES, err))
	}
	return f, ctx.Err()
}

func (d *DB) reportCatalog(ctx context.Context, schemas []string, f *engine.IndexFacts) error {
	if err := d.briefly(ctx, func(ctx context.Context, conn *sql.Conn) error {
		return conn.QueryRowContext(ctx, "SELECT SYSUTCDATETIME()").Scan(&f.ReadTime)
	}); err != nil {
		return fmt.Errorf("failed to read the server's time: %w", err)
	}
	if err := d.eachBriefly(ctx, reportTablesSQL, schemas, func(rows *sql.Rows) error {
		var t engine.TableFact
		if err := rows.Scan(&t.Schema, &t.Name); err != nil {
			return err
		}
		f.Tables[engine.TableName{Schema: t.Schema, Name: t.Name}] = &t
		return nil
	}); err != nil {
		return fmt.Errorf("failed to read the tables: %w", err)
	}
	unread := map[uint64]bool{}
	if err := d.eachBriefly(ctx, reportIndexesSQL, schemas, func(rows *sql.Rows) error {
		var x engine.IndexFact
		var kind int
		var id int64
		var primary, constraint, disabled, ignoresDuplicates, filtered, descending, included bool
		var references, column string
		if err := rows.Scan(&x.Schema, &x.Table, &x.Name, &id, &kind, &x.Method, &x.Unique, &primary, &constraint, &disabled, &ignoresDuplicates,
			&filtered, &references, &column, &descending, &included); err != nil {
			return err
		}
		x.ID = uint64(id)
		if last := len(f.Indexes) - 1; last < 0 || f.Indexes[last].ID != x.ID {
			switch kind {
			case clustered, nonclustered:
				x.Shape = engine.IndexOrdered
			case hash:
				x.Shape = engine.IndexHash
			}
			switch {
			case primary:
				x.Owner = "the primary key"
			case constraint:
				x.Owner = "the unique constraint " + x.Name
			case references != "":
				x.Owner = "the foreign key " + references + ", which references its columns"
			case strings.HasPrefix(x.Method, "CLUSTERED"):
				x.Owner = "the table itself, whose rows it holds"
			}
			x.Whole = kind == clustered
			if ignoresDuplicates {
				x.Options = "IGNORE_DUP_KEY"
			}
			if disabled {
				x.Invalid = "It is disabled: no query reads it, and no change of a row keeps it."
			}
			if filtered {
				unread[x.ID] = true
			}
			f.Indexes = append(f.Indexes, &x)
		}
		at := f.Indexes[len(f.Indexes)-1]
		if included && at.Shape == engine.IndexOrdered {
			at.Include = append(at.Include, column)
			return nil
		}
		part := engine.IndexPart{Column: column}
		if descending {
			part.Order = "DESC"
		}
		at.Keys = append(at.Keys, part)
		return nil
	}); err != nil {
		return fmt.Errorf("failed to read the indexes: %w", err)
	}
	if err := d.readFilters(ctx, f, unread); err != nil {
		return err
	}
	if err := d.briefly(ctx, func(ctx context.Context, conn *sql.Conn) error {
		query, args := in(reportKeysSQL, schemas)
		keys, err := sqldb.ReportKeys(ctx, conn, query, args...)
		f.Keys = keys
		return err
	}); err != nil {
		return fmt.Errorf("failed to read the foreign keys: %w", err)
	}
	// How many rows a table has is context, as a size is: one that cannot be read is left out.
	for _, query := range []string{countedRowsSQL, catalogRowsSQL} {
		if d.eachBriefly(ctx, query, schemas, func(rows *sql.Rows) error {
			var name engine.TableName
			var count int64
			if err := rows.Scan(&name.Schema, &name.Name, &count); err != nil {
				return err
			}
			if t, ok := f.Tables[name]; ok {
				t.Rows = new(uint64(count))
			}
			return nil
		}) == nil {
			break
		}
	}
	byName := named(f)
	// A size is context, not a finding.
	_ = d.eachBriefly(ctx, reportSizesSQL, schemas, func(rows *sql.Rows) error {
		var name [3]string
		var kind int
		var size int64
		if err := rows.Scan(&name[0], &name[1], &name[2], &kind, &size); err != nil {
			return err
		}
		if x, ok := byName[name]; ok {
			x.Bytes = new(uint64(size))
		}
		// A table's rows are in its heap or its clustered index, of a rowstore or a columnstore (5).
		if t, ok := f.Tables[engine.TableName{Schema: name[0], Name: name[1]}]; ok && (kind <= clustered || kind == 5) {
			t.Bytes = new(uint64(size))
		}
		return nil
	})
	return ctx.Err()
}

// lockedMost is how many locked tables a report waits for before it takes the rest as locked.
const lockedMost = 3

// readFilters gives each filtered index its filter, and leaves out the ones whose table another session has locked.
func (d *DB) readFilters(ctx context.Context, f *engine.IndexFacts, unread map[uint64]bool) error {
	byTable := map[uint64][]*engine.IndexFact{}
	var tables []uint64
	for _, x := range f.Indexes {
		if table := x.ID / 65536; unread[x.ID] {
			if byTable[table] == nil {
				tables = append(tables, table)
			}
			byTable[table] = append(byTable[table], x)
		}
	}
	var locked []string
	for _, table := range tables {
		filters := map[uint64]string{}
		if len(locked) < lockedMost {
			if err := d.eachBriefly(ctx, reportFiltersSQL, []string{strconv.FormatUint(table, 10)}, func(rows *sql.Rows) error {
				var id int64
				var filter sql.NullString
				if err := rows.Scan(&id, &filter); err != nil {
					return err
				}
				if filter.Valid {
					filters[uint64(id)] = filter.String
				}
				return nil
			}); err != nil && ctx.Err() != nil {
				return ctx.Err()
			}
		}
		whole := true
		for _, x := range byTable[table] {
			if filter, ok := filters[x.ID]; ok {
				x.Filter = filter
				delete(unread, x.ID)
			} else {
				whole = false
			}
		}
		if !whole {
			locked = append(locked, byTable[table][0].Schema+"."+byTable[table][0].Table)
		}
	}
	if len(locked) > 0 {
		f.Indexes = slices.DeleteFunc(f.Indexes, func(x *engine.IndexFact) bool { return unread[x.ID] })
		f.Notes = append(f.Notes, "The filters of the indexes on "+strings.Join(locked, ", ")+" could not be read, as while another session has the table locked, so a filtered index there was not compared.")
	}
	return nil
}

func named(f *engine.IndexFacts) map[[3]string]*engine.IndexFact {
	out := make(map[[3]string]*engine.IndexFact, len(f.Indexes))
	for _, x := range f.Indexes {
		out[[3]string{x.Schema, x.Table, x.Name}] = x
	}
	return out
}

// indexUse reads the counters. The server adds an index's row at its first use, so one with none has not been used.
func (d *DB) indexUse(ctx context.Context, schemas []string, f *engine.IndexFacts) error {
	var started, made time.Time
	var closes bool
	if err := d.briefly(ctx, func(ctx context.Context, conn *sql.Conn) error {
		return conn.QueryRowContext(ctx, sinceSQL).Scan(&started, &made, &closes)
	}); err != nil {
		return err
	}
	if f.UseSince = started; made.After(started) {
		f.UseSince = made
	}
	if closes {
		f.UseHeld = "The database is set to AUTO_CLOSE, and its counters begin again each time it closes, which the server does not date."
	}
	for _, t := range f.Tables {
		t.Reads = new(uint64(0))
	}
	for _, x := range f.Indexes {
		x.Uses, x.Writes = new(uint64(0)), new(uint64(0))
	}
	byName := named(f)
	if err := d.eachBriefly(ctx, indexUseSQL, schemas, func(rows *sql.Rows) error {
		var name [3]string
		var uses, writes int64
		var last sql.NullTime
		if err := rows.Scan(&name[0], &name[1], &name[2], &uses, &writes, &last); err != nil {
			return err
		}
		if t, ok := f.Tables[engine.TableName{Schema: name[0], Name: name[1]}]; ok {
			*t.Reads += uint64(uses)
		}
		if x, ok := byName[name]; ok {
			x.Uses, x.Writes, x.LastUsed = new(uint64(uses)), new(uint64(writes)), last.Time
		}
		return nil
	}); err != nil {
		return err
	}
	f.UseRead = true
	if err := d.briefly(ctx, func(ctx context.Context, conn *sql.Conn) error {
		var primary int
		if err := conn.QueryRowContext(ctx, replicasSQL).Scan(&f.Peers, &primary, &f.Server, &f.Instance); err != nil {
			return err
		}
		f.Standby = primary == 0
		return nil
	}); err != nil {
		f.Notes = append(f.Notes, "The server did not say whether it has readable secondaries, whose reads it does not count.")
	}
	return nil
}

// refused is a part a statement could not read: where the login may not, with the grant it needs.
func (d *DB) refused(ctx context.Context, step dbselectv1.IndexReportStep, err error) *dbselectv1.ReportGap {
	gap := engine.UnreadPart(d, step, err)
	var denied mssql.Error
	if !errors.As(err, &denied) || denied.Number != 297 && denied.Number != 300 && denied.Number != 371 {
		return gap
	}
	var login, user string
	var major, edition int
	if d.db.QueryRowContext(ctx, "SELECT SUSER_SNAME(), USER_NAME(), CAST(SERVERPROPERTY('ProductMajorVersion') AS INT), CAST(SERVERPROPERTY('EngineEdition') AS INT)").
		Scan(&login, &user, &major, &edition) != nil {
		return gap
	}
	permission, to := "VIEW SERVER STATE", login
	switch {
	case edition == 5:
		permission, to = "VIEW DATABASE PERFORMANCE STATE", user
	case major >= 16:
		permission = "VIEW SERVER PERFORMANCE STATE"
	}
	gap.SetMessage("This login does not have " + permission + ".")
	gap.SetRemedy("GRANT " + permission + " TO " + quote(to) + ";")
	return gap
}

// defineSQL is what an index is made of beside its columns: a row for each index, with its place and its options.
const defineSQL = `
SELECT i.is_unique, i.fill_factor, i.is_padded, i.ignore_dup_key, i.allow_row_locks, i.allow_page_locks, i.optimize_for_sequential_key,
       COALESCE((SELECT st.no_recompute FROM sys.stats st WHERE st.object_id = i.object_id AND st.stats_id = i.index_id), 0),
       ds.name, ds.type, t.is_memory_optimized,
       COALESCE((SELECT c.name FROM sys.index_columns ic JOIN sys.columns c ON c.object_id = ic.object_id AND c.column_id = ic.column_id
                 WHERE ic.object_id = i.object_id AND ic.index_id = i.index_id AND ic.partition_ordinal = 1), ''),
       (SELECT MIN(p.data_compression_desc) FROM sys.partitions p WHERE p.object_id = i.object_id AND p.index_id = i.index_id),
       (SELECT MAX(p.data_compression_desc) FROM sys.partitions p WHERE p.object_id = i.object_id AND p.index_id = i.index_id)
FROM sys.indexes i
JOIN sys.tables t ON t.object_id = i.object_id
JOIN sys.data_spaces ds ON ds.data_space_id = i.data_space_id
WHERE i.object_id = @p1 AND i.index_id = @p2`

const propertiesSQL = `
SELECT p.name, CONVERT(NVARCHAR(4000), p.value), CAST(SQL_VARIANT_PROPERTY(p.value, 'BaseType') AS NVARCHAR(128))
FROM sys.extended_properties p WHERE p.class = 7 AND p.major_id = @p1 AND p.minor_id = @p2 ORDER BY p.name`

// DefineIndexes writes the statement that makes each index of a rowstore. One of another kind, or whose partitions are
// not compressed alike, has no definition.
func (d *DB) DefineIndexes(ctx context.Context, indexes []*engine.IndexFact) error {
	for _, x := range indexes {
		if x.Shape != engine.IndexOrdered {
			continue
		}
		var definition string
		err := d.briefly(ctx, func(ctx context.Context, conn *sql.Conn) (err error) {
			definition, err = define(ctx, conn, x)
			return err
		})
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// Its table is locked or gone: a finding with no definition has no DROP.
		if err == nil {
			x.Definition = definition
		}
	}
	return nil
}

func define(ctx context.Context, conn *sql.Conn, x *engine.IndexFact) (string, error) {
	object, index := int64(x.ID/65536), int64(x.ID%65536)
	var unique, padded, ignoresDuplicates, rowLocks, pageLocks, sequential, noRecompute, memory bool
	var fill int
	var space, spaceKind, partitionedBy string
	var least, most sql.NullString
	if err := conn.QueryRowContext(ctx, defineSQL, object, index).Scan(&unique, &fill, &padded, &ignoresDuplicates, &rowLocks, &pageLocks,
		&sequential, &noRecompute, &space, &spaceKind, &memory, &partitionedBy, &least, &most); err != nil {
		return "", err
	}
	if memory || least != most {
		return "", nil
	}
	kind := "INDEX "
	if x.Whole {
		kind = "CLUSTERED INDEX "
	}
	if unique {
		kind = "UNIQUE " + kind
	}
	rel := quote(x.Schema, x.Table)
	keys := make([]string, len(x.Keys))
	for i, k := range x.Keys {
		if keys[i] = quote(k.Column); k.Order != "" {
			keys[i] += " " + k.Order
		}
	}
	b := "CREATE " + kind + quote(x.Name) + " ON " + rel + " (" + strings.Join(keys, ", ") + ")"
	if len(x.Include) > 0 {
		b += " INCLUDE (" + dialect.Columns(x.Include) + ")"
	}
	if x.Filter != "" {
		b += " WHERE " + x.Filter
	}
	var with []string
	for _, o := range []struct {
		set  bool
		text string
	}{
		{fill != 0, fmt.Sprintf("FILLFACTOR = %d", fill)},
		{padded, "PAD_INDEX = ON"},
		{ignoresDuplicates, "IGNORE_DUP_KEY = ON"},
		{noRecompute, "STATISTICS_NORECOMPUTE = ON"},
		{!rowLocks, "ALLOW_ROW_LOCKS = OFF"},
		{!pageLocks, "ALLOW_PAGE_LOCKS = OFF"},
		{sequential, "OPTIMIZE_FOR_SEQUENTIAL_KEY = ON"},
		{least.String != "" && least.String != "NONE", "DATA_COMPRESSION = " + least.String},
	} {
		if o.set {
			with = append(with, o.text)
		}
	}
	if len(with) > 0 {
		b += " WITH (" + strings.Join(with, ", ") + ")"
	}
	switch strings.TrimSpace(spaceKind) {
	case "FG":
		b += " ON " + quote(space)
	case "PS":
		b += " ON " + quote(space) + "(" + quote(partitionedBy) + ")"
	default:
		return "", nil
	}
	b += ";"
	text := true
	err := sqldb.Each(ctx, conn, propertiesSQL, []any{object, index}, func(rows *sql.Rows) error {
		var name, value, kind sql.NullString
		if err := rows.Scan(&name, &value, &kind); err != nil {
			return err
		}
		text = text && strings.HasSuffix(kind.String, "char")
		b += fmt.Sprintf("\nEXEC sys.sp_addextendedproperty @name = %s, @value = %s, @level0type = N'SCHEMA', @level0name = %s, @level1type = N'TABLE', @level1name = %s, @level2type = N'INDEX', @level2name = %s;",
			national(name.String), national(value.String), national(x.Schema), national(x.Table), national(x.Name))
		return nil
	})
	if err != nil || !text {
		return "", err
	}
	return b, nil
}

func national(s string) string { return "N'" + strings.ReplaceAll(s, "'", "''") + "'" }

func (d *DB) IndexSpelling() engine.IndexSpelling {
	return engine.IndexSpelling{
		Forms:      []dbselectv1.IndexStatementForm{engine.PlainForm, engine.OnlineForm},
		NameLimit:  128,
		NoMadeDate: "SQL Server keeps no date an index was made, so one made lately looks the same.",
		Create: func(x engine.NewIndex) []*dbselectv1.IndexStatement {
			rel := quote(x.Schema, x.Table)
			make := "CREATE INDEX " + quote(x.Name) + " ON " + rel + " (" + dialect.Columns(x.Columns) + ")"
			if len(x.Include) > 0 {
				make += " INCLUDE (" + dialect.Columns(x.Include) + ")"
			}
			drop := "DROP INDEX " + quote(x.Name) + " ON " + rel + ";"
			return []*dbselectv1.IndexStatement{
				engine.CreatesIndex(engine.PlainForm, make+";", drop),
				engine.CreatesIndex(engine.OnlineForm, make+" WITH (ONLINE = ON);", drop),
			}
		},
		Drop: func(x *engine.IndexFact) []*dbselectv1.IndexStatement {
			return []*dbselectv1.IndexStatement{engine.DropsIndex(engine.PlainForm, "DROP INDEX "+quote(x.Name)+" ON "+quote(x.Schema, x.Table)+";", x.Definition)}
		},
		Repair: func(x *engine.IndexFact) []*dbselectv1.IndexStatement {
			change := "ALTER INDEX " + quote(x.Name) + " ON " + quote(x.Schema, x.Table)
			return []*dbselectv1.IndexStatement{
				engine.ChangesIndex(engine.PlainForm, change+" REBUILD;", change+" DISABLE;"),
				engine.ChangesIndex(engine.OnlineForm, change+" REBUILD WITH (ONLINE = ON);", change+" DISABLE;"),
			}
		},
	}
}

// The statements' counters: Query Store's, kept on disk by the database, or else the plan cache's, whose rows go as
// their plans do and begin again as a plan is compiled again. Both count a statement by its hash, alike whatever its
// constants.
var (
	storeSQL = `
SELECT CONVERT(VARCHAR(18), q.query_hash, 1), SUM(r.count_executions), CAST(SUM(r.avg_rowcount * r.count_executions) AS BIGINT),
       SUM(r.avg_duration * r.count_executions) / 1000, MAX(r.max_duration) / 1000.0, CAST(MAX(r.last_execution_time) AT TIME ZONE 'UTC' AS DATETIME2),
       CAST((SELECT MIN(start_time) FROM sys.query_store_runtime_stats_interval) AT TIME ZONE 'UTC' AS DATETIME2), ''
FROM sys.query_store_runtime_stats r
JOIN sys.query_store_plan p ON p.plan_id = r.plan_id
JOIN sys.query_store_query q ON q.query_id = p.query_id
WHERE q.is_internal_query = 0
GROUP BY q.query_hash`
	cacheSQL = `
SELECT CONVERT(VARCHAR(18), s.query_hash, 1), SUM(s.execution_count), SUM(s.total_rows), SUM(CAST(s.total_elapsed_time AS FLOAT)) / 1000,
       MAX(s.max_elapsed_time) / 1000.0, ` + utc("MAX(s.last_execution_time)") + `, NULL,
       CONVERT(VARCHAR(30), MIN(s.creation_time), 126)
FROM sys.dm_exec_query_stats s
WHERE s.query_hash <> 0x0
GROUP BY s.query_hash`
)

const (
	storeTextsSQL = `
SELECT x.hash, x.query_sql_text
FROM (SELECT CONVERT(VARCHAR(18), q.query_hash, 1) AS hash, t.query_sql_text,
             ROW_NUMBER() OVER (PARTITION BY q.query_hash ORDER BY q.last_execution_time DESC) AS n
      FROM sys.query_store_query q JOIN sys.query_store_query_text t ON t.query_text_id = q.query_text_id
      WHERE CONVERT(VARCHAR(18), q.query_hash, 1) IN (%s)) x
WHERE x.n = 1`
	cacheTextsSQL = `
SELECT x.hash, SUBSTRING(t.text, x.statement_start_offset / 2 + 1,
       CASE x.statement_end_offset WHEN -1 THEN LEN(t.text) ELSE (x.statement_end_offset - x.statement_start_offset) / 2 + 1 END)
FROM (SELECT CONVERT(VARCHAR(18), s.query_hash, 1) AS hash, s.sql_handle, s.statement_start_offset, s.statement_end_offset,
             ROW_NUMBER() OVER (PARTITION BY s.query_hash ORDER BY s.last_execution_time DESC) AS n
      FROM sys.dm_exec_query_stats s
      WHERE CONVERT(VARCHAR(18), s.query_hash, 1) IN (%s)) x
CROSS APPLY sys.dm_exec_sql_text(x.sql_handle) t
WHERE x.n = 1 AND t.text IS NOT NULL`
)

// stored reports whether the database has a Query Store to read.
func (d *DB) stored(ctx context.Context) (stored bool, now time.Time, err error) {
	err = d.briefly(ctx, func(ctx context.Context, conn *sql.Conn) error {
		return conn.QueryRowContext(ctx, "SELECT CASE WHEN EXISTS (SELECT 1 FROM sys.database_query_store_options WHERE actual_state IN (1, 2)) THEN 1 ELSE 0 END, SYSUTCDATETIME()").Scan(&stored, &now)
	})
	return stored, now, err
}

// QueryCounters reads Query Store, or the plan cache where the database has none, and where live: Query Store writes a
// statement down some minutes after it ran.
func (d *DB) QueryCounters(ctx context.Context, live bool) (*engine.QueryCounters, error) {
	out := &engine.QueryCounters{Source: "Query Store"}
	step := dbselectv1.IndexReportStep_INDEX_REPORT_STEP_QUERIES
	stored, now, err := d.stored(ctx)
	out.ReadTime = now
	query := storeSQL
	if live || !stored {
		query, out.Source, out.WholeServer = cacheSQL, "the plan cache", true
	}
	if live {
		query += ", s.creation_time"
	}
	if err == nil {
		err = d.eachBriefly(ctx, query, nil, func(rows *sql.Rows) error {
			var q engine.QueryCounter
			var longest float64
			var count sql.NullInt64
			var last, since sql.NullTime
			var compiled string
			if err := rows.Scan(&q.ID, &q.Calls, &count, &q.Total, &longest, &last, &since, &compiled); err != nil {
				return err
			}
			q.Key, q.Rows, q.Max, q.LastRun = q.ID+"/"+compiled, uint64(count.Int64), &longest, last.Time
			out.Since = since.Time
			out.Queries = append(out.Queries, &q)
			return nil
		})
	}
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		out.Queries = nil
		out.Gaps = append(out.Gaps, d.refused(ctx, step, err))
	}
	return out, nil
}

func (d *DB) QueryTexts(ctx context.Context, live bool, queries []*engine.QueryCounter) error {
	if len(queries) == 0 {
		return nil
	}
	stored, _, err := d.stored(ctx)
	if err != nil {
		return err
	}
	query := storeTextsSQL
	if live || !stored {
		query = cacheTextsSQL
	}
	byID := make(map[string]*engine.QueryCounter, len(queries))
	ids := make([]string, len(queries))
	for i, q := range queries {
		byID[q.ID], ids[i] = q, q.ID
	}
	return d.eachBriefly(ctx, query, ids, func(rows *sql.Rows) error {
		var id, text string
		if err := rows.Scan(&id, &text); err != nil {
			return err
		}
		// The report's own reads of the counters are no one's slow query.
		if q, ok := byID[id]; ok && !strings.Contains(text, "sys.query_store_") && !strings.Contains(text, "sys.dm_") {
			q.Text = text
		}
		return nil
	})
}
