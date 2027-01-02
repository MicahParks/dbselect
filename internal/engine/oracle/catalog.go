package oracle

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/crash"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

// The catalog is every schema with an object the login can see, and its own. A schema Oracle maintains is the
// system's. %s is a condition on an owner column that leaves the system's out, or none.
const (
	maintained = `%s NOT IN (SELECT username FROM sys.all_users WHERE oracle_maintained = 'Y')`

	// Joined to the owners rather than asked of each user, which reads the objects many times over.
	schemasSQL = `
SELECT u.username, u.oracle_maintained
FROM sys.all_users u
JOIN (SELECT USER AS owner FROM sys.dual
      UNION
      SELECT o.owner FROM sys.all_objects o
      WHERE o.object_type IN ('TABLE', 'VIEW', 'MATERIALIZED VIEW', 'SEQUENCE', 'PROCEDURE', 'FUNCTION', 'PACKAGE')) o ON o.owner = u.username
ORDER BY u.username`

	// A table is one of ALL_TABLES that is not a nested table, an index's overflow or secondary table, a dropped
	// one in the recycle bin, or a materialized view's container.
	relationsSQL = `
SELECT t.owner, t.table_name, 'TABLE', NVL(t.num_rows, -1), NVL(c.comments, ' ')
FROM sys.all_tables t
LEFT JOIN sys.all_tab_comments c ON c.owner = t.owner AND c.table_name = t.table_name
WHERE t.nested = 'NO' AND t.secondary = 'N' AND t.dropped = 'NO' AND (t.iot_type IS NULL OR t.iot_type = 'IOT')
  AND NOT EXISTS (SELECT 1 FROM sys.all_mviews m WHERE m.owner = t.owner AND m.mview_name = t.table_name)%[1]s
UNION ALL
SELECT v.owner, v.view_name, 'VIEW', -1, NVL(c.comments, ' ')
FROM sys.all_views v
LEFT JOIN sys.all_tab_comments c ON c.owner = v.owner AND c.table_name = v.view_name
WHERE 1 = 1%[2]s
UNION ALL
SELECT m.owner, m.mview_name, 'MATERIALIZED VIEW', NVL(t.num_rows, -1), NVL(c.comments, ' ')
FROM sys.all_mviews m
LEFT JOIN sys.all_tables t ON t.owner = m.owner AND t.table_name = m.mview_name
LEFT JOIN sys.all_mview_comments c ON c.owner = m.owner AND c.mview_name = m.mview_name
WHERE 1 = 1%[3]s
ORDER BY 1, 2`

	sequencesSQL = `
SELECT sequence_owner, sequence_name FROM sys.all_sequences WHERE 1 = 1%s ORDER BY 1, 2`

	columnNamesSQL = `
SELECT owner, table_name, column_name, hidden_column FROM sys.all_tab_cols WHERE (hidden_column = 'NO' OR user_generated = 'YES')%s
ORDER BY owner, table_name, column_id NULLS LAST, internal_column_id`

	// A standalone procedure or function.
	routinesSQL = `
SELECT owner, object_name, object_type FROM sys.all_objects
WHERE object_type IN ('PROCEDURE', 'FUNCTION')%s
ORDER BY 1, 2`

	// A package, its body where the login sees one, and whether both compiled.
	packagesSQL = `
SELECT owner, object_name, MAX(CASE WHEN object_type = 'PACKAGE BODY' THEN 1 ELSE 0 END),
       MIN(CASE WHEN status = 'VALID' THEN 1 ELSE 0 END)
FROM sys.all_objects
WHERE object_type IN ('PACKAGE', 'PACKAGE BODY')%s
GROUP BY owner, object_name
HAVING MAX(CASE WHEN object_type = 'PACKAGE' THEN 1 ELSE 0 END) = 1
ORDER BY 1, 2`

	// The routines of a package's spec, an overload each by its subprogram ID.
	packageRoutinesSQL = `
SELECT owner, object_name, procedure_name, subprogram_id FROM sys.all_procedures
WHERE object_type = 'PACKAGE' AND procedure_name IS NOT NULL%s
ORDER BY owner, object_name, subprogram_id`

	// The arguments of every routine, in order: position 0 is a function's return. A standalone routine has no
	// package; a packaged one is told from its overloads by its subprogram ID.
	argumentsSQL = `
SELECT owner, NVL(package_name, ' '), object_name, subprogram_id, position, argument_name, data_type FROM sys.all_arguments
WHERE data_level = 0%s
ORDER BY owner, package_name, object_name, subprogram_id, position`
)

var relationKinds = map[string]dbselectv1.RelationKind{
	"TABLE":             dbselectv1.RelationKind_RELATION_KIND_TABLE,
	"VIEW":              dbselectv1.RelationKind_RELATION_KIND_VIEW,
	"MATERIALIZED VIEW": dbselectv1.RelationKind_RELATION_KIND_MATERIALIZED_VIEW,
}

// without is the condition that leaves the system's schemas out of a query on owner, or none.
func without(owner string, includeSystem bool) string {
	if includeSystem {
		return ""
	}
	return " AND " + fmt.Sprintf(maintained, owner)
}

// owned is a catalog object read with the schema that owns it.
type owned[T any] struct {
	schema string
	item   T
}

// routineKey finds a routine's arguments: its package is " " and its subprogram 0 where it stands alone.
type routineKey struct {
	schema, pkg, name string
	subprogram        int
}

type packaged struct {
	key     routineKey
	routine *dbselectv1.Routine
}

type columnName struct {
	relation [2]string
	name     string
	// hidden is a column SELECT * leaves out.
	hidden bool
}

type argument struct {
	routine  routineKey
	position int
	name     string
	dataType string
}

// Catalog runs its dictionary queries at once on the pool, so its wait is the slowest query rather than their
// sum, and files what they read under the schemas listed.
func (d *DB) Catalog(ctx context.Context, includeSystem bool) ([]*dbselectv1.Schema, error) {
	var (
		schemas         []*dbselectv1.Schema
		relations       []owned[*dbselectv1.Relation]
		sequences       []owned[*dbselectv1.Sequence]
		columns         []columnName
		routines        []owned[*dbselectv1.Routine]
		packages        []owned[*dbselectv1.Package]
		packageRoutines []packaged
		arguments       []argument
	)
	others := without("owner", includeSystem)
	g, gctx := crash.WithContext(ctx)
	g.Go(func() error {
		err := d.each(gctx, schemasSQL, nil, func(rows *sql.Rows) error {
			var name, maintained string
			if err := rows.Scan(&name, &maintained); err != nil {
				return err
			}
			isSystem := maintained == "Y"
			if !isSystem || includeSystem {
				schemas = append(schemas, dbselectv1.Schema_builder{Name: proto.String(name), System: proto.Bool(isSystem)}.Build())
			}
			return nil
		})
		if err != nil {
			return fmt.Errorf("failed to list schemas: %w", err)
		}
		return nil
	})
	g.Go(func() error {
		query := fmt.Sprintf(relationsSQL, without("t.owner", includeSystem), without("v.owner", includeSystem), without("m.owner", includeSystem))
		err := d.each(gctx, query, nil, func(rows *sql.Rows) error {
			var schemaName, name, kind, comment string
			var estimate int64
			if err := rows.Scan(&schemaName, &name, &kind, &estimate, &comment); err != nil {
				return err
			}
			relations = append(relations, owned[*dbselectv1.Relation]{schemaName, dbselectv1.Relation_builder{
				Name:          proto.String(name),
				Kind:          relationKinds[kind].Enum(),
				Comment:       proto.String(strings.TrimSpace(comment)),
				EstimatedRows: proto.Float64(float64(estimate)),
			}.Build()})
			return nil
		})
		if err != nil {
			return fmt.Errorf("failed to list relations: %w", err)
		}
		return nil
	})
	g.Go(func() error {
		err := d.each(gctx, fmt.Sprintf(sequencesSQL, without("sequence_owner", includeSystem)), nil, func(rows *sql.Rows) error {
			var schemaName, name string
			if err := rows.Scan(&schemaName, &name); err != nil {
				return err
			}
			sequences = append(sequences, owned[*dbselectv1.Sequence]{schemaName, dbselectv1.Sequence_builder{
				Name:     proto.String(name),
				DataType: proto.String("NUMBER"),
			}.Build()})
			return nil
		})
		if err != nil {
			return fmt.Errorf("failed to list sequences: %w", err)
		}
		return nil
	})
	g.Go(func() error {
		err := d.each(gctx, fmt.Sprintf(columnNamesSQL, others), nil, func(rows *sql.Rows) error {
			var c columnName
			var hidden string
			if err := rows.Scan(&c.relation[0], &c.relation[1], &c.name, &hidden); err != nil {
				return err
			}
			c.hidden = hidden == "YES"
			columns = append(columns, c)
			return nil
		})
		if err != nil {
			return fmt.Errorf("failed to list columns: %w", err)
		}
		return nil
	})
	g.Go(func() error {
		err := d.each(gctx, fmt.Sprintf(routinesSQL, others), nil, func(rows *sql.Rows) error {
			var schemaName, name, objectType string
			if err := rows.Scan(&schemaName, &name, &objectType); err != nil {
				return err
			}
			kind := dbselectv1.RoutineKind_ROUTINE_KIND_FUNCTION
			if objectType == "PROCEDURE" {
				kind = dbselectv1.RoutineKind_ROUTINE_KIND_PROCEDURE
			}
			routines = append(routines, owned[*dbselectv1.Routine]{schemaName, plsql(name, name, kind)})
			return nil
		})
		if err != nil {
			return fmt.Errorf("failed to list routines: %w", err)
		}
		return nil
	})
	g.Go(func() error {
		err := d.each(gctx, fmt.Sprintf(packagesSQL, others), nil, func(rows *sql.Rows) error {
			var schemaName, name string
			var hasBody, valid bool
			if err := rows.Scan(&schemaName, &name, &hasBody, &valid); err != nil {
				return err
			}
			packages = append(packages, owned[*dbselectv1.Package]{schemaName, dbselectv1.Package_builder{
				Name:    proto.String(name),
				HasBody: proto.Bool(hasBody),
				Valid:   proto.Bool(valid),
			}.Build()})
			return nil
		})
		if err != nil {
			return fmt.Errorf("failed to list packages: %w", err)
		}
		return nil
	})
	g.Go(func() error {
		err := d.each(gctx, fmt.Sprintf(packageRoutinesSQL, others), nil, func(rows *sql.Rows) error {
			var key routineKey
			if err := rows.Scan(&key.schema, &key.pkg, &key.name, &key.subprogram); err != nil {
				return err
			}
			packageRoutines = append(packageRoutines, packaged{key, plsql(packagedID(key.pkg, key.name, key.subprogram), key.name, dbselectv1.RoutineKind_ROUTINE_KIND_PROCEDURE)})
			return nil
		})
		if err != nil {
			return fmt.Errorf("failed to list packages' routines: %w", err)
		}
		return nil
	})
	g.Go(func() error {
		err := d.each(gctx, fmt.Sprintf(argumentsSQL, others), nil, func(rows *sql.Rows) error {
			var a argument
			var name, dataType sql.NullString
			if err := rows.Scan(&a.routine.schema, &a.routine.pkg, &a.routine.name, &a.routine.subprogram, &a.position, &name, &dataType); err != nil {
				return err
			}
			if a.routine.pkg == " " {
				a.routine.subprogram = 0
			}
			a.name, a.dataType = strings.ToLower(name.String), dataType.String
			arguments = append(arguments, a)
			return nil
		})
		if err != nil {
			return fmt.Errorf("failed to list routines' arguments: %w", err)
		}
		return nil
	})
	if err := g.Wait(); err != nil {
		return nil, err
	}

	byName := make(map[string]*dbselectv1.Schema, len(schemas))
	for _, s := range schemas {
		byName[s.GetName()] = s
	}
	byRelation := map[[2]string]*dbselectv1.Relation{}
	for _, r := range relations {
		if s, ok := byName[r.schema]; ok {
			s.SetRelations(append(s.GetRelations(), r.item))
			byRelation[[2]string{r.schema, r.item.GetName()}] = r.item
		}
	}
	for _, c := range columns {
		if r, ok := byRelation[c.relation]; ok {
			r.SetColumns(append(r.GetColumns(), c.name))
			if c.hidden {
				r.SetStarOmits(append(r.GetStarOmits(), c.name))
			}
		}
	}
	for _, q := range sequences {
		if s, ok := byName[q.schema]; ok {
			s.SetSequences(append(s.GetSequences(), q.item))
		}
	}
	byRoutine := map[routineKey]*dbselectv1.Routine{}
	for _, r := range routines {
		if s, ok := byName[r.schema]; ok {
			s.SetRoutines(append(s.GetRoutines(), r.item))
			byRoutine[routineKey{schema: r.schema, pkg: " ", name: r.item.GetName()}] = r.item
		}
	}
	byPackage := map[[2]string]*dbselectv1.Package{}
	for _, p := range packages {
		if s, ok := byName[p.schema]; ok {
			s.SetPackages(append(s.GetPackages(), p.item))
			byPackage[[2]string{p.schema, p.item.GetName()}] = p.item
		}
	}
	for _, r := range packageRoutines {
		if p, ok := byPackage[[2]string{r.key.schema, r.key.pkg}]; ok {
			p.SetRoutines(append(p.GetRoutines(), r.routine))
			byRoutine[r.key] = r.routine
		}
	}
	for _, a := range arguments {
		routine, ok := byRoutine[a.routine]
		switch {
		case !ok:
		case a.position == 0:
			routine.SetKind(dbselectv1.RoutineKind_ROUTINE_KIND_FUNCTION)
			routine.SetReturnType(a.dataType)
		case routine.GetArguments() == "":
			routine.SetArguments(a.name + " " + a.dataType)
		default:
			routine.SetArguments(routine.GetArguments() + ", " + a.name + " " + a.dataType)
		}
	}
	return schemas, nil
}

// plsql is a routine of kind, a packaged one a procedure until a return argument shows it is a function.
func plsql(id, name string, kind dbselectv1.RoutineKind) *dbselectv1.Routine {
	return dbselectv1.Routine_builder{
		Id:       proto.String(id),
		Name:     proto.String(name),
		Kind:     kind.Enum(),
		Language: proto.String("PL/SQL"),
	}.Build()
}

// each runs a catalog query on the pool.
func (d *DB) each(ctx context.Context, query string, args []any, fn func(rows *sql.Rows) error) error {
	return d.catalog(ctx, func(q querier) error { return sqldb.Each(ctx, q, query, args, fn) })
}
