package postgres

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

func (*DB) AltersColumns()  {}
func (*DB) AltersKeys()     {}
func (*DB) AltersChecks()   {}
func (*DB) CreatesIndexes() {}
func (*DB) RenamesTables()  {}

func (*DB) AltersForeignKeys() {}

var _ engine.SchemaComparer = (*PostgreSQL)(nil)

// DocumentsSchemas: PostgreSQL's, which CockroachDB is not given yet (Tier 2).
func (*PostgreSQL) DocumentsSchemas() {}

// Comparison is PostgreSQL's, which CockroachDB is not given yet (Tier 2).
func (*PostgreSQL) Comparison() engine.Comparison {
	return engine.Comparison{Syntax: sqlsplit.PostgreSQL, IndexMethod: "btree", Identity: identityClause, Routines: comparedRoutines,
		ColumnClause: columnClause, Clauses: withClauses, Options: dividedOptions, ViewDefaults: true}
}

// identityClause makes a column an identity as Relation reads it: "always" or "by default".
func identityClause(identity string) (string, bool) {
	switch identity {
	case "always", "by default":
		return "GENERATED " + strings.ToUpper(identity) + " AS IDENTITY", true
	}
	return "", false
}

func (d *DB) PlanAlter(ctx context.Context, schema, name string, changes []*dbselectv1.TableChange) ([]engine.Statement, error) {
	rel := ident(schema, name)
	a := engine.Alterer{
		Dialect: dialect,
		Syntax:  sqlsplit.PostgreSQL,
		Rel:     rel,
		Table:   name,
		// An index is made in its table's schema, under a name of its own.
		CreateIndex: func(index string, unique bool) string {
			return engine.CreateIndex(unique) + ident(index) + " ON " + rel
		},
		DropIndex: func(index string) string { return "DROP INDEX " + ident(schema, index) },
		RenameIndex: func(index, to string) string {
			return "ALTER INDEX " + ident(schema, index) + " RENAME TO " + ident(to)
		},
		RenameConstraint: func(constraint, to string) string {
			return "ALTER TABLE " + rel + " RENAME CONSTRAINT " + ident(constraint) + " TO " + ident(to)
		},
		RenameTable: func(to string) string { return "RENAME TO " + ident(to) },
		AlterColumn: d.alterColumn(ctx, schema, name, changes),
		DropConstraint: func(c *dbselectv1.DropConstraint) (string, error) {
			if c.GetName() == "" {
				return "", errors.New("a constraint to drop needs its name")
			}
			return "DROP CONSTRAINT " + ident(c.GetName()), nil
		},
	}
	d.objects(ctx, &a, schema, name)
	stmts, err := a.Plan(changes)
	if err != nil {
		return nil, err
	}
	return d.again(ctx, schema, name, changes, stmts)
}

// What TYPE sets back to the new type's own where the statement does not say it: a column's collation, how it is
// stored, and how it is compressed. $4 is the new type. Each is empty where it is the type's own already, or where the
// new type has none.
const typedSQL = `
SELECT CASE WHEN a.attcollation <> t.typcollation AND n.typcollation <> 0
         THEN (SELECT pg_catalog.format('%I.%I', s.nspname, c.collname) FROM pg_catalog.pg_collation c
               JOIN pg_catalog.pg_namespace s ON s.oid = c.collnamespace WHERE c.oid = a.attcollation) END,
       CASE WHEN a.attstorage <> t.typstorage AND n.typstorage <> 'p'
         THEN CASE a.attstorage WHEN 'p' THEN 'PLAIN' WHEN 'e' THEN 'EXTERNAL' WHEN 'm' THEN 'MAIN' WHEN 'x' THEN 'EXTENDED' END END,
       CASE WHEN n.typstorage <> 'p' THEN CASE pg_catalog.to_jsonb(a) ->> 'attcompression' WHEN 'p' THEN 'pglz' WHEN 'l' THEN 'lz4' END END
FROM pg_catalog.pg_attribute a
JOIN pg_catalog.pg_type t ON t.oid = a.atttypid
JOIN pg_catalog.pg_type n ON n.oid = pg_catalog.to_regtype($4)
WHERE a.attrelid = pg_catalog.to_regclass(pg_catalog.format('%I.%I', $1::text, $2::text)) AND a.attname = $3 AND a.attnum > 0 AND NOT a.attisdropped`

// typed is a column's new type with the collation it keeps, and what sets the rest it keeps after the type.
func (d *DB) typed(ctx context.Context, schema, table, column, dataType string) (string, []string, error) {
	dataType = strings.TrimSpace(dataType)
	if d.cockroach {
		return dataType, nil, nil
	}
	if d.plan != nil {
		return d.plannedType(table, column, dataType), nil, nil
	}
	name, using, cast := sqlsplit.CutWord(dataType, sqlsplit.PostgreSQL, "USING")
	name = strings.TrimSpace(name)
	named, _, collated := sqlsplit.CutWord(name, sqlsplit.PostgreSQL, "COLLATE")
	var collation, storage, compression *string
	err := d.pool.QueryRow(ctx, typedSQL, schema, table, column, strings.TrimSpace(named)).Scan(&collation, &storage, &compression)
	var refused *pgconn.PgError
	switch {
	case errors.Is(err, pgx.ErrNoRows), errors.As(err, &refused):
		// No such column, or no such type, which the change itself is refused for.
		return dataType, nil, nil
	case err != nil:
		return "", nil, fmt.Errorf("failed to read the column: %w", err)
	}
	if collation != nil && !collated {
		name += " COLLATE " + *collation
	}
	if cast {
		name += " USING" + using
	}
	var after []string
	if storage != nil {
		after = append(after, "SET STORAGE "+*storage)
	}
	if compression != nil {
		after = append(after, "SET COMPRESSION "+*compression)
	}
	return name, after, nil
}

// alterColumn changes a column a part at a time. A default is dropped before the type changes and set after:
// the old one may not cast to the new type.
func (d *DB) alterColumn(ctx context.Context, schema, name string, changes []*dbselectv1.TableChange) func(c *dbselectv1.AlterColumn) ([]string, error) {
	return func(c *dbselectv1.AlterColumn) ([]string, error) {
		alter := "ALTER TABLE " + ident(schema, name) + " ALTER COLUMN " + ident(c.GetName()) + " "
		expression := strings.TrimSpace(c.GetDefaultValue())
		var sql []string
		if c.HasDefaultValue() && (c.HasDataType() || expression == "") {
			sql = append(sql, alter+"DROP DEFAULT")
		}
		if c.HasDataType() {
			dataType, after, err := d.typed(ctx, schema, name, engine.NameNow(changes, c), c.GetDataType())
			if err != nil {
				return nil, err
			}
			sql = append(sql, alter+"TYPE "+dataType)
			for _, set := range after {
				sql = append(sql, alter+set)
			}
		}
		if c.HasDefaultValue() && expression != "" {
			sql = append(sql, alter+"SET DEFAULT "+expression)
		}
		if c.HasNullable() {
			if c.GetNullable() {
				sql = append(sql, alter+"DROP NOT NULL")
			} else {
				sql = append(sql, alter+"SET NOT NULL")
			}
		}
		return sql, nil
	}
}

func (d *DB) PlanCreate(schema, name string, table *dbselectv1.TableSpec) ([]engine.Statement, error) {
	st, err := dialect.CreateTable(ident(schema, name), table)
	if err != nil {
		return nil, err
	}
	return []engine.Statement{st}, nil
}

func (d *DB) PlanDrop(schema, name string) ([]engine.Statement, error) {
	return []engine.Statement{engine.DropTable(ident(schema, name))}, nil
}

// ApplyDDL runs the statements in one transaction: PostgreSQL rolls a schema change back as it does rows.
func (d *DB) ApplyDDL(ctx context.Context, stmts []engine.Statement) (int, error) {
	if len(stmts) == 0 {
		return 0, errors.New("nothing to change")
	}
	if d.cockroach {
		return d.cockroachApplyDDL(ctx, stmts)
	}
	err := d.inTx(ctx, func(tx pgx.Tx) error {
		pc := tx.Conn().PgConn()
		for _, st := range stmts {
			var err error
			if st.Alone {
				// The extended protocol refuses text of more than one statement.
				_, err = pc.ExecParams(ctx, st.SQL, nil, nil, nil, nil).Close()
			} else {
				_, err = pc.Exec(ctx, st.SQL).ReadAll()
			}
			if err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return len(stmts), nil
}
