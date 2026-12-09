package trino

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

// informationSchema is the schema every catalog has, of the catalog's own tables.
const informationSchema = "information_schema"

// columnsWithin bounds the catalog's column names, which the editor completes: a connector over a metastore reads
// every table for them, and a catalog of thousands of tables is listed without them rather than not at all.
const columnsWithin = 10 * time.Second

// The open catalog's schemas are the catalog's own: another catalog is another database.
const (
	schemasSQL = `SELECT schema_name FROM %s.information_schema.schemata%s ORDER BY schema_name`

	relationsSQL = `
SELECT table_schema, table_name, table_type
FROM %s.information_schema.tables%s
ORDER BY table_schema, table_name`

	columnNamesSQL = `
SELECT table_schema, table_name, column_name
FROM %s.information_schema.columns%s
ORDER BY table_schema, table_name, ordinal_position`

	materializedSQL = `SELECT schema_name, name FROM system.metadata.materialized_views WHERE catalog_name = ?`
)

// userSchemas is the condition that leaves the catalog's own schema out, on the named column.
func userSchemas(column string, includeSystem bool) string {
	if includeSystem {
		return ""
	}
	return " WHERE " + column + " <> '" + informationSchema + "'"
}

func kindOf(tableType string) dbselectv1.RelationKind {
	if tableType == "VIEW" {
		return dbselectv1.RelationKind_RELATION_KIND_VIEW
	}
	return dbselectv1.RelationKind_RELATION_KIND_TABLE
}

func (d *DB) Catalog(ctx context.Context, includeSystem bool) ([]*dbselectv1.Schema, error) {
	catalog := quote(d.catalog)
	var schemas []*dbselectv1.Schema
	byName := map[string]*dbselectv1.Schema{}
	err := d.each(ctx, fmt.Sprintf(schemasSQL, catalog, userSchemas("schema_name", includeSystem)), nil, func(rows *sql.Rows) error {
		var name string
		if err := rows.Scan(&name); err != nil {
			return err
		}
		schema := dbselectv1.Schema_builder{Name: new(name), System: new(name == informationSchema)}.Build()
		schemas = append(schemas, schema)
		byName[name] = schema
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list schemas: %w", err)
	}

	relations := map[[2]string]*dbselectv1.Relation{}
	err = d.each(ctx, fmt.Sprintf(relationsSQL, catalog, userSchemas("table_schema", includeSystem)), nil, func(rows *sql.Rows) error {
		var schemaName, name, tableType string
		if err := rows.Scan(&schemaName, &name, &tableType); err != nil {
			return err
		}
		schema, ok := byName[schemaName]
		if !ok {
			return nil
		}
		relation := dbselectv1.Relation_builder{
			Name:          new(name),
			Kind:          kindOf(tableType).Enum(),
			EstimatedRows: new(float64(-1)),
		}.Build()
		schema.SetRelations(append(schema.GetRelations(), relation))
		relations[[2]string{schemaName, name}] = relation
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list relations: %w", err)
	}

	// information_schema lists a materialized view as a table. A connector without them answers with none, and
	// a login that may not read the server's own catalog is shown them as tables.
	_ = d.each(ctx, materializedSQL, []any{d.catalog}, func(rows *sql.Rows) error {
		var schemaName, name string
		if err := rows.Scan(&schemaName, &name); err != nil {
			return err
		}
		if relation, ok := relations[[2]string{schemaName, name}]; ok {
			relation.SetKind(dbselectv1.RelationKind_RELATION_KIND_MATERIALIZED_VIEW)
		}
		return nil
	})

	bounded, cancel := context.WithTimeout(ctx, columnsWithin)
	defer cancel()
	err = d.each(bounded, fmt.Sprintf(columnNamesSQL, catalog, userSchemas("table_schema", includeSystem)), nil, func(rows *sql.Rows) error {
		var schemaName, name, columnName string
		if err := rows.Scan(&schemaName, &name, &columnName); err != nil {
			return err
		}
		if relation, ok := relations[[2]string{schemaName, name}]; ok {
			relation.SetColumns(append(relation.GetColumns(), columnName))
		}
		return nil
	})
	if err != nil && ctx.Err() != nil {
		return nil, fmt.Errorf("failed to list columns: %w", err)
	}
	if err != nil {
		// The bound passed, or the connector refused: the relations are listed without their columns.
		for _, relation := range relations {
			relation.SetColumns(nil)
		}
	}
	return schemas, nil
}

// each runs a catalog query on the pool.
func (d *DB) each(ctx context.Context, query string, args []any, fn func(rows *sql.Rows) error) error {
	return sqldb.Each(ctx, d.db, query, args, fn)
}
