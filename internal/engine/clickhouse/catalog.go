package clickhouse

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

// Each database on the server is a schema of the catalog: one connection reads and joins across all of them.
// A user-defined function belongs to the server, not a database, so none is listed.
const (
	schemasSQL = `SELECT name FROM system.databases%s ORDER BY name`

	relationsSQL = `
SELECT database, name, engine, coalesce(toInt64(total_rows), -1), comment
FROM system.tables
WHERE NOT is_temporary%s
ORDER BY database, name`

	columnNamesSQL = `
SELECT database, table, name, default_kind IN ('MATERIALIZED', 'ALIAS', 'EPHEMERAL')
FROM system.columns%s
ORDER BY database, table, position`
)

// relationKinds are the table engines that are not tables of their own rows.
var relationKinds = map[string]dbselectv1.RelationKind{
	"View":             dbselectv1.RelationKind_RELATION_KIND_VIEW,
	"LiveView":         dbselectv1.RelationKind_RELATION_KIND_VIEW,
	"WindowView":       dbselectv1.RelationKind_RELATION_KIND_VIEW,
	"MaterializedView": dbselectv1.RelationKind_RELATION_KIND_MATERIALIZED_VIEW,
}

func kindOf(tableEngine string) dbselectv1.RelationKind {
	if kind, ok := relationKinds[tableEngine]; ok {
		return kind
	}
	return dbselectv1.RelationKind_RELATION_KIND_TABLE
}

// userSchemas is the condition that leaves the system schemas out, on the named column, after where's first word.
func userSchemas(where, column string, includeSystem bool) string {
	if includeSystem {
		return ""
	}
	quoted := make([]string, len(systemSchemas))
	for i, s := range systemSchemas {
		quoted[i] = "'" + s + "'"
	}
	return " " + where + " " + column + " NOT IN (" + strings.Join(quoted, ", ") + ")"
}

func isSystem(schema string) bool {
	for _, s := range systemSchemas {
		if s == schema {
			return true
		}
	}
	return false
}

func (d *DB) Catalog(ctx context.Context, includeSystem bool) ([]*dbselectv1.Schema, error) {
	var schemas []*dbselectv1.Schema
	byName := map[string]*dbselectv1.Schema{}
	err := d.each(ctx, fmt.Sprintf(schemasSQL, userSchemas("WHERE", "name", includeSystem)), nil, func(rows *sql.Rows) error {
		var name string
		if err := rows.Scan(&name); err != nil {
			return err
		}
		schema := dbselectv1.Schema_builder{Name: proto.String(name), System: proto.Bool(isSystem(name))}.Build()
		schemas = append(schemas, schema)
		byName[name] = schema
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list schemas: %w", err)
	}

	relations := map[[2]string]*dbselectv1.Relation{}
	err = d.each(ctx, fmt.Sprintf(relationsSQL, userSchemas("AND", "database", includeSystem)), nil, func(rows *sql.Rows) error {
		var schemaName, name, tableEngine, comment string
		var estimate float64
		if err := rows.Scan(&schemaName, &name, &tableEngine, &estimate, &comment); err != nil {
			return err
		}
		schema, ok := byName[schemaName]
		if !ok {
			return nil
		}
		relation := dbselectv1.Relation_builder{
			Name:          proto.String(name),
			Kind:          kindOf(tableEngine).Enum(),
			Comment:       proto.String(comment),
			EstimatedRows: proto.Float64(estimate),
		}.Build()
		schema.SetRelations(append(schema.GetRelations(), relation))
		relations[[2]string{schemaName, name}] = relation
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list relations: %w", err)
	}

	err = d.each(ctx, fmt.Sprintf(columnNamesSQL, userSchemas("WHERE", "database", includeSystem)), nil, func(rows *sql.Rows) error {
		var schemaName, name, columnName string
		var omitted bool
		if err := rows.Scan(&schemaName, &name, &columnName, &omitted); err != nil {
			return err
		}
		if relation, ok := relations[[2]string{schemaName, name}]; ok {
			relation.SetColumns(append(relation.GetColumns(), columnName))
			if omitted {
				relation.SetStarOmits(append(relation.GetStarOmits(), columnName))
			}
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list columns: %w", err)
	}
	return schemas, nil
}

// each runs a catalog query on the pool.
func (d *DB) each(ctx context.Context, query string, args []any, fn func(rows *sql.Rows) error) error {
	return sqldb.Each(ctx, d.db, query, args, fn)
}
