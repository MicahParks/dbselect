package firebird

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// A relation is found by its name, ?; the queries after it take the name too.
const (
	relationSQL = `
SELECT COALESCE(r.RDB$RELATION_TYPE, 0), COALESCE(r.RDB$SYSTEM_FLAG, 0), COALESCE(r.RDB$DESCRIPTION, ''),
       COALESCE(r.RDB$VIEW_SOURCE, ''), COALESCE(TRIM(r.RDB$EXTERNAL_FILE), ''), COALESCE(TRIM(r.RDB$OWNER_NAME), '')
FROM RDB$RELATIONS r
WHERE r.RDB$RELATION_NAME = ?`

	// A column's NOT NULL and default are its own, else its domain's. An array's bounds are its dimensions'.
	columnsSQL = `
SELECT TRIM(rf.RDB$FIELD_NAME), rf.RDB$FIELD_POSITION, ` + fieldColumns + `,
       COALESCE(rf.RDB$NULL_FLAG, f.RDB$NULL_FLAG, 0), COALESCE(rf.RDB$DEFAULT_SOURCE, f.RDB$DEFAULT_SOURCE, ''),
       COALESCE(f.RDB$COMPUTED_SOURCE, ''), COALESCE(rf.RDB$DESCRIPTION, ''), COALESCE(rf.RDB$IDENTITY_TYPE, -1),
       COALESCE((SELECT LIST(b, ',') FROM (
         SELECT CASE WHEN d.RDB$LOWER_BOUND = 1 THEN '' || d.RDB$UPPER_BOUND ELSE d.RDB$LOWER_BOUND || ':' || d.RDB$UPPER_BOUND END AS b
         FROM RDB$FIELD_DIMENSIONS d WHERE d.RDB$FIELD_NAME = f.RDB$FIELD_NAME ORDER BY d.RDB$DIMENSION)), '')
FROM RDB$RELATION_FIELDS rf
JOIN RDB$FIELDS f ON f.RDB$FIELD_NAME = rf.RDB$FIELD_SOURCE
LEFT JOIN RDB$CHARACTER_SETS cs ON cs.RDB$CHARACTER_SET_ID = f.RDB$CHARACTER_SET_ID
WHERE rf.RDB$RELATION_NAME = ?
ORDER BY rf.RDB$FIELD_POSITION`

	// Keys and foreign keys, a row per column; a foreign key's referenced column is the one at its position in
	// the key it references.
	constraintsSQL = `
SELECT TRIM(rc.RDB$CONSTRAINT_NAME), TRIM(rc.RDB$CONSTRAINT_TYPE), COALESCE(TRIM(s.RDB$FIELD_NAME), ''),
       COALESCE(TRIM(uq.RDB$RELATION_NAME), ''), COALESCE(TRIM(us.RDB$FIELD_NAME), ''),
       COALESCE(TRIM(ref.RDB$DELETE_RULE), ''), COALESCE(s.RDB$FIELD_POSITION, 0)
FROM RDB$RELATION_CONSTRAINTS rc
LEFT JOIN RDB$INDEX_SEGMENTS s ON s.RDB$INDEX_NAME = rc.RDB$INDEX_NAME
LEFT JOIN RDB$REF_CONSTRAINTS ref ON ref.RDB$CONSTRAINT_NAME = rc.RDB$CONSTRAINT_NAME
LEFT JOIN RDB$RELATION_CONSTRAINTS uq ON uq.RDB$CONSTRAINT_NAME = ref.RDB$CONST_NAME_UQ
LEFT JOIN RDB$INDEX_SEGMENTS us ON us.RDB$INDEX_NAME = uq.RDB$INDEX_NAME AND us.RDB$FIELD_POSITION = s.RDB$FIELD_POSITION
WHERE rc.RDB$RELATION_NAME = ? AND rc.RDB$CONSTRAINT_TYPE IN ('PRIMARY KEY', 'UNIQUE', 'FOREIGN KEY')
ORDER BY 1, 7`

	// A check is enforced by triggers Firebird makes: the one before insert keeps its text.
	checksSQL = `
SELECT TRIM(rc.RDB$CONSTRAINT_NAME), COALESCE(t.RDB$TRIGGER_SOURCE, '')
FROM RDB$RELATION_CONSTRAINTS rc
JOIN RDB$CHECK_CONSTRAINTS cc ON cc.RDB$CONSTRAINT_NAME = rc.RDB$CONSTRAINT_NAME
JOIN RDB$TRIGGERS t ON t.RDB$TRIGGER_NAME = cc.RDB$TRIGGER_NAME AND t.RDB$TRIGGER_TYPE = 1
WHERE rc.RDB$RELATION_NAME = ? AND rc.RDB$CONSTRAINT_TYPE = 'CHECK'
ORDER BY 1`

	// %s is an index's condition, which Firebird 5 added: '' before it.
	indexesSQL = `
SELECT TRIM(i.RDB$INDEX_NAME), COALESCE(i.RDB$UNIQUE_FLAG, 0), COALESCE(i.RDB$INDEX_TYPE, 0),
       COALESCE(i.RDB$INDEX_INACTIVE, 0), COALESCE(i.RDB$EXPRESSION_SOURCE, ''), %s,
       COALESCE(TRIM(s.RDB$FIELD_NAME), ''), COALESCE(TRIM(rc.RDB$CONSTRAINT_TYPE), '')
FROM RDB$INDICES i
LEFT JOIN RDB$INDEX_SEGMENTS s ON s.RDB$INDEX_NAME = i.RDB$INDEX_NAME
LEFT JOIN RDB$RELATION_CONSTRAINTS rc ON rc.RDB$INDEX_NAME = i.RDB$INDEX_NAME
WHERE i.RDB$RELATION_NAME = ?
ORDER BY 1, s.RDB$FIELD_POSITION`

	triggersSQL = `
SELECT TRIM(t.RDB$TRIGGER_NAME), COALESCE(t.RDB$TRIGGER_SOURCE, ''), COALESCE(t.RDB$TRIGGER_INACTIVE, 0)
FROM RDB$TRIGGERS t
WHERE t.RDB$RELATION_NAME = ? AND COALESCE(t.RDB$SYSTEM_FLAG, 0) = 0
  AND NOT EXISTS (SELECT 1 FROM RDB$CHECK_CONSTRAINTS cc WHERE cc.RDB$TRIGGER_NAME = t.RDB$TRIGGER_NAME)
ORDER BY 1`

	// The primary key, else the active unique index of fewest columns, of no expression and (%s) no condition,
	// whose every column cannot be NULL.
	rowKeySQL = `
SELECT TRIM(s.RDB$FIELD_NAME)
FROM RDB$INDEX_SEGMENTS s
WHERE s.RDB$INDEX_NAME = (
  SELECT FIRST 1 i.RDB$INDEX_NAME
  FROM RDB$INDICES i
  LEFT JOIN RDB$RELATION_CONSTRAINTS rc ON rc.RDB$INDEX_NAME = i.RDB$INDEX_NAME
  WHERE i.RDB$RELATION_NAME = ? AND i.RDB$UNIQUE_FLAG = 1 AND i.RDB$EXPRESSION_BLR IS NULL
    AND COALESCE(i.RDB$INDEX_INACTIVE, 0) = 0 %s
    AND NOT EXISTS (SELECT 1 FROM RDB$INDEX_SEGMENTS x
                    JOIN RDB$RELATION_FIELDS rf ON rf.RDB$RELATION_NAME = i.RDB$RELATION_NAME AND rf.RDB$FIELD_NAME = x.RDB$FIELD_NAME
                    JOIN RDB$FIELDS f ON f.RDB$FIELD_NAME = rf.RDB$FIELD_SOURCE
                    WHERE x.RDB$INDEX_NAME = i.RDB$INDEX_NAME AND COALESCE(rf.RDB$NULL_FLAG, f.RDB$NULL_FLAG, 0) = 0)
  ORDER BY CASE WHEN rc.RDB$CONSTRAINT_TYPE = 'PRIMARY KEY' THEN 0 ELSE 1 END, i.RDB$SEGMENT_COUNT, i.RDB$INDEX_NAME)
ORDER BY s.RDB$FIELD_POSITION`
)

var constraintKinds = map[string]dbselectv1.ConstraintKind{
	"PRIMARY KEY": dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY,
	"UNIQUE":      dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE,
	"FOREIGN KEY": dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY,
	"CHECK":       dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK,
}

// declaredColumn is a column and the type it was declared with.
type declaredColumn struct {
	name     string
	declared string
	details  *dbselectv1.ColumnDetails
}

func (d *DB) Relation(ctx context.Context, schema, name string) (*dbselectv1.RelationDetails, error) {
	var relationType, systemFlag int
	var comment, viewSource, externalFile, owner string
	err := d.db.QueryRowContext(ctx, relationSQL, name).Scan(&relationType, &systemFlag, &comment, &viewSource, &externalFile, &owner)
	if errors.Is(err, sql.ErrNoRows) || err == nil && schemaOf(systemFlag) != schema {
		return nil, fmt.Errorf("%w: %s.%s", engine.ErrRelationNotFound, schema, name)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to look up the relation: %w", err)
	}
	r := dbselectv1.RelationDetails_builder{
		Schema:        proto.String(schema),
		Name:          proto.String(name),
		Kind:          relationKinds[relationType].Enum(),
		Comment:       proto.String(comment),
		Owner:         proto.String(owner),
		EstimatedRows: proto.Float64(-1),
	}.Build()

	columns, err := d.columns(ctx, name)
	if err != nil {
		return nil, err
	}
	for _, c := range columns {
		r.SetColumns(append(r.GetColumns(), c.details))
	}
	if err := d.constraints(ctx, r); err != nil {
		return nil, err
	}
	if err := d.indexes(ctx, r); err != nil {
		return nil, err
	}
	for _, c := range r.GetColumns() {
		for _, key := range r.GetPrimaryKey() {
			if key == c.GetName() {
				c.SetPrimaryKey(true)
			}
		}
	}

	err = d.each(ctx, triggersSQL, []any{name}, func(rows *sql.Rows) error {
		var triggerName, source string
		var inactive int
		if err := rows.Scan(&triggerName, &source, &inactive); err != nil {
			return err
		}
		r.SetTriggers(append(r.GetTriggers(), dbselectv1.Trigger_builder{
			Name:       proto.String(triggerName),
			Definition: proto.String(strings.TrimSpace(source)),
			Enabled:    proto.Bool(inactive == 0),
		}.Build()))
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to describe triggers: %w", err)
	}

	r.SetDefinition(definition(r, relationType, viewSource, externalFile))
	key, err := d.rowKey(ctx, schema, name)
	if err != nil {
		return nil, err
	}
	r.SetRowKey(key)
	engine.CheckColumns(r, sqlsplit.Firebird)
	return r, nil
}

// columns are a relation's columns as they were declared.
func (d *DB) columns(ctx context.Context, name string) ([]declaredColumn, error) {
	var out []declaredColumn
	err := d.each(ctx, columnsSQL, []any{name}, func(rows *sql.Rows) error {
		var columnName, defaultSource, computed, comment, dimensions string
		var ordinal uint32
		var notNull, identity int
		var f field
		dest := append([]any{&columnName, &ordinal}, f.dest()...)
		dest = append(dest, &notNull, &defaultSource, &computed, &comment, &identity, &dimensions)
		if err := rows.Scan(dest...); err != nil {
			return err
		}
		if dimensions != "" {
			f.dimensions = strings.Split(dimensions, ",")
		}
		declared := f.declared()
		c := dbselectv1.ColumnDetails_builder{
			Name:     proto.String(columnName),
			Ordinal:  proto.Uint32(ordinal + 1),
			DataType: proto.String(declared),
			Category: categoryOf(declared).Enum(),
			Nullable: proto.Bool(notNull == 0),
			Comment:  proto.String(comment),
		}.Build()
		switch {
		case computed != "":
			c.SetGenerated(strings.TrimSpace(computed))
		case defaultSource != "":
			c.SetDefaultValue(defaultOf(defaultSource))
		}
		switch identity {
		case 0:
			c.SetIdentity("always")
		case 1:
			c.SetIdentity("by default")
		}
		out = append(out, declaredColumn{name: columnName, declared: declared, details: c})
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to describe columns: %w", err)
	}
	return out, nil
}

// defaultOf is a default's expression: Firebird keeps the clause, DEFAULT and all.
func defaultOf(source string) string {
	source = strings.TrimSpace(source)
	if len(source) > 7 && strings.EqualFold(source[:7], "DEFAULT") {
		return strings.TrimSpace(source[7:])
	}
	return source
}

// checkOf is a check's condition: Firebird keeps the clause, CHECK and its parentheses.
func checkOf(source string) string {
	source = strings.TrimSpace(source)
	if len(source) > 5 && strings.EqualFold(source[:5], "CHECK") {
		source = strings.TrimSpace(source[5:])
	}
	if strings.HasPrefix(source, "(") && strings.HasSuffix(source, ")") {
		source = strings.TrimSpace(source[1 : len(source)-1])
	}
	return source
}

func (d *DB) constraints(ctx context.Context, r *dbselectv1.RelationDetails) error {
	var constraint *dbselectv1.Constraint
	onDelete := ""
	finish := func() {
		if constraint != nil {
			constraint.SetDefinition(dialect.Constraint(constraint, onDelete))
			r.SetConstraints(append(r.GetConstraints(), constraint))
		}
	}
	err := d.each(ctx, constraintsSQL, []any{r.GetName()}, func(rows *sql.Rows) error {
		var constraintName, constraintType, columnName, refTable, refColumn, deleteRule string
		var position int
		if err := rows.Scan(&constraintName, &constraintType, &columnName, &refTable, &refColumn, &deleteRule, &position); err != nil {
			return err
		}
		if constraint == nil || constraint.GetName() != constraintName {
			finish()
			constraint = dbselectv1.Constraint_builder{
				Name: proto.String(constraintName),
				Kind: constraintKinds[constraintType].Enum(),
			}.Build()
			if refTable != "" {
				constraint.SetReferencedSchema(publicSchema)
				constraint.SetReferencedTable(refTable)
			}
			// RESTRICT is what Firebird keeps for a key declared without an action.
			onDelete = deleteRule
			if onDelete == "RESTRICT" || onDelete == "NO ACTION" {
				onDelete = ""
			}
		}
		if columnName != "" {
			constraint.SetColumns(append(constraint.GetColumns(), columnName))
		}
		if refColumn != "" {
			constraint.SetReferencedColumns(append(constraint.GetReferencedColumns(), refColumn))
		}
		if constraintType == "PRIMARY KEY" {
			r.SetPrimaryKey(constraint.GetColumns())
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("failed to describe constraints: %w", err)
	}
	finish()

	return d.each(ctx, checksSQL, []any{r.GetName()}, func(rows *sql.Rows) error {
		var constraintName, source string
		if err := rows.Scan(&constraintName, &source); err != nil {
			return fmt.Errorf("failed to describe checks: %w", err)
		}
		c := dbselectv1.Constraint_builder{
			Name:       proto.String(constraintName),
			Kind:       dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK.Enum(),
			Definition: proto.String(checkOf(source)),
		}.Build()
		c.SetDefinition(dialect.Constraint(c, ""))
		r.SetConstraints(append(r.GetConstraints(), c))
		return nil
	})
}

// condition is the column of an index's condition, where the server has one: Firebird 5's partial indexes.
func (d *DB) condition() string {
	if d.major >= 5 {
		return "COALESCE(i.RDB$CONDITION_SOURCE, '')"
	}
	return "''"
}

func (d *DB) indexes(ctx context.Context, r *dbselectv1.RelationDetails) error {
	var index *dbselectv1.Index
	var expression, condition string
	var descending bool
	finish := func() {
		if index != nil {
			index.SetDefinition(indexDefinition(r.GetName(), index, descending, expression, condition))
		}
	}
	err := d.each(ctx, fmt.Sprintf(indexesSQL, d.condition()), []any{r.GetName()}, func(rows *sql.Rows) error {
		var indexName, columnName, constraintType, expressionSource, conditionSource string
		var unique, indexType, inactive int
		if err := rows.Scan(&indexName, &unique, &indexType, &inactive, &expressionSource, &conditionSource, &columnName, &constraintType); err != nil {
			return err
		}
		if index == nil || index.GetName() != indexName {
			finish()
			method := "ascending"
			if indexType == 1 {
				method = "descending"
			}
			if inactive == 1 {
				method += ", inactive"
			}
			index = dbselectv1.Index_builder{
				Name:    proto.String(indexName),
				Unique:  proto.Bool(unique == 1),
				Primary: proto.Bool(constraintType == "PRIMARY KEY"),
				Method:  proto.String(method),
			}.Build()
			descending, expression, condition = indexType == 1, strings.TrimSpace(expressionSource), strings.TrimSpace(conditionSource)
			r.SetIndexes(append(r.GetIndexes(), index))
		}
		if columnName != "" {
			index.SetColumns(append(index.GetColumns(), columnName))
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("failed to describe indexes: %w", err)
	}
	finish()
	return nil
}

func indexDefinition(table string, i *dbselectv1.Index, descending bool, expression, condition string) string {
	definition := "CREATE "
	if i.GetUnique() {
		definition += "UNIQUE "
	}
	if descending {
		definition += "DESCENDING "
	}
	definition += "INDEX " + quote(i.GetName()) + " ON " + quote(table)
	if expression != "" {
		definition += " COMPUTED BY " + expression
	} else {
		definition += " (" + dialect.Columns(i.GetColumns()) + ")"
	}
	if condition != "" {
		definition += " " + condition
	}
	return definition
}

// definition is a CREATE statement assembled from the catalog: a view's query as Firebird keeps it, and a table's
// columns and constraints.
func definition(r *dbselectv1.RelationDetails, relationType int, viewSource, externalFile string) string {
	rel := quote(r.GetName())
	if relationType == 1 {
		return "CREATE VIEW " + rel + " AS\n" + strings.TrimSpace(viewSource)
	}
	lines := make([]string, 0, len(r.GetColumns())+len(r.GetConstraints()))
	for _, c := range r.GetColumns() {
		line := quote(c.GetName()) + " "
		switch {
		case c.GetGenerated() != "":
			line += "COMPUTED BY " + c.GetGenerated()
		default:
			line += strings.ToUpper(c.GetDataType())
			switch c.GetIdentity() {
			case "always":
				line += " GENERATED ALWAYS AS IDENTITY"
			case "by default":
				line += " GENERATED BY DEFAULT AS IDENTITY"
			}
			if c.GetDefaultValue() != "" {
				line += " DEFAULT " + c.GetDefaultValue()
			}
			if !c.GetNullable() {
				line += " NOT NULL"
			}
		}
		lines = append(lines, "  "+line)
	}
	for _, c := range r.GetConstraints() {
		lines = append(lines, "  CONSTRAINT "+quote(c.GetName())+" "+c.GetDefinition())
	}
	create := "CREATE TABLE "
	switch relationType {
	case 4, 5:
		create = "CREATE GLOBAL TEMPORARY TABLE "
	}
	out := create + rel
	if relationType == 2 {
		out += " EXTERNAL FILE '" + strings.ReplaceAll(externalFile, "'", "''") + "'"
	}
	out += " (\n" + strings.Join(lines, ",\n") + "\n)"
	switch relationType {
	case 4:
		out += " ON COMMIT PRESERVE ROWS"
	case 5:
		out += " ON COMMIT DELETE ROWS"
	}
	return out
}

// rowKey is the columns an edit finds a row by, or none. RDB$DB_KEY is no row key: it lasts a transaction.
func (d *DB) rowKey(ctx context.Context, _ string, name string) ([]string, error) {
	condition := ""
	if d.major >= 5 {
		condition = "AND i.RDB$CONDITION_BLR IS NULL"
	}
	var columns []string
	err := d.each(ctx, fmt.Sprintf(rowKeySQL, condition), []any{name}, func(rows *sql.Rows) error {
		var column string
		if err := rows.Scan(&column); err != nil {
			return err
		}
		columns = append(columns, column)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to look up the row key: %w", err)
	}
	return columns, nil
}

// major is a version's first number: 5 of 5.0.4.
func major(version string) int {
	first, _, _ := strings.Cut(version, ".")
	n, _ := strconv.Atoi(first)
	return n
}
