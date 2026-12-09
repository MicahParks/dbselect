package firebird

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

// Firebird 5 has no schemas: a database's own objects are filed under PUBLIC, and Firebird's, those of a
// system flag, under SYSTEM. ? is 1 to include them.
const (
	relationsSQL = `
SELECT TRIM(r.RDB$RELATION_NAME), COALESCE(r.RDB$SYSTEM_FLAG, 0), COALESCE(r.RDB$RELATION_TYPE, 0),
       COALESCE(r.RDB$DESCRIPTION, '')
FROM RDB$RELATIONS r
WHERE ? = 1 OR COALESCE(r.RDB$SYSTEM_FLAG, 0) = 0
ORDER BY 1`

	columnNamesSQL = `
SELECT TRIM(rf.RDB$RELATION_NAME), TRIM(rf.RDB$FIELD_NAME)
FROM RDB$RELATION_FIELDS rf
JOIN RDB$RELATIONS r ON r.RDB$RELATION_NAME = rf.RDB$RELATION_NAME
WHERE ? = 1 OR COALESCE(r.RDB$SYSTEM_FLAG, 0) = 0
ORDER BY rf.RDB$RELATION_NAME, rf.RDB$FIELD_POSITION`

	// An identity column's generator is the column's, and not listed.
	sequencesSQL = `
SELECT TRIM(g.RDB$GENERATOR_NAME), COALESCE(g.RDB$SYSTEM_FLAG, 0)
FROM RDB$GENERATORS g
WHERE COALESCE(g.RDB$SYSTEM_FLAG, 0) <> 6 AND (? = 1 OR COALESCE(g.RDB$SYSTEM_FLAG, 0) = 0)
ORDER BY 1`

	// fieldColumns are a type's facts in RDB$FIELDS as f, its character set as cs: what field holds.
	fieldColumns = `COALESCE(f.RDB$FIELD_TYPE, 0), COALESCE(f.RDB$FIELD_SUB_TYPE, 0), COALESCE(f.RDB$FIELD_LENGTH, 0),
       COALESCE(f.RDB$FIELD_PRECISION, 0), COALESCE(f.RDB$FIELD_SCALE, 0), COALESCE(f.RDB$CHARACTER_LENGTH, 0),
       COALESCE(TRIM(cs.RDB$CHARACTER_SET_NAME), '')`

	// A package's routines are not listed. A procedure's parameter of type 1 is an output.
	proceduresSQL = `
SELECT TRIM(p.RDB$PROCEDURE_NAME), COALESCE(p.RDB$SYSTEM_FLAG, 0), COALESCE(p.RDB$PROCEDURE_TYPE, 0),
       COALESCE(TRIM(p.RDB$ENGINE_NAME), ''), COALESCE(p.RDB$DESCRIPTION, ''),
       COALESCE(TRIM(pp.RDB$PARAMETER_NAME), ''), COALESCE(pp.RDB$PARAMETER_TYPE, -1),
       ` + fieldColumns + `
FROM RDB$PROCEDURES p
LEFT JOIN RDB$PROCEDURE_PARAMETERS pp ON pp.RDB$PROCEDURE_NAME = p.RDB$PROCEDURE_NAME AND pp.RDB$PACKAGE_NAME IS NULL
LEFT JOIN RDB$FIELDS f ON f.RDB$FIELD_NAME = pp.RDB$FIELD_SOURCE
LEFT JOIN RDB$CHARACTER_SETS cs ON cs.RDB$CHARACTER_SET_ID = f.RDB$CHARACTER_SET_ID
WHERE p.RDB$PACKAGE_NAME IS NULL AND (? = 1 OR COALESCE(p.RDB$SYSTEM_FLAG, 0) = 0)
ORDER BY 1, pp.RDB$PARAMETER_TYPE, pp.RDB$PARAMETER_NUMBER`

	// A function's argument at its RDB$RETURN_ARGUMENT is what it returns: position 0, unnamed, for PSQL's.
	functionsSQL = `
SELECT TRIM(fn.RDB$FUNCTION_NAME), COALESCE(fn.RDB$SYSTEM_FLAG, 0), COALESCE(fn.RDB$RETURN_ARGUMENT, 0),
       COALESCE(TRIM(fn.RDB$ENGINE_NAME), ''), COALESCE(fn.RDB$LEGACY_FLAG, 0), COALESCE(fn.RDB$DESCRIPTION, ''),
       COALESCE(TRIM(a.RDB$ARGUMENT_NAME), ''), COALESCE(a.RDB$ARGUMENT_POSITION, -1),
       COALESCE(f.RDB$FIELD_TYPE, a.RDB$FIELD_TYPE, 0), COALESCE(f.RDB$FIELD_SUB_TYPE, a.RDB$FIELD_SUB_TYPE, 0),
       COALESCE(f.RDB$FIELD_LENGTH, a.RDB$FIELD_LENGTH, 0), COALESCE(f.RDB$FIELD_PRECISION, a.RDB$FIELD_PRECISION, 0),
       COALESCE(f.RDB$FIELD_SCALE, a.RDB$FIELD_SCALE, 0), COALESCE(f.RDB$CHARACTER_LENGTH, a.RDB$CHARACTER_LENGTH, 0),
       COALESCE(TRIM(cs.RDB$CHARACTER_SET_NAME), '')
FROM RDB$FUNCTIONS fn
LEFT JOIN RDB$FUNCTION_ARGUMENTS a ON a.RDB$FUNCTION_NAME = fn.RDB$FUNCTION_NAME AND a.RDB$PACKAGE_NAME IS NULL
LEFT JOIN RDB$FIELDS f ON f.RDB$FIELD_NAME = a.RDB$FIELD_SOURCE
LEFT JOIN RDB$CHARACTER_SETS cs ON cs.RDB$CHARACTER_SET_ID = COALESCE(f.RDB$CHARACTER_SET_ID, a.RDB$CHARACTER_SET_ID)
WHERE fn.RDB$PACKAGE_NAME IS NULL AND (? = 1 OR COALESCE(fn.RDB$SYSTEM_FLAG, 0) = 0)
ORDER BY 1, a.RDB$ARGUMENT_POSITION`
)

// relationKinds are RDB$RELATION_TYPE's: a table, a view, an external file, a monitoring table, and the two
// global temporary tables.
var relationKinds = map[int]dbselectv1.RelationKind{
	0: dbselectv1.RelationKind_RELATION_KIND_TABLE,
	1: dbselectv1.RelationKind_RELATION_KIND_VIEW,
	2: dbselectv1.RelationKind_RELATION_KIND_FOREIGN_TABLE,
	3: dbselectv1.RelationKind_RELATION_KIND_TABLE,
	4: dbselectv1.RelationKind_RELATION_KIND_TABLE,
	5: dbselectv1.RelationKind_RELATION_KIND_TABLE,
}

// schemaOf is where an object of a system flag is filed.
func schemaOf(systemFlag int) string {
	if systemFlag != 0 {
		return systemSchema
	}
	return publicSchema
}

func (d *DB) Catalog(ctx context.Context, includeSystem bool) ([]*dbselectv1.Schema, error) {
	system := 0
	if includeSystem {
		system = 1
	}
	args := []any{system}
	byName := map[string]*dbselectv1.Schema{
		publicSchema: dbselectv1.Schema_builder{Name: proto.String(publicSchema), System: proto.Bool(false)}.Build(),
	}
	schemas := []*dbselectv1.Schema{byName[publicSchema]}
	if includeSystem {
		byName[systemSchema] = dbselectv1.Schema_builder{Name: proto.String(systemSchema), System: proto.Bool(true)}.Build()
		schemas = append(schemas, byName[systemSchema])
	}

	relations := map[string]*dbselectv1.Relation{}
	err := d.each(ctx, relationsSQL, args, func(rows *sql.Rows) error {
		var name, comment string
		var systemFlag, relationType int
		if err := rows.Scan(&name, &systemFlag, &relationType, &comment); err != nil {
			return err
		}
		schema := byName[schemaOf(systemFlag)]
		relation := dbselectv1.Relation_builder{
			Name:          proto.String(name),
			Kind:          relationKinds[relationType].Enum(),
			Comment:       proto.String(comment),
			EstimatedRows: proto.Float64(-1),
		}.Build()
		schema.SetRelations(append(schema.GetRelations(), relation))
		relations[name] = relation
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list relations: %w", err)
	}

	err = d.each(ctx, columnNamesSQL, args, func(rows *sql.Rows) error {
		var name, columnName string
		if err := rows.Scan(&name, &columnName); err != nil {
			return err
		}
		if relation, ok := relations[name]; ok {
			relation.SetColumns(append(relation.GetColumns(), columnName))
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list columns: %w", err)
	}

	err = d.each(ctx, sequencesSQL, args, func(rows *sql.Rows) error {
		var name string
		var systemFlag int
		if err := rows.Scan(&name, &systemFlag); err != nil {
			return err
		}
		schema := byName[schemaOf(systemFlag)]
		schema.SetSequences(append(schema.GetSequences(), dbselectv1.Sequence_builder{
			Name:     proto.String(name),
			DataType: proto.String("bigint"),
		}.Build()))
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list sequences: %w", err)
	}

	if err := d.procedures(ctx, args, byName); err != nil {
		return nil, fmt.Errorf("failed to list procedures: %w", err)
	}
	if err := d.functions(ctx, args, byName); err != nil {
		return nil, fmt.Errorf("failed to list functions: %w", err)
	}
	return schemas, nil
}

// routine gathers a routine's parameters from its rows, one per parameter, as they come in order.
type routine struct {
	schema    *dbselectv1.Schema
	r         *dbselectv1.Routine
	arguments []string
	outputs   []string
}

func (rt *routine) finish() {
	if rt.r == nil {
		return
	}
	rt.r.SetArguments(strings.Join(rt.arguments, ", "))
	if rt.r.GetReturnType() == "" {
		rt.r.SetReturnType(strings.Join(rt.outputs, ", "))
	}
	rt.schema.SetRoutines(append(rt.schema.GetRoutines(), rt.r))
}

// language is PSQL, or the engine of an external routine: UDR's.
func language(engineName string, legacy bool) string {
	switch {
	case legacy:
		return "UDF"
	case engineName != "":
		return engineName
	}
	return "PSQL"
}

func (d *DB) procedures(ctx context.Context, args []any, byName map[string]*dbselectv1.Schema) error {
	var rt routine
	err := d.each(ctx, proceduresSQL, args, func(rows *sql.Rows) error {
		var name, engineName, comment, parameter string
		var systemFlag, procedureType, parameterType int
		var f field
		dest := append([]any{&name, &systemFlag, &procedureType, &engineName, &comment, &parameter, &parameterType}, f.dest()...)
		if err := rows.Scan(dest...); err != nil {
			return err
		}
		schema, ok := byName[schemaOf(systemFlag)]
		if !ok {
			return nil
		}
		if rt.r == nil || rt.r.GetName() != name || rt.schema != schema {
			rt.finish()
			rt = routine{schema: schema, r: dbselectv1.Routine_builder{
				Name:     proto.String(name),
				Kind:     dbselectv1.RoutineKind_ROUTINE_KIND_PROCEDURE.Enum(),
				Language: proto.String(language(engineName, false)),
				Comment:  proto.String(comment),
			}.Build()}
			// A selectable procedure returns rows.
			if procedureType == 1 {
				rt.r.SetReturnType("TABLE")
			}
		}
		switch parameterType {
		case 0:
			rt.arguments = append(rt.arguments, parameter+" "+f.declared())
		case 1:
			rt.outputs = append(rt.outputs, parameter+" "+f.declared())
		}
		return nil
	})
	rt.finish()
	return err
}

func (d *DB) functions(ctx context.Context, args []any, byName map[string]*dbselectv1.Schema) error {
	var rt routine
	err := d.each(ctx, functionsSQL, args, func(rows *sql.Rows) error {
		var name, engineName, comment, argument string
		var systemFlag, returnArgument, legacy, position int
		var f field
		dest := append([]any{&name, &systemFlag, &returnArgument, &engineName, &legacy, &comment, &argument, &position}, f.dest()...)
		if err := rows.Scan(dest...); err != nil {
			return err
		}
		schema, ok := byName[schemaOf(systemFlag)]
		if !ok {
			return nil
		}
		if rt.r == nil || rt.r.GetName() != name || rt.schema != schema {
			rt.finish()
			rt = routine{schema: schema, r: dbselectv1.Routine_builder{
				Name:     proto.String(name),
				Kind:     dbselectv1.RoutineKind_ROUTINE_KIND_FUNCTION.Enum(),
				Language: proto.String(language(engineName, legacy == 1)),
				Comment:  proto.String(comment),
			}.Build()}
		}
		switch {
		case position < 0:
		case position == returnArgument:
			rt.r.SetReturnType(f.declared())
		case argument == "":
			rt.arguments = append(rt.arguments, f.declared())
		default:
			rt.arguments = append(rt.arguments, argument+" "+f.declared())
		}
		return nil
	})
	rt.finish()
	return err
}

// dest are where a row's fieldColumns scan to.
func (f *field) dest() []any {
	return []any{&f.kind, &f.subType, &f.length, &f.precision, &f.scale, &f.charLength, &f.charset}
}

// each runs a catalog query on the pool.
func (d *DB) each(ctx context.Context, query string, args []any, fn func(rows *sql.Rows) error) error {
	return sqldb.Each(ctx, d.db, query, args, fn)
}
