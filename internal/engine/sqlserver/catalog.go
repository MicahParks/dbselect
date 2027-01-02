package sqlserver

import (
	"context"
	"database/sql"
	"fmt"
	"slices"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// The catalog is the connected database's schemas. sys, INFORMATION_SCHEMA, guest, and the fixed roles' db_
// schemas are the system's, by their fixed ids. @p1 is 1 to include them.
const (
	systemSchema = `(%[1]s IN (2, 3, 4) OR %[1]s BETWEEN 16384 AND 16399)`

	schemasSQL = `
SELECT s.name, CAST(CASE WHEN %s THEN 1 ELSE 0 END AS BIT)
FROM sys.schemas s
ORDER BY s.name`

	// COALESCE runs a subquery twice, and a table dropped between the two is NULL: ISNULL runs it once.
	relationsSQL = `
SELECT SCHEMA_NAME(o.schema_id), o.name, RTRIM(o.type),
       ISNULL((SELECT SUM(p.rows) FROM sys.partitions p WHERE p.object_id = o.object_id AND p.index_id IN (0, 1)), -1),
       ISNULL((SELECT CAST(ep.value AS NVARCHAR(4000)) FROM sys.extended_properties ep
                 WHERE ep.class = 1 AND ep.major_id = o.object_id AND ep.minor_id = 0 AND ep.name = 'MS_Description'), ''),
       COALESCE(TYPE_NAME(seq.user_type_id), '')
FROM sys.all_objects o
LEFT JOIN sys.sequences seq ON seq.object_id = o.object_id
WHERE o.type IN ('U', 'V', 'SO') AND (@p1 = 1 OR NOT %s)
ORDER BY 1, 2`

	columnNamesSQL = `
SELECT SCHEMA_NAME(o.schema_id), o.name, c.name, c.is_hidden
FROM sys.all_columns c
JOIN sys.all_objects o ON o.object_id = c.object_id
WHERE o.type IN ('U', 'V') AND (@p1 = 1 OR NOT %s)
ORDER BY 1, 2, c.column_id`

	routinesSQL = `
SELECT SCHEMA_NAME(o.schema_id), o.name, RTRIM(o.type),
       ISNULL((SELECT TYPE_NAME(p.user_type_id) FROM sys.all_parameters p WHERE p.object_id = o.object_id AND p.parameter_id = 0), ''),
       ISNULL((SELECT STRING_AGG(CAST(p.name + ' ' + TYPE_NAME(p.user_type_id) AS NVARCHAR(MAX)), ', ') WITHIN GROUP (ORDER BY p.parameter_id)
                 FROM sys.all_parameters p WHERE p.object_id = o.object_id AND p.parameter_id > 0), '')
FROM sys.all_objects o
WHERE o.type IN ('P', 'PC', 'FN', 'IF', 'TF', 'FS', 'FT') AND (@p1 = 1 OR NOT %s)
ORDER BY 1, 2`
)

var relationKinds = map[string]dbselectv1.RelationKind{
	"U": dbselectv1.RelationKind_RELATION_KIND_TABLE,
	"V": dbselectv1.RelationKind_RELATION_KIND_VIEW,
}

// tableFunctions return a table rather than a value.
var tableFunctions = []string{"IF", "TF", "FT"}

const (
	inSQL = "SQL"
	// inNET is a routine whose code is an assembly's.
	inNET = "CLR"
)

// routineOf is what a routine is by its type in sys.objects.
func routineOf(objectType string) (kind dbselectv1.RoutineKind, language string) {
	kind, language = dbselectv1.RoutineKind_ROUTINE_KIND_FUNCTION, inSQL
	if objectType == "P" || objectType == "PC" {
		kind = dbselectv1.RoutineKind_ROUTINE_KIND_PROCEDURE
	}
	if slices.Contains([]string{"PC", "FS", "FT"}, objectType) {
		language = inNET
	}
	return kind, language
}

func (d *DB) Catalog(ctx context.Context, includeSystem bool) ([]*dbselectv1.Schema, error) {
	return again(func() ([]*dbselectv1.Schema, error) { return d.catalog(ctx, includeSystem) })
}

func (d *DB) catalog(ctx context.Context, includeSystem bool) ([]*dbselectv1.Schema, error) {
	system := 0
	if includeSystem {
		system = 1
	}
	args := []any{system}
	objectSchema := fmt.Sprintf(systemSchema, "o.schema_id")

	var schemas []*dbselectv1.Schema
	byName := map[string]*dbselectv1.Schema{}
	err := d.each(ctx, fmt.Sprintf(schemasSQL, fmt.Sprintf(systemSchema, "s.schema_id")), nil, func(rows *sql.Rows) error {
		var name string
		var isSystem bool
		if err := rows.Scan(&name, &isSystem); err != nil {
			return err
		}
		if isSystem && !includeSystem {
			return nil
		}
		schema := dbselectv1.Schema_builder{Name: proto.String(name), System: proto.Bool(isSystem)}.Build()
		schemas = append(schemas, schema)
		byName[name] = schema
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list schemas: %w", err)
	}

	relations := map[[2]string]*dbselectv1.Relation{}
	err = d.each(ctx, fmt.Sprintf(relationsSQL, objectSchema), args, func(rows *sql.Rows) error {
		var schemaName, name, objectType, comment, sequenceType string
		var estimate int64
		if err := rows.Scan(&schemaName, &name, &objectType, &estimate, &comment, &sequenceType); err != nil {
			return err
		}
		schema, ok := byName[schemaName]
		if !ok {
			return nil
		}
		if objectType == "SO" {
			schema.SetSequences(append(schema.GetSequences(), dbselectv1.Sequence_builder{
				Name:     proto.String(name),
				DataType: proto.String(sequenceType),
			}.Build()))
			return nil
		}
		relation := dbselectv1.Relation_builder{
			Name:          proto.String(name),
			Kind:          relationKinds[objectType].Enum(),
			Comment:       proto.String(comment),
			EstimatedRows: proto.Float64(float64(estimate)),
		}.Build()
		schema.SetRelations(append(schema.GetRelations(), relation))
		relations[[2]string{schemaName, name}] = relation
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list relations: %w", err)
	}

	err = d.each(ctx, fmt.Sprintf(columnNamesSQL, objectSchema), args, func(rows *sql.Rows) error {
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

	err = d.each(ctx, fmt.Sprintf(routinesSQL, objectSchema), args, func(rows *sql.Rows) error {
		var schemaName, name, objectType, returns, arguments string
		if err := rows.Scan(&schemaName, &name, &objectType, &returns, &arguments); err != nil {
			return err
		}
		schema, ok := byName[schemaName]
		if !ok {
			return nil
		}
		if slices.Contains(tableFunctions, objectType) {
			returns = "TABLE"
		}
		kind, language := routineOf(objectType)
		schema.SetRoutines(append(schema.GetRoutines(), dbselectv1.Routine_builder{
			Name:       proto.String(name),
			Kind:       kind.Enum(),
			Arguments:  proto.String(arguments),
			ReturnType: proto.String(returns),
			Language:   proto.String(language),
			Id:         proto.String(name),
		}.Build()))
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list routines: %w", err)
	}
	return schemas, nil
}
