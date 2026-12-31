package mysql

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
const (
	schemasSQL = `SELECT SCHEMA_NAME FROM information_schema.SCHEMATA%s ORDER BY SCHEMA_NAME`

	relationsSQL = `
SELECT TABLE_SCHEMA, TABLE_NAME, TABLE_TYPE, COALESCE(TABLE_ROWS, -1), COALESCE(TABLE_COMMENT, '')
FROM information_schema.TABLES%s
ORDER BY TABLE_SCHEMA, TABLE_NAME`

	columnNamesSQL = `
SELECT TABLE_SCHEMA, TABLE_NAME, COLUMN_NAME, EXTRA LIKE '%%INVISIBLE%%'
FROM information_schema.COLUMNS%s
ORDER BY TABLE_SCHEMA, TABLE_NAME, ORDINAL_POSITION`

	routinesSQL = `
SELECT r.ROUTINE_SCHEMA, r.ROUTINE_NAME, r.ROUTINE_TYPE, COALESCE(r.DTD_IDENTIFIER, ''), COALESCE(r.ROUTINE_COMMENT, ''),
       COALESCE((SELECT GROUP_CONCAT(CONCAT_WS(' ', p.PARAMETER_NAME, p.DTD_IDENTIFIER) ORDER BY p.ORDINAL_POSITION SEPARATOR ', ')
                 FROM information_schema.PARAMETERS p
                 WHERE p.SPECIFIC_SCHEMA = r.ROUTINE_SCHEMA AND p.SPECIFIC_NAME = r.SPECIFIC_NAME
                   AND p.ROUTINE_TYPE = r.ROUTINE_TYPE AND p.ORDINAL_POSITION > 0), '')
FROM information_schema.ROUTINES r%s
ORDER BY r.ROUTINE_SCHEMA, r.ROUTINE_NAME`
)

var relationKinds = map[string]dbselectv1.RelationKind{
	"BASE TABLE":       dbselectv1.RelationKind_RELATION_KIND_TABLE,
	"SYSTEM VERSIONED": dbselectv1.RelationKind_RELATION_KIND_TABLE,
	"VIEW":             dbselectv1.RelationKind_RELATION_KIND_VIEW,
	"SYSTEM VIEW":      dbselectv1.RelationKind_RELATION_KIND_VIEW,
}

// userSchemas is the condition that leaves the system schemas out, on the named column.
func userSchemas(column string, includeSystem bool) string {
	if includeSystem {
		return ""
	}
	return " WHERE " + column + " NOT IN ('" + strings.Join(systemSchemas, "', '") + "')"
}

func (d *DB) Catalog(ctx context.Context, includeSystem bool) ([]*dbselectv1.Schema, error) {
	var schemas []*dbselectv1.Schema
	byName := map[string]*dbselectv1.Schema{}
	err := d.each(ctx, fmt.Sprintf(schemasSQL, userSchemas("SCHEMA_NAME", includeSystem)), nil, func(rows *sql.Rows) error {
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
	err = d.each(ctx, fmt.Sprintf(relationsSQL, userSchemas("TABLE_SCHEMA", includeSystem)), nil, func(rows *sql.Rows) error {
		var schemaName, name, tableType, comment string
		var estimate float64
		if err := rows.Scan(&schemaName, &name, &tableType, &estimate, &comment); err != nil {
			return err
		}
		schema, ok := byName[schemaName]
		if !ok {
			return nil
		}
		if tableType == "SEQUENCE" {
			schema.SetSequences(append(schema.GetSequences(), dbselectv1.Sequence_builder{
				Name:     proto.String(name),
				DataType: proto.String("bigint"),
			}.Build()))
			return nil
		}
		kind := relationKinds[tableType]
		if kind == dbselectv1.RelationKind_RELATION_KIND_VIEW {
			comment = ""
		}
		relation := dbselectv1.Relation_builder{
			Name:          proto.String(name),
			Kind:          kind.Enum(),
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

	err = d.each(ctx, fmt.Sprintf(columnNamesSQL, userSchemas("TABLE_SCHEMA", includeSystem)), nil, func(rows *sql.Rows) error {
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

	err = d.each(ctx, fmt.Sprintf(routinesSQL, userSchemas("r.ROUTINE_SCHEMA", includeSystem)), nil, func(rows *sql.Rows) error {
		var schemaName, name, routineType, returns, comment, arguments string
		if err := rows.Scan(&schemaName, &name, &routineType, &returns, &comment, &arguments); err != nil {
			return err
		}
		schema, ok := byName[schemaName]
		if !ok {
			return nil
		}
		kind := dbselectv1.RoutineKind_ROUTINE_KIND_FUNCTION
		if routineType == "PROCEDURE" {
			kind = dbselectv1.RoutineKind_ROUTINE_KIND_PROCEDURE
		}
		// MariaDB lists its packages beside its routines.
		var id string
		if routineType == "PROCEDURE" || routineType == "FUNCTION" {
			id = routineID(routineType, name)
		}
		schema.SetRoutines(append(schema.GetRoutines(), dbselectv1.Routine_builder{
			Name:       proto.String(name),
			Kind:       kind.Enum(),
			Arguments:  proto.String(arguments),
			ReturnType: proto.String(returns),
			Language:   proto.String("SQL"),
			Comment:    proto.String(comment),
			Id:         proto.String(id),
		}.Build()))
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list routines: %w", err)
	}
	return schemas, nil
}

// each runs a catalog query on the pool.
func (d *DB) each(ctx context.Context, query string, args []any, fn func(rows *sql.Rows) error) error {
	return sqldb.Each(ctx, d.db, query, args, fn)
}
