package sqlserver

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

func (*DB) AltersColumns()     {}
func (*DB) AltersKeys()        {}
func (*DB) AltersForeignKeys() {}
func (*DB) AltersChecks()      {}
func (*DB) CreatesIndexes()    {}
func (*DB) RenamesTables()     {}
func (*DB) RollsBackDDL()      {}

var _ engine.SchemaComparer = (*DB)(nil)

// generatedName is a key's name SQL Server gave it: its kind, the table, a column, and a number in hex.
var generatedName = regexp.MustCompile(`^(PK|UQ|FK|CK|DF)__.+__[0-9A-F]{8,}$`)

func (*DB) DocumentsSchemas() {}

// Comparison is SQL Server's.
func (*DB) Comparison() engine.Comparison {
	return engine.Comparison{
		IndexMethod: "nonclustered",
		Identity:    func(identity string) (string, bool) { return "IDENTITY", identity == "identity" },
		Generated:   generatedName.MatchString,
		Routines:    comparedRoutines,
	}
}

// A column as ALTER COLUMN must declare it again, and the constraint that is its default.
const columnSQL = `
SELECT TYPE_NAME(c.user_type_id), c.max_length, c.precision, c.scale, c.is_nullable, COALESCE(dc.name, ''), COALESCE(dc.definition, '')
FROM sys.columns c
LEFT JOIN sys.default_constraints dc ON dc.parent_object_id = c.object_id AND dc.parent_column_id = c.column_id
WHERE c.object_id = OBJECT_ID(@p1) AND c.name = @p2`

// PlanAlter plans changes that run in one transaction: SQL Server takes back DDL with it. A column and the table
// are renamed by sp_rename, and a default is a constraint of its own.
func (d *DB) PlanAlter(ctx context.Context, schema, name string, changes []*dbselectv1.TableChange) ([]engine.Statement, error) {
	rel := quote(schema, name)
	alter := "ALTER TABLE " + rel + " "
	a := engine.Alterer{
		Dialect:   dialect,
		Rel:       rel,
		Table:     name,
		AddColumn: "ADD ",
		CreateIndex: func(index string, unique bool) string {
			return engine.CreateIndex(unique) + quote(index) + " ON " + rel
		},
		DropIndex: func(index string) string { return "DROP INDEX " + quote(index) + " ON " + rel },
		RenameIndex: func(index, to string) string {
			return "EXEC sp_rename " + nLiteral(rel+"."+quote(index)) + ", " + nLiteral(to) + ", 'INDEX'"
		},
		RenameConstraint: func(constraint, to string) string {
			return "EXEC sp_rename " + nLiteral(quote(schema, constraint)) + ", " + nLiteral(to) + ", 'OBJECT'"
		},
		// sp_rename takes the new name as it is: brackets would become part of it.
		Rename: func(column, to string) string {
			if column == "" {
				return "EXEC sp_rename " + nLiteral(rel) + ", " + nLiteral(to)
			}
			return "EXEC sp_rename " + nLiteral(rel+"."+quote(column)) + ", " + nLiteral(to) + ", 'COLUMN'"
		},
		AlterColumn: func(c *dbselectv1.AlterColumn) ([]string, error) {
			var dataType, defaultName, defaultValue string
			var maxLength, precision, scale int
			var nullable bool
			err := d.db.QueryRowContext(ctx, columnSQL, rel, c.GetName()).Scan(&dataType, &maxLength, &precision, &scale, &nullable, &defaultName, &defaultValue)
			if errors.Is(err, sql.ErrNoRows) {
				return nil, fmt.Errorf("column %s is not in %s.%s", c.GetName(), schema, name)
			}
			if err != nil {
				return nil, fmt.Errorf("failed to read the column: %w", err)
			}
			column := quote(c.GetName())
			retype := c.HasDataType() || c.HasNullable()
			var stmts []string
			// A default the column keeps through a new type is dropped first and set again after, as its
			// constraint depends on the column.
			redefault := c.HasDefaultValue() || (retype && defaultName != "")
			if redefault && defaultName != "" {
				stmts = append(stmts, alter+"DROP CONSTRAINT "+quote(defaultName))
			}
			if retype {
				declared := typeName(dataType, maxLength, precision, scale)
				if c.HasDataType() {
					declared = strings.TrimSpace(c.GetDataType())
				}
				if c.HasNullable() {
					nullable = c.GetNullable()
				}
				nullability := " NULL"
				if !nullable {
					nullability = " NOT NULL"
				}
				stmts = append(stmts, alter+"ALTER COLUMN "+column+" "+declared+nullability)
			}
			if redefault {
				if c.HasDefaultValue() {
					defaultValue = strings.TrimSpace(c.GetDefaultValue())
				}
				if defaultValue != "" {
					stmts = append(stmts, alter+"ADD CONSTRAINT "+quote("DF_"+name+"_"+c.GetName())+" DEFAULT "+defaultValue+" FOR "+column)
				}
			}
			return stmts, nil
		},
		DropConstraint: func(c *dbselectv1.DropConstraint) (string, error) {
			if c.GetName() == "" {
				return "", errors.New("a constraint to drop needs its name")
			}
			return "DROP CONSTRAINT " + quote(c.GetName()), nil
		},
	}
	d.objects(ctx, &a, schema, name)
	return a.Plan(changes)
}

func (d *DB) PlanCreate(schema, name string, table *dbselectv1.TableSpec) ([]engine.Statement, error) {
	st, err := dialect.CreateTable(quote(schema, name), table)
	if err != nil {
		return nil, err
	}
	return []engine.Statement{st}, nil
}

func (d *DB) PlanDrop(schema, name string) ([]engine.Statement, error) {
	return []engine.Statement{engine.DropTable(quote(schema, name))}, nil
}

// nLiteral is a Unicode string literal.
func nLiteral(s string) string {
	return "N" + engine.Literal(s)
}
