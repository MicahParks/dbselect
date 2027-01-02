package sqlserver

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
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
		Syntax:       sqlsplit.TSQL,
		IndexMethod:  "nonclustered",
		Identity:     func(identity string) (string, bool) { return "IDENTITY", identity == "identity" },
		Generated:    generatedName.MatchString,
		Routines:     comparedRoutines,
		ColumnClause: func(beyond string) (string, bool) { return beyond, madeClauses.MatchString(beyond) },
		Clauses:      clustering,
		Fixed:        versionedTable,
	}
}

// A column as ALTER COLUMN must declare it again, and the constraint that is its default. A collation is one of its own
// where it is not the database's.
const columnSQL = `
SELECT SCHEMA_NAME(t.schema_id), t.name, t.is_user_defined, c.max_length, c.precision, c.scale, c.is_nullable, c.is_sparse,
       COALESCE(CASE WHEN t.is_user_defined = 0 AND c.collation_name <> CAST(DATABASEPROPERTYEX(DB_NAME(), 'Collation') AS SYSNAME) THEN c.collation_name END, ''),
       COALESCE(mc.masking_function, ''), COALESCE(SCHEMA_NAME(x.schema_id), ''), COALESCE(x.name, ''), c.is_xml_document,
       COALESCE(dc.name, ''), COALESCE(dc.is_system_named, 0), COALESCE(dc.definition, '')
FROM sys.columns c
JOIN sys.types t ON t.user_type_id = c.user_type_id
LEFT JOIN sys.masked_columns mc ON mc.object_id = c.object_id AND mc.column_id = c.column_id AND mc.is_masked = 1
LEFT JOIN sys.xml_schema_collections x ON x.xml_collection_id = c.xml_collection_id AND c.xml_collection_id <> 0
LEFT JOIN sys.default_constraints dc ON dc.parent_object_id = c.object_id AND dc.parent_column_id = c.column_id
WHERE c.object_id = OBJECT_ID(@p1) AND c.name = @p2`

// alteredColumn is a column as the changes planned so far leave it.
type alteredColumn struct {
	// dataType is the type as ALTER COLUMN takes it, and typeOptions what follows it that the server forgets where
	// the statement leaves it out: a collation, SPARSE, and a mask.
	dataType, collation, mask string
	sparse, nullable          bool
	// defaultName is the constraint that is the default, and defaultGenerated one SQL Server named.
	defaultName, defaultValue string
	defaultGenerated          bool
	// newName is the name of a default it had none of, or one SQL Server named, empty for one of its table and column.
	newName string
}

// typeOptions are what stands between a type and its nullability in ALTER COLUMN.
func (c alteredColumn) typeOptions(dataType string) string {
	options := ""
	if c.collation != "" && takesCollation(dataType) {
		options += " COLLATE " + c.collation
	}
	if c.sparse && !sqlsplit.HasWord(dataType, sqlsplit.TSQL, "SPARSE") {
		options += " SPARSE"
	}
	if c.mask != "" && !sqlsplit.HasWord(dataType, sqlsplit.TSQL, "MASKED") {
		// The catalog shows the function with each quote in it doubled.
		options += " MASKED WITH (FUNCTION = " + engine.Literal(strings.ReplaceAll(c.mask, "''", "'")) + ")"
	}
	return options
}

// collated are the types that hold text in a collation, by every name T-SQL takes.
var collated = []string{"char", "character", "varchar", "nchar", "nvarchar", "national", "text", "ntext"}

// takesCollation reports a type of text that names no collation itself.
func takesCollation(dataType string) bool {
	parts, _ := sqlsplit.CutName(dataType, sqlsplit.TSQL)
	return len(parts) > 0 && slices.Contains(collated, strings.ToLower(parts[len(parts)-1].Text)) && !sqlsplit.HasWord(dataType, sqlsplit.TSQL, "COLLATE")
}

func (d *DB) alteredColumn(ctx context.Context, rel, name string) (*alteredColumn, error) {
	var c alteredColumn
	var typeSchema, typeOf, xmlSchema, xmlCollection string
	var maxLength, precision, scale int
	var userDefined, document bool
	err := d.db.QueryRowContext(ctx, columnSQL, rel, name).Scan(&typeSchema, &typeOf, &userDefined, &maxLength, &precision, &scale, &c.nullable, &c.sparse,
		&c.collation, &c.mask, &xmlSchema, &xmlCollection, &document, &c.defaultName, &c.defaultGenerated, &c.defaultValue)
	if err != nil {
		return nil, err
	}
	switch {
	case userDefined:
		c.dataType = quote(typeSchema, typeOf)
	case xmlCollection != "":
		content := "CONTENT "
		if document {
			content = "DOCUMENT "
		}
		c.dataType = "xml(" + content + quote(xmlSchema, xmlCollection) + ")"
	default:
		c.dataType = typeName(typeOf, maxLength, precision, scale)
	}
	return &c, nil
}

// PlanAlter plans changes that run in one transaction: SQL Server takes back DDL with it. A column and the table
// are renamed by sp_rename, and a default is a constraint of its own.
func (d *DB) PlanAlter(ctx context.Context, schema, name string, changes []*dbselectv1.TableChange) ([]engine.Statement, error) {
	rel := quote(schema, name)
	alter := "ALTER TABLE " + rel + " "
	// The columns as the changes before leave them, by their names after those changes.
	columns := map[string]*alteredColumn{}
	columnOf := func(column string) (*alteredColumn, error) {
		if columns[column] == nil {
			current, err := d.alteredColumn(ctx, rel, column)
			if d.plan != nil {
				current, err = d.plannedColumn(name, column)
			}
			if err != nil {
				return nil, err
			}
			columns[column] = current
		}
		return columns[column], nil
	}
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
			if current, err := columnOf(column); err == nil {
				delete(columns, column)
				columns[to] = current
			}
			return "EXEC sp_rename " + nLiteral(rel+"."+quote(column)) + ", " + nLiteral(to) + ", 'COLUMN'"
		},
		AlterColumn: func(c *dbselectv1.AlterColumn) ([]string, error) {
			current, err := columnOf(c.GetName())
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
			redefault := c.HasDefaultValue() || (retype && current.defaultName != "")
			if redefault && !c.HasDefaultValue() && current.defaultValue == "" {
				return nil, fmt.Errorf("the default of %s is set again after its new type, and this login may not read it: it needs VIEW DEFINITION on the table", column)
			}
			if redefault && current.defaultName != "" {
				stmts = append(stmts, d.dropDefault(rel, c.GetName(), current.defaultName))
			}
			if retype {
				if c.HasDataType() {
					current.dataType = strings.TrimSpace(c.GetDataType())
				}
				if c.HasNullable() {
					current.nullable = c.GetNullable()
				}
				nullability := " NULL"
				if !current.nullable {
					nullability = " NOT NULL"
				}
				stmts = append(stmts, alter+"ALTER COLUMN "+column+" "+current.dataType+current.typeOptions(current.dataType)+nullability)
			}
			if redefault {
				if c.HasDefaultValue() {
					current.defaultValue = strings.TrimSpace(c.GetDefaultValue())
				}
				if current.defaultName == "" || current.defaultGenerated {
					current.defaultName, current.defaultGenerated = cmp.Or(current.newName, "DF_"+name+"_"+c.GetName()), false
				}
				if current.defaultValue == "" {
					current.defaultName = ""
				} else {
					again, err := d.properties(ctx, schema, name, "CONSTRAINT", current.defaultName, current.defaultName)
					if err != nil {
						return nil, err
					}
					stmts = append(stmts, alter+"ADD CONSTRAINT "+quote(current.defaultName)+" DEFAULT "+current.defaultValue+" FOR "+column)
					stmts = append(stmts, again...)
				}
			}
			return stmts, nil
		},
		// A column is not dropped while its default, a constraint of its own, is there.
		BeforeDropColumn: func(column string) ([]string, error) {
			current, err := columnOf(column)
			if errors.Is(err, sql.ErrNoRows) {
				// The server says the column is not there.
				return nil, nil
			}
			if err != nil {
				return nil, fmt.Errorf("failed to read the column: %w", err)
			}
			if current.defaultName == "" {
				return nil, nil
			}
			return []string{d.dropDefault(rel, column, current.defaultName)}, nil
		},
		DropConstraint: func(c *dbselectv1.DropConstraint) (string, error) {
			if c.GetName() == "" {
				return "", errors.New("a constraint to drop needs its name")
			}
			return "DROP CONSTRAINT " + quote(c.GetName()), nil
		},
	}
	d.objects(ctx, &a, schema, name)
	if d.plan != nil {
		a.Dialect = d.named(name)
	}
	stmts, err := a.Plan(changes)
	if err != nil {
		return nil, err
	}
	if stmts, err = d.keepSettings(ctx, schema, name, changes, stmts); err != nil || d.plan == nil {
		return stmts, err
	}
	return d.lookedUp(schema, name, stmts), nil
}

func (d *DB) PlanCreate(schema, name string, table *dbselectv1.TableSpec) ([]engine.Statement, error) {
	st, err := d.named(name).CreateTable(quote(schema, name), table)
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
	return wholeLiteral(s)
}
