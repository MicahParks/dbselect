package mysql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

const (
	relationSQL = `
SELECT TABLE_TYPE, COALESCE(TABLE_COMMENT, ''), COALESCE(ENGINE, ''),
       COALESCE(DATA_LENGTH, 0), COALESCE(INDEX_LENGTH, 0), COALESCE(TABLE_ROWS, -1)
FROM information_schema.TABLES
WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ?`

	columnsSQL = `
SELECT COLUMN_NAME, ORDINAL_POSITION, COLUMN_TYPE, IS_NULLABLE, COLUMN_DEFAULT, COLUMN_KEY,
       COALESCE(COLUMN_COMMENT, ''), COALESCE(EXTRA, ''), COALESCE(GENERATION_EXPRESSION, '')
FROM information_schema.COLUMNS
WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ?
ORDER BY ORDINAL_POSITION`

	// MariaDB names a check per table and says which; MySQL names it per schema.
	constraintsSQL = `
SELECT tc.CONSTRAINT_NAME, tc.CONSTRAINT_TYPE, COALESCE(kcu.COLUMN_NAME, ''),
       COALESCE(kcu.REFERENCED_TABLE_SCHEMA, ''), COALESCE(kcu.REFERENCED_TABLE_NAME, ''), COALESCE(kcu.REFERENCED_COLUMN_NAME, ''),
       COALESCE(rc.DELETE_RULE, ''), COALESCE(rc.UPDATE_RULE, ''), COALESCE(cc.CHECK_CLAUSE, '')
FROM information_schema.TABLE_CONSTRAINTS tc
LEFT JOIN information_schema.KEY_COLUMN_USAGE kcu
       ON kcu.CONSTRAINT_SCHEMA = tc.CONSTRAINT_SCHEMA AND kcu.CONSTRAINT_NAME = tc.CONSTRAINT_NAME
      AND kcu.TABLE_SCHEMA = tc.TABLE_SCHEMA AND kcu.TABLE_NAME = tc.TABLE_NAME
LEFT JOIN information_schema.REFERENTIAL_CONSTRAINTS rc
       ON rc.CONSTRAINT_SCHEMA = tc.CONSTRAINT_SCHEMA AND rc.CONSTRAINT_NAME = tc.CONSTRAINT_NAME
      AND rc.TABLE_NAME = tc.TABLE_NAME
LEFT JOIN information_schema.CHECK_CONSTRAINTS cc
       ON cc.CONSTRAINT_SCHEMA = tc.CONSTRAINT_SCHEMA AND cc.CONSTRAINT_NAME = tc.CONSTRAINT_NAME%s
WHERE tc.TABLE_SCHEMA = ? AND tc.TABLE_NAME = ?
ORDER BY tc.CONSTRAINT_NAME, kcu.ORDINAL_POSITION`
	mariaDBCheckTable = ` AND cc.TABLE_NAME = tc.TABLE_NAME`

	indexesSQL = `
SELECT INDEX_NAME, NON_UNIQUE, INDEX_TYPE, COALESCE(COLUMN_NAME, '(expression)'), COALESCE(SUB_PART, 0), COALESCE(COLLATION, 'A') = 'D'
FROM information_schema.STATISTICS
WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ?
ORDER BY INDEX_NAME, SEQ_IN_INDEX`

	triggersSQL = `
SELECT TRIGGER_NAME, ACTION_TIMING, EVENT_MANIPULATION, ACTION_STATEMENT
FROM information_schema.TRIGGERS
WHERE EVENT_OBJECT_SCHEMA = ? AND EVENT_OBJECT_TABLE = ?
ORDER BY TRIGGER_NAME`

	// The primary key, else the unique index of fewest columns whose every part is a column that cannot be NULL. A
	// functional part has no column name.
	rowKeySQL = `
SELECT COLUMN_NAME
FROM information_schema.STATISTICS
WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ? AND INDEX_NAME = (
  SELECT INDEX_NAME
  FROM information_schema.STATISTICS
  WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ? AND NON_UNIQUE = 0
  GROUP BY INDEX_NAME
  HAVING SUM(COLUMN_NAME IS NULL OR NULLABLE = 'YES') = 0
  ORDER BY INDEX_NAME = 'PRIMARY' DESC, COUNT(*), INDEX_NAME
  LIMIT 1)
ORDER BY SEQ_IN_INDEX`
)

var constraintKinds = map[string]dbselectv1.ConstraintKind{
	"PRIMARY KEY": dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY,
	"UNIQUE":      dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE,
	"FOREIGN KEY": dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY,
	"CHECK":       dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK,
}

func (d *DB) Relation(ctx context.Context, schema, name string) (*dbselectv1.RelationDetails, error) {
	target := []any{schema, name}
	var tableType, comment, storage string
	var dataLength, indexLength uint64
	var estimate float64
	err := d.db.QueryRowContext(ctx, relationSQL, target...).Scan(&tableType, &comment, &storage, &dataLength, &indexLength, &estimate)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: %s.%s", engine.ErrRelationNotFound, schema, name)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to look up the relation: %w", err)
	}
	kind, ok := relationKinds[tableType]
	if !ok {
		return nil, fmt.Errorf("%w: %s.%s", engine.ErrRelationNotFound, schema, name)
	}
	view := kind == dbselectv1.RelationKind_RELATION_KIND_VIEW
	if view {
		comment = ""
	}
	r := dbselectv1.RelationDetails_builder{
		Schema:         proto.String(schema),
		Name:           proto.String(name),
		Kind:           kind.Enum(),
		Comment:        proto.String(comment),
		Tablespace:     proto.String(storage),
		SizeBytes:      proto.Uint64(dataLength),
		TotalSizeBytes: proto.Uint64(dataLength + indexLength),
		EstimatedRows:  proto.Float64(estimate),
	}.Build()

	err = d.each(ctx, columnsSQL, target, func(rows *sql.Rows) error {
		var columnName, columnType, nullable, key, columnComment, extra, generation string
		var ordinal uint32
		var defaultValue sql.NullString
		if err := rows.Scan(&columnName, &ordinal, &columnType, &nullable, &defaultValue, &key, &columnComment, &extra, &generation); err != nil {
			return err
		}
		c := dbselectv1.ColumnDetails_builder{
			Name:       proto.String(columnName),
			Ordinal:    proto.Uint32(ordinal),
			DataType:   proto.String(d.shown(columnType)),
			Category:   categoryOf(columnType).Enum(),
			Nullable:   proto.Bool(nullable == "YES"),
			PrimaryKey: proto.Bool(key == "PRI"),
			Comment:    proto.String(columnComment),
			EnumLabels: enumLabels(columnType),
		}.Build()
		switch {
		case generation != "":
			c.SetGenerated(d.expression(generation))
		case defaultValue.Valid:
			c.SetDefaultValue(d.defaultOf(defaultValue.String, columnType, extra))
		}
		if strings.Contains(strings.ToLower(extra), "auto_increment") {
			c.SetIdentity("auto_increment")
		}
		r.SetColumns(append(r.GetColumns(), c))
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to describe columns: %w", err)
	}

	checkTable := ""
	if d.info.Engine == dbselectv1.Engine_ENGINE_MARIADB {
		checkTable = mariaDBCheckTable
	}
	var constraint *dbselectv1.Constraint
	onDelete, onUpdate := "", ""
	finish := func() {
		if constraint != nil {
			switch constraint.GetKind() {
			case dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY:
				constraint.SetOnDelete(onDelete)
				constraint.SetOnUpdate(onUpdate)
			case dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK:
				constraint.SetCheck(constraint.GetDefinition())
			}
			if onDelete == "NO ACTION" || onDelete == "RESTRICT" {
				onDelete = ""
			}
			if onUpdate == "RESTRICT" {
				onUpdate = ""
			}
			constraint.SetDefinition(dialect.Constraint(constraint, onDelete) + engine.OnUpdate(onUpdate))
			r.SetConstraints(append(r.GetConstraints(), constraint))
		}
	}
	err = d.each(ctx, fmt.Sprintf(constraintsSQL, checkTable), target, func(rows *sql.Rows) error {
		var constraintName, constraintType, columnName, refSchema, refTable, refColumn, deleteRule, updateRule, check string
		if err := rows.Scan(&constraintName, &constraintType, &columnName, &refSchema, &refTable, &refColumn, &deleteRule, &updateRule, &check); err != nil {
			return err
		}
		if constraint == nil || constraint.GetName() != constraintName {
			finish()
			constraint = dbselectv1.Constraint_builder{
				Name:             proto.String(constraintName),
				Kind:             constraintKinds[constraintType].Enum(),
				ReferencedSchema: proto.String(refSchema),
				ReferencedTable:  proto.String(refTable),
				Definition:       proto.String(d.expression(check)),
			}.Build()
			onDelete, onUpdate = deleteRule, updateRule
		}
		if columnName != "" {
			constraint.SetColumns(append(constraint.GetColumns(), columnName))
		}
		if refColumn != "" {
			constraint.SetReferencedColumns(append(constraint.GetReferencedColumns(), refColumn))
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to describe constraints: %w", err)
	}
	finish()

	var index *dbselectv1.Index
	orders := map[string][]string{}
	err = d.each(ctx, indexesSQL, target, func(rows *sql.Rows) error {
		var indexName, method, columnName string
		var nonUnique, descends bool
		var length int
		if err := rows.Scan(&indexName, &nonUnique, &method, &columnName, &length, &descends); err != nil {
			return err
		}
		if index == nil || index.GetName() != indexName {
			index = dbselectv1.Index_builder{
				Name:    proto.String(indexName),
				Unique:  proto.Bool(!nonUnique),
				Primary: proto.Bool(indexName == "PRIMARY"),
				Method:  proto.String(strings.ToLower(method)),
			}.Build()
			r.SetIndexes(append(r.GetIndexes(), index))
		}
		index.SetColumns(append(index.GetColumns(), columnName))
		order := ""
		// A spatial index reads as one of the first 32 bytes, which no statement says.
		if length > 0 && method != "SPATIAL" {
			order = fmt.Sprintf("(%d)", length)
		}
		if descends {
			order += " DESC"
		}
		orders[indexName] = append(orders[indexName], order)
		if index.GetPrimary() {
			r.SetPrimaryKey(index.GetColumns())
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to describe indexes: %w", err)
	}
	for _, index := range r.GetIndexes() {
		index.SetDefinition(indexDefinition(index, orders[index.GetName()]))
	}

	type trigger struct{ name, timing, event, statement string }
	var triggers []trigger
	err = d.each(ctx, triggersSQL, target, func(rows *sql.Rows) error {
		var t trigger
		if err := rows.Scan(&t.name, &t.timing, &t.event, &t.statement); err != nil {
			return err
		}
		triggers = append(triggers, t)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to describe triggers: %w", err)
	}
	for _, t := range triggers {
		statement, err := d.triggerBody(ctx, schema, t.name, t.statement)
		if err != nil {
			return nil, err
		}
		r.SetTriggers(append(r.GetTriggers(), dbselectv1.Trigger_builder{
			Name:       proto.String(t.name),
			Definition: proto.String(triggerDefinition(schema, name, t.name, t.timing, t.event, statement)),
			Enabled:    proto.Bool(true),
		}.Build()))
	}

	show := "SHOW CREATE TABLE "
	if view {
		show = "SHOW CREATE VIEW "
	}
	created, err := d.ReadAll(ctx, d.db, show+quote(schema, name))
	if err != nil {
		return nil, fmt.Errorf("failed to read the definition: %w", err)
	}
	if len(created.GetRows()) == 1 && len(created.GetRows()[0].GetCells()) > 1 {
		r.SetDefinition(created.GetRows()[0].GetCells()[1].GetText() + ";")
	}
	if view {
		var query, check, security string
		if err := d.db.QueryRowContext(ctx, viewSQL, schema, name).Scan(&query, &check, &security); err != nil {
			return nil, fmt.Errorf("failed to read the view's query: %w", err)
		}
		r.SetViewQuery(query)
		r.SetOptions(viewOptionsOf(algorithmOf(r.GetDefinition()), security, check))
	} else {
		beyond(r)
	}
	key, err := d.rowKey(ctx, schema, name)
	if err != nil {
		return nil, err
	}
	r.SetRowKey(key)
	engine.CheckColumns(r, sqlsplit.MySQL)
	return r, nil
}

// printed is what MySQL's information_schema writes for a character of an expression's text.
var printed = strings.NewReplacer(`\\`, `\`, `\'`, `'`, `\n`, "\n", `\r`, "\r", `\0`, "\x00")

// expression is an expression of the information_schema as the server takes it back. MySQL's is escaped once more
// than SQL is, _utf8mb4\'a\' for _utf8mb4'a'; MariaDB's is not.
func (d *DB) expression(text string) string {
	if d.info.Engine == dbselectv1.Engine_ENGINE_MARIADB {
		return d.shown(text)
	}
	return d.shown(printed.Replace(text))
}

// currentTime is a default MySQL takes without the parentheses of an expression.
var currentTime = regexp.MustCompile(`(?i)^(current_timestamp|now|localtime|localtimestamp|current_date|current_time)(\(\d*\))?$`)

// defaultOf is a column's default as an expression the server takes back. MySQL's information_schema writes a
// literal's value bare, and an expression's text without its parentheses; MariaDB's writes the expression.
func (d *DB) defaultOf(value, columnType, extra string) string {
	switch {
	case d.info.Engine == dbselectv1.Engine_ENGINE_MARIADB:
		return d.shown(value)
	case strings.Contains(strings.ToUpper(extra), "DEFAULT_GENERATED"):
		if currentTime.MatchString(value) {
			return value
		}
		return "(" + d.expression(value) + ")"
	case strings.HasPrefix(value, "b'") || strings.HasPrefix(value, "0x"):
		return value
	}
	switch categoryOf(columnType) {
	case dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER, dbselectv1.TypeCategory_TYPE_CATEGORY_BOOL:
		return value
	}
	return d.literal(value)
}

// rowKey is the columns an edit finds a row by, or none.
func (d *DB) rowKey(ctx context.Context, schema, name string) ([]string, error) {
	var columns []string
	err := d.each(ctx, rowKeySQL, []any{schema, name, schema, name}, func(rows *sql.Rows) error {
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

// enumLabels reads the labels out of a column type such as enum('a','it”s','c:\\d'), as a server writes it whatever its
// sql_mode.
func enumLabels(columnType string) []string {
	lower := strings.ToLower(columnType)
	if !strings.HasPrefix(lower, "enum(") && !strings.HasPrefix(lower, "set(") {
		return nil
	}
	list := columnType[strings.Index(columnType, "(")+1:]
	var labels []string
	for {
		start := strings.Index(list, "'")
		if start < 0 {
			return labels
		}
		list = list[start+1:]
		var label strings.Builder
		for {
			end := strings.Index(list, "'")
			if end < 0 {
				return labels
			}
			label.WriteString(list[:end])
			list = list[end+1:]
			if !strings.HasPrefix(list, "'") {
				break
			}
			label.WriteString("'")
			list = list[1:]
		}
		labels = append(labels, printed.Replace(label.String()))
	}
}

// indexDefinition is the index as a table's definition has it, orders what follows each of its columns.
func indexDefinition(i *dbselectv1.Index, orders []string) string {
	parts := make([]string, len(i.GetColumns()))
	for n, c := range i.GetColumns() {
		parts[n] = quote(c) + orders[n]
	}
	columns := "(" + strings.Join(parts, ", ") + ") USING " + strings.ToUpper(i.GetMethod())
	switch {
	case i.GetPrimary():
		return "PRIMARY KEY " + columns
	case i.GetUnique():
		return "UNIQUE KEY " + quote(i.GetName()) + " " + columns
	}
	return "KEY " + quote(i.GetName()) + " " + columns
}
