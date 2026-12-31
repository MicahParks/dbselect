package sqlserver

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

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

	columnsSQL = `
SELECT c.name, c.column_id, TYPE_NAME(c.user_type_id), c.max_length, c.precision, c.scale, c.is_nullable,
       c.is_identity, COALESCE(dc.definition, ''), COALESCE(dc.name, ''), COALESCE(cc.definition, ''),
       COALESCE((SELECT CAST(ep.value AS NVARCHAR(4000)) FROM sys.extended_properties ep
                 WHERE ep.class = 1 AND ep.major_id = c.object_id AND ep.minor_id = c.column_id AND ep.name = 'MS_Description'), ''),
       CAST(CASE WHEN EXISTS (SELECT 1 FROM sys.indexes i
                              JOIN sys.index_columns ic ON ic.object_id = i.object_id AND ic.index_id = i.index_id
                              WHERE i.object_id = c.object_id AND i.is_primary_key = 1 AND ic.column_id = c.column_id)
            THEN 1 ELSE 0 END AS BIT)
FROM sys.all_columns c
LEFT JOIN sys.default_constraints dc ON dc.parent_object_id = c.object_id AND dc.parent_column_id = c.column_id
LEFT JOIN sys.computed_columns cc ON cc.object_id = c.object_id AND cc.column_id = c.column_id
WHERE c.object_id = @p1
ORDER BY c.column_id`

	constraintsSQL = `
SELECT kc.name, RTRIM(kc.type), COL_NAME(ic.object_id, ic.column_id), '', '', '', '', '', '', ic.key_ordinal
FROM sys.key_constraints kc
JOIN sys.index_columns ic ON ic.object_id = kc.parent_object_id AND ic.index_id = kc.unique_index_id AND ic.is_included_column = 0
WHERE kc.parent_object_id = @p1
UNION ALL
SELECT fk.name, 'F', COL_NAME(fkc.parent_object_id, fkc.parent_column_id),
       OBJECT_SCHEMA_NAME(fkc.referenced_object_id), OBJECT_NAME(fkc.referenced_object_id),
       COL_NAME(fkc.referenced_object_id, fkc.referenced_column_id), fk.delete_referential_action_desc, fk.update_referential_action_desc, '', fkc.constraint_column_id
FROM sys.foreign_keys fk
JOIN sys.foreign_key_columns fkc ON fkc.constraint_object_id = fk.object_id
WHERE fk.parent_object_id = @p1
UNION ALL
SELECT cc.name, 'C', COALESCE(COL_NAME(cc.parent_object_id, NULLIF(cc.parent_column_id, 0)), ''), '', '', '', '', '', cc.definition, 1
FROM sys.check_constraints cc
WHERE cc.parent_object_id = @p1
ORDER BY 1, 10`

	indexesSQL = `
SELECT i.name, i.is_unique, i.is_primary_key, LOWER(i.type_desc), COL_NAME(ic.object_id, ic.column_id), COALESCE(i.filter_definition, '')
FROM sys.indexes i
JOIN sys.index_columns ic ON ic.object_id = i.object_id AND ic.index_id = i.index_id AND ic.is_included_column = 0
WHERE i.object_id = @p1 AND i.type > 0
ORDER BY i.name, ic.key_ordinal`

	triggersSQL = `
SELECT t.name, COALESCE(OBJECT_DEFINITION(t.object_id), ''), t.is_disabled
FROM sys.triggers t
WHERE t.parent_id = @p1
ORDER BY t.name`

	// The primary key, else the unique index of fewest columns, unfiltered, whose every key column cannot be NULL.
	rowKeySQL = `
SELECT COL_NAME(ic.object_id, ic.column_id)
FROM sys.index_columns ic
WHERE ic.object_id = OBJECT_ID(@p1) AND ic.is_included_column = 0 AND ic.index_id = (
  SELECT TOP (1) i.index_id
  FROM sys.indexes i
  WHERE i.object_id = OBJECT_ID(@p1) AND i.is_unique = 1 AND i.has_filter = 0 AND i.type IN (1, 2)
    AND NOT EXISTS (SELECT 1 FROM sys.index_columns x
                    JOIN sys.columns c ON c.object_id = x.object_id AND c.column_id = x.column_id
                    WHERE x.object_id = i.object_id AND x.index_id = i.index_id AND x.is_included_column = 0 AND c.is_nullable = 1)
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
	}

	err = d.each(ctx, columnsSQL, target, func(rows *sql.Rows) error {
		var columnName, dataType, defaultValue, defaultName, computed, columnComment string
		var ordinal uint32
		var maxLength, precision, scale int
		var nullable, identity, primary bool
		if err := rows.Scan(&columnName, &ordinal, &dataType, &maxLength, &precision, &scale, &nullable, &identity, &defaultValue, &defaultName, &computed, &columnComment, &primary); err != nil {
			return err
		}
		declared := typeName(dataType, maxLength, precision, scale)
		c := dbselectv1.ColumnDetails_builder{
			Name:       proto.String(columnName),
			Ordinal:    proto.Uint32(ordinal),
			DataType:   proto.String(declared),
			Category:   categoryOf(declared).Enum(),
			Nullable:   proto.Bool(nullable),
			PrimaryKey: proto.Bool(primary),
			Comment:    proto.String(columnComment),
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
		var constraintName, constraintType, columnName, refSchema, refTable, refColumn, deleteRule, updateRule, check string
		var ordinal int
		if err := rows.Scan(&constraintName, &constraintType, &columnName, &refSchema, &refTable, &refColumn, &deleteRule, &updateRule, &check, &ordinal); err != nil {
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
			}.Build()
			onDelete = strings.ReplaceAll(deleteRule, "_", " ")
			switch constraintType {
			case "F":
				constraint.SetOnDelete(onDelete)
				constraint.SetOnUpdate(strings.ReplaceAll(updateRule, "_", " "))
			case "C":
				constraint.SetCheck(check)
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
	filters := map[string]string{}
	err = d.each(ctx, indexesSQL, target, func(rows *sql.Rows) error {
		var indexName, method, columnName, filter string
		var unique, primary bool
		if err := rows.Scan(&indexName, &unique, &primary, &method, &columnName, &filter); err != nil {
			return err
		}
		if index == nil || index.GetName() != indexName {
			index = dbselectv1.Index_builder{
				Name:    proto.String(indexName),
				Unique:  proto.Bool(unique),
				Primary: proto.Bool(primary),
				Method:  proto.String(method),
			}.Build()
			filters[indexName] = filter
			r.SetIndexes(append(r.GetIndexes(), index))
		}
		index.SetColumns(append(index.GetColumns(), columnName))
		if primary {
			r.SetPrimaryKey(index.GetColumns())
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to describe indexes: %w", err)
	}
	rel := quote(schema, name)
	for _, index := range r.GetIndexes() {
		index.SetDefinition(indexDefinition(rel, index, filters[index.GetName()]))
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
	engine.CheckColumns(r, sqlsplit.TSQL)
	return r, nil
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

func indexDefinition(rel string, i *dbselectv1.Index, filter string) string {
	method := strings.ToUpper(i.GetMethod())
	columns := " (" + dialect.Columns(i.GetColumns()) + ")"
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
