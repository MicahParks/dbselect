package postgres

import (
	"context"
	"errors"
	"strings"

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
	return engine.Comparison{IndexMethod: "btree", Identity: identityClause, Routines: comparedRoutines}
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
		AlterColumn: alterColumn(rel),
		DropConstraint: func(c *dbselectv1.DropConstraint) (string, error) {
			if c.GetName() == "" {
				return "", errors.New("a constraint to drop needs its name")
			}
			return "DROP CONSTRAINT " + ident(c.GetName()), nil
		},
	}
	d.objects(ctx, &a, schema, name)
	return a.Plan(changes)
}

// alterColumn changes a column a part at a time. A default is dropped before the type changes and set after:
// the old one may not cast to the new type.
func alterColumn(rel string) func(c *dbselectv1.AlterColumn) ([]string, error) {
	return func(c *dbselectv1.AlterColumn) ([]string, error) {
		alter := "ALTER TABLE " + rel + " ALTER COLUMN " + ident(c.GetName()) + " "
		expression := strings.TrimSpace(c.GetDefaultValue())
		var sql []string
		if c.HasDefaultValue() && (c.HasDataType() || expression == "") {
			sql = append(sql, alter+"DROP DEFAULT")
		}
		if c.HasDataType() {
			sql = append(sql, alter+"TYPE "+strings.TrimSpace(c.GetDataType()))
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
	err := d.inTx(ctx, func(pc *pgconn.PgConn) error {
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
