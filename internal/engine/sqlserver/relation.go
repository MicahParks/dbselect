package sqlserver

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"

	mssql "github.com/microsoft/go-mssqldb"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// A relation is found by OBJECT_ID of its quoted name, @p1; the queries after it take its id as @p1.
const (
	relationSQL = `
SELECT o.object_id, RTRIM(o.type),
       COALESCE((SELECT CAST(ep.value AS NVARCHAR(4000)) FROM sys.extended_properties ep
                 WHERE ep.class = 1 AND ep.major_id = o.object_id AND ep.minor_id = 0 AND ep.name = 'MS_Description'), ''),
       CAST(COALESCE((SELECT SUM(a.used_pages) FROM sys.partitions p JOIN sys.allocation_units a ON a.container_id = p.partition_id
                      WHERE p.object_id = o.object_id AND p.index_id IN (0, 1)), 0) AS BIGINT) * 8192,
       CAST(COALESCE((SELECT SUM(a.used_pages) FROM sys.partitions p JOIN sys.allocation_units a ON a.container_id = p.partition_id
                      WHERE p.object_id = o.object_id), 0) AS BIGINT) * 8192,
       COALESCE((SELECT SUM(p.rows) FROM sys.partitions p WHERE p.object_id = o.object_id AND p.index_id IN (0, 1)), -1),
       COALESCE(OBJECT_DEFINITION(o.object_id), '')
FROM sys.all_objects o
WHERE o.object_id = OBJECT_ID(@p1) AND o.type IN ('U', 'V')`

	// A temporal table and its history, each with the other.
	temporalSQL = `
SELECT COALESCE(OBJECT_SCHEMA_NAME(t.history_table_id), ''), COALESCE(OBJECT_NAME(t.history_table_id), ''), COALESCE(SCHEMA_NAME(m.schema_id), ''), COALESCE(m.name, '')
FROM sys.tables t
LEFT JOIN sys.tables m ON m.history_table_id = t.object_id
WHERE t.object_id = @p1 AND t.temporal_type <> 0`

	columnsSQL = `
SELECT c.name, c.column_id, TYPE_NAME(c.user_type_id), c.max_length, c.precision, c.scale, c.is_nullable,
       c.is_identity, COALESCE(dc.definition, ''), COALESCE(dc.name, ''), COALESCE(cc.definition, ''),
       CAST(CASE WHEN c.default_object_id <> 0 AND dc.definition IS NULL THEN 1 ELSE 0 END AS BIT),
       CAST(CASE WHEN c.is_computed = 1 AND cc.definition IS NULL THEN 1 ELSE 0 END AS BIT),
       COALESCE((SELECT CAST(ep.value AS NVARCHAR(4000)) FROM sys.extended_properties ep
                 WHERE ep.class = 1 AND ep.major_id = c.object_id AND ep.minor_id = c.column_id AND ep.name = 'MS_Description'), ''),
       CAST(CASE WHEN EXISTS (SELECT 1 FROM sys.indexes i
                              JOIN sys.index_columns ic ON ic.object_id = i.object_id AND ic.index_id = i.index_id
                              WHERE i.object_id = c.object_id AND i.is_primary_key = 1 AND ic.column_id = c.column_id)
            THEN 1 ELSE 0 END AS BIT),
       COALESCE(CASE WHEN c.user_type_id = c.system_type_id AND c.collation_name <> CAST(DATABASEPROPERTYEX(DB_NAME(), 'Collation') AS SYSNAME)
                     THEN 'COLLATE ' + c.collation_name END, ''),
       CONCAT(CASE WHEN cc.is_persisted = 1 THEN ' PERSISTED' END, CASE WHEN c.is_sparse = 1 THEN ' SPARSE' END,
              CASE WHEN mc.is_masked = 1 THEN CONCAT(' MASKED WITH (FUNCTION = ''', mc.masking_function, ''')') END,
              CASE WHEN CAST(ic.seed_value AS DECIMAL(38)) <> 1 OR CAST(ic.increment_value AS DECIMAL(38)) <> 1
                   THEN CONCAT(' (', CAST(ic.seed_value AS DECIMAL(38)), ', ', CAST(ic.increment_value AS DECIMAL(38)), ')') END,
              CASE WHEN ic.is_not_for_replication = 1 THEN ' NOT FOR REPLICATION' END,
              CASE c.generated_always_type WHEN 1 THEN ' GENERATED ALWAYS AS ROW START' WHEN 2 THEN ' GENERATED ALWAYS AS ROW END' END, CASE WHEN c.is_hidden = 1 THEN ' HIDDEN' END)
FROM sys.all_columns c
LEFT JOIN sys.masked_columns mc ON mc.object_id = c.object_id AND mc.column_id = c.column_id
LEFT JOIN sys.identity_columns ic ON ic.object_id = c.object_id AND ic.column_id = c.column_id
LEFT JOIN sys.default_constraints dc ON dc.parent_object_id = c.object_id AND dc.parent_column_id = c.column_id
LEFT JOIN sys.computed_columns cc ON cc.object_id = c.object_id AND cc.column_id = c.column_id
WHERE c.object_id = @p1
ORDER BY c.column_id`

	constraintsSQL = `
SELECT kc.name, RTRIM(kc.type), COL_NAME(ic.object_id, ic.column_id), '', '', '', '', '', '', ic.key_ordinal, ''
FROM sys.key_constraints kc
JOIN sys.index_columns ic ON ic.object_id = kc.parent_object_id AND ic.index_id = kc.unique_index_id AND ic.is_included_column = 0
WHERE kc.parent_object_id = @p1
UNION ALL
SELECT fk.name, 'F', COL_NAME(fkc.parent_object_id, fkc.parent_column_id),
       OBJECT_SCHEMA_NAME(fkc.referenced_object_id), OBJECT_NAME(fkc.referenced_object_id),
       COL_NAME(fkc.referenced_object_id, fkc.referenced_column_id), fk.delete_referential_action_desc, fk.update_referential_action_desc, '', fkc.constraint_column_id,
       CONCAT(CASE WHEN fk.is_disabled = 1 THEN ' NOCHECK' END, CASE WHEN fk.is_not_for_replication = 1 THEN ' NOT FOR REPLICATION' END)
FROM sys.foreign_keys fk
JOIN sys.foreign_key_columns fkc ON fkc.constraint_object_id = fk.object_id
WHERE fk.parent_object_id = @p1
UNION ALL
SELECT cc.name, 'C', COALESCE(COL_NAME(cc.parent_object_id, NULLIF(cc.parent_column_id, 0)), ''), '', '', '', '', '', COALESCE(cc.definition, ''), 1,
       CONCAT(CASE WHEN cc.is_disabled = 1 THEN ' NOCHECK' END, CASE WHEN cc.is_not_for_replication = 1 THEN ' NOT FOR REPLICATION' END)
FROM sys.check_constraints cc
WHERE cc.parent_object_id = @p1
ORDER BY 1, 10`

	indexesSQL = `
SELECT i.name, i.is_unique, i.is_primary_key, LOWER(i.type_desc), COALESCE(COL_NAME(ic.object_id, ic.column_id), ''),
       COALESCE(i.filter_definition, ''), CAST(CASE WHEN i.has_filter = 1 AND i.filter_definition IS NULL THEN 1 ELSE 0 END AS BIT),
       COALESCE(ic.is_included_column, 0), COALESCE(ic.is_descending_key, 0), i.ignore_dup_key
FROM sys.indexes i
LEFT JOIN sys.index_columns ic ON ic.object_id = i.object_id AND ic.index_id = i.index_id
     AND i.type <> 5 AND (ic.key_ordinal > 0 OR ic.is_included_column = 1 OR i.type NOT IN (1, 2))
WHERE i.object_id = @p1 AND i.type > 0
ORDER BY i.name, ic.is_included_column, ic.key_ordinal, ic.index_column_id`

	triggersSQL = `
SELECT t.name, COALESCE(OBJECT_DEFINITION(t.object_id), ''), t.is_disabled
FROM sys.triggers t
WHERE t.parent_id = @p1
ORDER BY t.name`

	// The primary key, else the unique index of fewest columns, unfiltered, whose every key column cannot be NULL. None
	// over a sql_variant: text is sent for a value, and one of '5' matches the text and not the number.
	rowKeySQL = `
SELECT COL_NAME(ic.object_id, ic.column_id)
FROM sys.index_columns ic
WHERE ic.object_id = OBJECT_ID(@p1) AND ic.is_included_column = 0 AND ic.index_id = (
  SELECT TOP (1) i.index_id
  FROM sys.indexes i
  WHERE i.object_id = OBJECT_ID(@p1) AND i.is_unique = 1 AND i.has_filter = 0 AND i.type IN (1, 2)
    AND NOT EXISTS (SELECT 1 FROM sys.index_columns x
                    JOIN sys.columns c ON c.object_id = x.object_id AND c.column_id = x.column_id
                    WHERE x.object_id = i.object_id AND x.index_id = i.index_id AND x.is_included_column = 0
                      AND (c.is_nullable = 1 OR c.system_type_id = 98))
  ORDER BY i.is_primary_key DESC,
           (SELECT COUNT(*) FROM sys.index_columns x WHERE x.object_id = i.object_id AND x.index_id = i.index_id AND x.is_included_column = 0),
           i.name)
ORDER BY ic.key_ordinal`
)

var constraintKinds = map[string]dbselectv1.ConstraintKind{
	"PK": dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY,
	"UQ": dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE,
	"F":  dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY,
	"C":  dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK,
}

func (d *DB) Relation(ctx context.Context, schema, name string) (*dbselectv1.RelationDetails, error) {
	var id int64
	var objectType, comment, definition string
	var dataSize, totalSize, estimate int64
	err := d.db.QueryRowContext(ctx, relationSQL, quote(schema, name)).Scan(&id, &objectType, &comment, &dataSize, &totalSize, &estimate, &definition)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: %s.%s", engine.ErrRelationNotFound, schema, name)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to look up the relation: %w", err)
	}
	target := []any{id}
	hidden := map[string]bool{}
	r := dbselectv1.RelationDetails_builder{
		Schema:         proto.String(schema),
		Name:           proto.String(name),
		Kind:           relationKinds[objectType].Enum(),
		Comment:        proto.String(comment),
		SizeBytes:      proto.Uint64(uint64(dataSize)),
		TotalSizeBytes: proto.Uint64(uint64(totalSize)),
		EstimatedRows:  proto.Float64(float64(estimate)),
		Definition:     proto.String(strings.TrimSpace(definition)),
	}.Build()
	if objectType == "V" {
		r.SetViewQuery(viewQuery(definition))
		columns, options := viewParts(definition)
		r.SetViewColumns(columns)
		r.SetOptions(options)
	} else if err := d.temporal(ctx, r, id); err != nil {
		return nil, fmt.Errorf("failed to read the table's history: %w", err)
	}

	err = d.each(ctx, columnsSQL, target, func(rows *sql.Rows) error {
		var columnName, dataType, defaultValue, defaultName, computed, columnComment, collation, beyond string
		var ordinal uint32
		var maxLength, precision, scale int
		var nullable, identity, primary, defaultHidden, computedHidden bool
		if err := rows.Scan(&columnName, &ordinal, &dataType, &maxLength, &precision, &scale, &nullable, &identity, &defaultValue, &defaultName, &computed,
			&defaultHidden, &computedHidden, &columnComment, &primary, &collation, &beyond); err != nil {
			return err
		}
		hidden["defaults"] = hidden["defaults"] || defaultHidden
		hidden["computed columns"] = hidden["computed columns"] || computedHidden
		declared := typeName(dataType, maxLength, precision, scale)
		c := dbselectv1.ColumnDetails_builder{
			Name:       proto.String(columnName),
			Ordinal:    proto.Uint32(ordinal),
			DataType:   proto.String(declared),
			Category:   categoryOf(declared).Enum(),
			Nullable:   proto.Bool(nullable),
			PrimaryKey: proto.Bool(primary),
			Comment:    proto.String(columnComment),
			Collation:  proto.String(collation),
			Beyond:     proto.String(strings.TrimSpace(beyond)),
		}.Build()
		switch {
		case computed != "":
			c.SetGenerated(computed)
		case defaultValue != "":
			c.SetDefaultValue(defaultValue)
			c.SetDefaultName(defaultName)
		}
		if identity {
			c.SetIdentity("identity")
		}
		r.SetColumns(append(r.GetColumns(), c))
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to describe columns: %w", err)
	}

	var constraint *dbselectv1.Constraint
	onDelete := ""
	finish := func() {
		if constraint != nil {
			constraint.SetDefinition(dialect.Constraint(constraint, onDelete) + engine.OnUpdate(constraint.GetOnUpdate()))
			r.SetConstraints(append(r.GetConstraints(), constraint))
		}
	}
	err = d.each(ctx, constraintsSQL, target, func(rows *sql.Rows) error {
		var constraintName, constraintType, columnName, refSchema, refTable, refColumn, deleteRule, updateRule, check, beyond string
		var ordinal int
		if err := rows.Scan(&constraintName, &constraintType, &columnName, &refSchema, &refTable, &refColumn, &deleteRule, &updateRule, &check, &ordinal, &beyond); err != nil {
			return err
		}
		if constraint == nil || constraint.GetName() != constraintName {
			finish()
			constraint = dbselectv1.Constraint_builder{
				Name:             proto.String(constraintName),
				Kind:             constraintKinds[constraintType].Enum(),
				ReferencedSchema: proto.String(refSchema),
				ReferencedTable:  proto.String(refTable),
				Definition:       proto.String(check),
				Beyond:           proto.String(strings.TrimSpace(beyond)),
			}.Build()
			onDelete = strings.ReplaceAll(deleteRule, "_", " ")
			switch constraintType {
			case "F":
				constraint.SetOnDelete(onDelete)
				constraint.SetOnUpdate(strings.ReplaceAll(updateRule, "_", " "))
			case "C":
				constraint.SetCheck(check)
				hidden["checks"] = hidden["checks"] || check == ""
			}
			if onDelete == "NO ACTION" {
				onDelete = ""
			}
		}
		if columnName != "" {
			constraint.SetColumns(append(constraint.GetColumns(), columnName))
		}
		if refColumn != "" {
			constraint.SetReferencedColumns(append(constraint.GetReferencedColumns(), refColumn))
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to describe constraints: %w", err)
	}
	finish()

	var index *dbselectv1.Index
	filters, options, descending := map[string]string{}, map[string]string{}, map[string][]string{}
	err = d.each(ctx, indexesSQL, target, func(rows *sql.Rows) error {
		var indexName, method, columnName, filter string
		var unique, primary, filterHidden, included, descends, ignores bool
		if err := rows.Scan(&indexName, &unique, &primary, &method, &columnName, &filter, &filterHidden, &included, &descends, &ignores); err != nil {
			return err
		}
		hidden["indexes' filters"] = hidden["indexes' filters"] || filterHidden
		if index == nil || index.GetName() != indexName {
			index = dbselectv1.Index_builder{
				Name:    proto.String(indexName),
				Unique:  proto.Bool(unique),
				Primary: proto.Bool(primary),
				Method:  proto.String(method),
			}.Build()
			filters[indexName] = filter
			if ignores {
				options[indexName] = ignoresDuplicates
			}
			r.SetIndexes(append(r.GetIndexes(), index))
		}
		switch {
		case columnName == "":
			return nil
		// A columnstore's columns are all marked as included, and are the ones it is on.
		case included && !strings.HasSuffix(method, "columnstore"):
			index.SetInclude(append(index.GetInclude(), columnName))
			return nil
		}
		index.SetColumns(append(index.GetColumns(), columnName))
		if descends {
			descending[indexName] = append(descending[indexName], columnName)
		}
		if primary {
			r.SetPrimaryKey(index.GetColumns())
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to describe indexes: %w", err)
	}
	ordered, err := d.columnstoreOrder(ctx, r.GetIndexes(), id)
	if err != nil {
		return nil, err
	}
	rel := quote(schema, name)
	for _, c := range r.GetConstraints() {
		if i := slices.IndexFunc(r.GetIndexes(), func(i *dbselectv1.Index) bool { return i.GetName() == c.GetName() }); i >= 0 {
			c.SetBeyond(strings.TrimSpace(keyBeyond(c.GetKind(), r.GetIndexes()[i], descending[c.GetName()]) + " " + options[c.GetName()]))
		}
	}
	for _, index := range r.GetIndexes() {
		index.SetDefinition(indexDefinition(rel, index, descending[index.GetName()], ordered[index.GetName()], filters[index.GetName()]))
		if options[index.GetName()] != "" {
			index.SetDefinition(index.GetDefinition() + " " + options[index.GetName()])
		}
	}

	err = d.each(ctx, triggersSQL, target, func(rows *sql.Rows) error {
		var triggerName, triggerDefinition string
		var disabled bool
		if err := rows.Scan(&triggerName, &triggerDefinition, &disabled); err != nil {
			return err
		}
		r.SetTriggers(append(r.GetTriggers(), dbselectv1.Trigger_builder{
			Name:       proto.String(triggerName),
			Definition: proto.String(strings.TrimSpace(triggerDefinition)),
			Enabled:    proto.Bool(!disabled),
		}.Build()))
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to describe triggers: %w", err)
	}

	key, err := d.rowKey(ctx, schema, name)
	if err != nil {
		return nil, err
	}
	r.SetRowKey(key)
	r.SetUnreadable(unreadable(hidden))
	engine.CheckColumns(r, sqlsplit.TSQL)
	return r, nil
}

const versioned, historyOf = "SYSTEM_VERSIONING = ON", "HISTORY OF "

// temporal sets what a table is of a temporal table and its history.
func (d *DB) temporal(ctx context.Context, r *dbselectv1.RelationDetails, id int64) error {
	return d.each(ctx, temporalSQL, []any{id}, func(rows *sql.Rows) error {
		var historySchema, history, schema, name string
		if err := rows.Scan(&historySchema, &history, &schema, &name); err != nil {
			return err
		}
		if name != "" {
			written := quote(name)
			if schema != r.GetSchema() {
				name, written = schema+"."+name, quote(schema, name)
			}
			r.SetHistoryOf(name)
			r.SetOptions(historyOf + written)
			return nil
		}
		written := quote(history)
		if historySchema != r.GetSchema() {
			written = quote(historySchema, history)
		}
		r.SetOptions(versioned + " (HISTORY_TABLE = " + written + ")")
		return nil
	})
}

// versionedTable says why a table is not made or dropped: as it is, the server refuses to drop it, and it would be made as another.
func versionedTable(options string) string {
	if strings.HasPrefix(options, versioned) || strings.HasPrefix(options, historyOf) {
		return "a temporal table and its history are made and dropped by hand"
	}
	return ""
}

// ignoresDuplicates is an index that leaves out a row it has already, and refuses none.
const ignoresDuplicates = "WITH (IGNORE_DUP_KEY = ON)"

// keyBeyond is what a key's index is that one made unasked is not.
func keyBeyond(kind dbselectv1.ConstraintKind, index *dbselectv1.Index, descending []string) string {
	usual := "nonclustered"
	if kind == dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY {
		usual = "clustered"
	}
	var out []string
	if index.GetMethod() != usual {
		out = append(out, strings.ToUpper(index.GetMethod()))
	}
	for _, column := range descending {
		out = append(out, quote(column)+" DESC")
	}
	return strings.Join(out, " ")
}

// rowKey is the columns an edit finds a row by, or none.
func (d *DB) rowKey(ctx context.Context, schema, name string) ([]string, error) {
	var columns []string
	err := d.each(ctx, rowKeySQL, []any{quote(schema, name)}, func(rows *sql.Rows) error {
		var column string
		if err := rows.Scan(&column); err != nil {
			return err
		}
		columns = append(columns, column)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to look up the row key: %w", err)
	}
	return columns, nil
}

// unreadable says which parts of a table the login may see and not read.
func unreadable(hidden map[string]bool) string {
	var parts []string
	for _, part := range []string{"defaults", "computed columns", "checks", "indexes' filters"} {
		if hidden[part] {
			parts = append(parts, part)
		}
	}
	if len(parts) == 0 {
		return ""
	}
	last := len(parts) - 1
	if last > 0 {
		parts[last] = "and " + parts[last]
	}
	separator := " "
	if last > 1 {
		separator = ", "
	}
	return "This login may not read the expressions of the table's " + strings.Join(parts, separator) + ": it needs VIEW DEFINITION on the table."
}

// columnstoreOrderSQL reads what SQL Server 2022 added: an earlier one has no such column.
const columnstoreOrderSQL = `
SELECT i.name, COL_NAME(ic.object_id, ic.column_id)
FROM sys.index_columns ic
JOIN sys.indexes i ON i.object_id = ic.object_id AND i.index_id = ic.index_id
WHERE ic.object_id = @p1 AND ic.column_store_order_ordinal > 0
ORDER BY i.name, ic.column_store_order_ordinal`

// noColumn is the server's refusal of a column that is not there.
const noColumn = 207

// columnstoreOrder is the columns each columnstore index is ordered by.
func (d *DB) columnstoreOrder(ctx context.Context, indexes []*dbselectv1.Index, table int64) (map[string][]string, error) {
	if !slices.ContainsFunc(indexes, func(i *dbselectv1.Index) bool { return strings.HasSuffix(i.GetMethod(), "columnstore") }) {
		return nil, nil
	}
	ordered := map[string][]string{}
	err := d.each(ctx, columnstoreOrderSQL, []any{table}, func(rows *sql.Rows) error {
		var index, column string
		if err := rows.Scan(&index, &column); err != nil {
			return err
		}
		ordered[index] = append(ordered[index], column)
		return nil
	})
	if refused := (mssql.Error{}); errors.As(err, &refused) && refused.Number == noColumn {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to describe the columnstore indexes: %w", err)
	}
	return ordered, nil
}

func indexDefinition(rel string, i *dbselectv1.Index, descending, ordered []string, filter string) string {
	method := strings.ToUpper(i.GetMethod())
	columns := ""
	if len(i.GetColumns()) > 0 {
		parts := make([]string, len(i.GetColumns()))
		for n, c := range i.GetColumns() {
			parts[n] = dialect.Quote(c)
			if slices.Contains(descending, c) {
				parts[n] += " DESC"
			}
		}
		columns = " (" + strings.Join(parts, ", ") + ")"
	}
	if len(i.GetInclude()) > 0 {
		columns += " INCLUDE (" + dialect.Columns(i.GetInclude()) + ")"
	}
	if len(ordered) > 0 {
		columns += " ORDER (" + dialect.Columns(ordered) + ")"
	}
	if i.GetPrimary() {
		return "PRIMARY KEY " + method + columns
	}
	definition := "CREATE "
	if i.GetUnique() {
		definition += "UNIQUE "
	}
	definition += method + " INDEX " + quote(i.GetName()) + " ON " + rel + columns
	if filter != "" {
		definition += " WHERE " + filter
	}
	return definition
}
