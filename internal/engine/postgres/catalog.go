package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// nsFilter hides toast and temp schemas always and system schemas unless $1 is true: CockroachDB's crdb_internal
// among them.
const nsFilter = `n.nspname NOT LIKE 'pg\_toast%' AND n.nspname NOT LIKE 'pg\_temp%'
  AND ($1 OR (n.nspname NOT IN ('pg_catalog', 'information_schema', 'crdb_internal') AND n.nspname NOT LIKE 'pg\_%'))`

const schemasSQL = `
SELECT n.nspname, n.nspname IN ('pg_catalog', 'information_schema', 'crdb_internal') OR n.nspname LIKE 'pg\_%'
FROM pg_catalog.pg_namespace n
WHERE ` + nsFilter + `
ORDER BY n.nspname`

// estimateSQL is a relation's row estimate: the statistics' live count once they have seen the relation, which follows
// every write, else the planner's count from the last vacuum or analyze, -1 where there was none.
const estimateSQL = `CASE
           WHEN pg_catalog.pg_stat_get_live_tuples(c.oid) + pg_catalog.pg_stat_get_dead_tuples(c.oid) + pg_catalog.pg_stat_get_tuples_inserted(c.oid) > 0
           THEN pg_catalog.pg_stat_get_live_tuples(c.oid)::float8
           ELSE c.reltuples::float8
       END`

const relationsSQL = `
SELECT n.nspname, c.relname, c.relkind::text, COALESCE(pg_catalog.obj_description(c.oid, 'pg_class'), ''),
       ` + estimateSQL + `
FROM pg_catalog.pg_class c
JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
WHERE c.relkind IN ('r', 'p', 'v', 'm', 'f') AND ` + nsFilter + `
ORDER BY n.nspname, c.relname`

const columnNamesSQL = `
SELECT n.nspname, c.relname, pg_catalog.array_agg(a.attname ORDER BY a.attnum)
FROM pg_catalog.pg_attribute a
JOIN pg_catalog.pg_class c ON c.oid = a.attrelid
JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
WHERE a.attnum > 0 AND NOT a.attisdropped AND c.relkind IN ('r', 'p', 'v', 'm', 'f') AND ` + nsFilter + `
GROUP BY n.nspname, c.relname`

const routinesSQL = `
SELECT n.nspname, p.proname, p.prokind::text,
       pg_catalog.pg_get_function_identity_arguments(p.oid),
       COALESCE(pg_catalog.pg_get_function_result(p.oid), ''),
       l.lanname,
       COALESCE(pg_catalog.obj_description(p.oid, 'pg_proc'), ''),
       ` + routineIDSQL + `
FROM pg_catalog.pg_proc p
JOIN pg_catalog.pg_namespace n ON n.oid = p.pronamespace
JOIN pg_catalog.pg_language l ON l.oid = p.prolang
WHERE ` + nsFilter + `
ORDER BY n.nspname, p.proname, 4`

const sequencesSQL = `
SELECT n.nspname, c.relname, pg_catalog.format_type(s.seqtypid, NULL)
FROM pg_catalog.pg_class c
JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
JOIN pg_catalog.pg_sequence s ON s.seqrelid = c.oid
WHERE ` + nsFilter + `
ORDER BY n.nspname, c.relname`

const enumsSQL = `
SELECT n.nspname, t.typname,
       ARRAY(SELECT e.enumlabel FROM pg_catalog.pg_enum e WHERE e.enumtypid = t.oid ORDER BY e.enumsortorder)
FROM pg_catalog.pg_type t
JOIN pg_catalog.pg_namespace n ON n.oid = t.typnamespace
WHERE t.typtype = 'e' AND ` + nsFilter + `
ORDER BY n.nspname, t.typname`

var relkinds = map[string]dbselectv1.RelationKind{
	"r": dbselectv1.RelationKind_RELATION_KIND_TABLE,
	"p": dbselectv1.RelationKind_RELATION_KIND_PARTITIONED_TABLE,
	"v": dbselectv1.RelationKind_RELATION_KIND_VIEW,
	"m": dbselectv1.RelationKind_RELATION_KIND_MATERIALIZED_VIEW,
	"f": dbselectv1.RelationKind_RELATION_KIND_FOREIGN_TABLE,
}

var prokinds = map[string]dbselectv1.RoutineKind{
	"f": dbselectv1.RoutineKind_ROUTINE_KIND_FUNCTION,
	"p": dbselectv1.RoutineKind_ROUTINE_KIND_PROCEDURE,
	"a": dbselectv1.RoutineKind_ROUTINE_KIND_AGGREGATE,
	"w": dbselectv1.RoutineKind_ROUTINE_KIND_WINDOW,
}

func (d *DB) Catalog(ctx context.Context, includeSystem bool) ([]*dbselectv1.Schema, error) {
	var ordered []*dbselectv1.Schema
	byName := make(map[string]*dbselectv1.Schema)
	err := d.each(ctx, schemasSQL, includeSystem, func(row pgx.CollectableRow) error {
		var name string
		var system bool
		if err := row.Scan(&name, &system); err != nil {
			return err
		}
		s := dbselectv1.Schema_builder{Name: proto.String(name), System: proto.Bool(system)}.Build()
		ordered = append(ordered, s)
		byName[name] = s
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list schemas: %w", err)
	}

	err = d.each(ctx, d.relationsSQL(), includeSystem, func(row pgx.CollectableRow) error {
		var schema, name, relkind, comment string
		var tuples float64
		if err := row.Scan(&schema, &name, &relkind, &comment, &tuples); err != nil {
			return err
		}
		if s, ok := byName[schema]; ok {
			s.SetRelations(append(s.GetRelations(), dbselectv1.Relation_builder{
				Name:          proto.String(name),
				Kind:          relkinds[relkind].Enum(),
				Comment:       proto.String(comment),
				EstimatedRows: proto.Float64(tuples),
			}.Build()))
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list relations: %w", err)
	}

	hidden, err := d.hiddenColumns(ctx)
	if err != nil {
		return nil, err
	}
	relations := make(map[string]*dbselectv1.Relation)
	for _, s := range ordered {
		for _, r := range s.GetRelations() {
			relations[s.GetName()+"."+r.GetName()] = r
		}
	}
	err = d.each(ctx, columnNamesSQL, includeSystem, func(row pgx.CollectableRow) error {
		var schema, name string
		var columns []string
		if err := row.Scan(&schema, &name, &columns); err != nil {
			return err
		}
		if r, ok := relations[schema+"."+name]; ok {
			r.SetColumns(without(columns, hidden[schema+"."+name]))
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list columns: %w", err)
	}

	err = d.each(ctx, routinesSQL, includeSystem, func(row pgx.CollectableRow) error {
		var schema, name, prokind, result, language, comment string
		// Both are NULL for a routine dropped since the query began.
		var args, id *string
		if err := row.Scan(&schema, &name, &prokind, &args, &result, &language, &comment, &id); err != nil {
			return err
		}
		if args == nil || id == nil {
			return nil
		}
		if d.cockroach {
			id = new("")
		}
		if s, ok := byName[schema]; ok {
			s.SetRoutines(append(s.GetRoutines(), dbselectv1.Routine_builder{
				Name:       proto.String(name),
				Kind:       prokinds[prokind].Enum(),
				Arguments:  args,
				ReturnType: proto.String(result),
				Language:   proto.String(language),
				Comment:    proto.String(comment),
				Id:         id,
			}.Build()))
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list routines: %w", err)
	}

	err = d.each(ctx, sequencesSQL, includeSystem, func(row pgx.CollectableRow) error {
		var schema, name, dataType string
		if err := row.Scan(&schema, &name, &dataType); err != nil {
			return err
		}
		if s, ok := byName[schema]; ok {
			s.SetSequences(append(s.GetSequences(), dbselectv1.Sequence_builder{
				Name:     proto.String(name),
				DataType: proto.String(dataType),
			}.Build()))
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list sequences: %w", err)
	}

	err = d.each(ctx, enumsSQL, includeSystem, func(row pgx.CollectableRow) error {
		var schema, name string
		var labels []string
		if err := row.Scan(&schema, &name, &labels); err != nil {
			return err
		}
		if s, ok := byName[schema]; ok {
			s.SetEnumTypes(append(s.GetEnumTypes(), dbselectv1.EnumType_builder{
				Name:   proto.String(name),
				Labels: labels,
			}.Build()))
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list enum types: %w", err)
	}
	return ordered, nil
}

// each runs a metadata query and calls fn for every row.
func (d *DB) each(ctx context.Context, sql string, arg any, fn func(row pgx.CollectableRow) error) error {
	rows, err := d.pool.Query(ctx, sql, arg)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := fn(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}
