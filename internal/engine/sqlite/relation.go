package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

const (
	relationSQL = `
SELECT m.type, COALESCE(m.sql, ''), COALESCE(l.wr, 0), COALESCE(l.type, '')
FROM main.sqlite_master m
LEFT JOIN pragma_table_list l ON l.schema = 'main' AND l.name = m.name
WHERE m.name = ? AND m.type IN ('table', 'view')`

	// SQLite lists its tables from 3.37.
	olderRelationSQL = `
SELECT type, COALESCE(sql, ''), 0, CASE WHEN type = 'table' AND sql LIKE 'CREATE VIRTUAL %' THEN 'virtual' ELSE type END
FROM main.sqlite_master
WHERE name = ? AND type IN ('table', 'view')`

	foreignKeysSQL = `
SELECT id, "table", "from", COALESCE("to", ''), on_delete, on_update
FROM pragma_foreign_key_list(?, 'main')
ORDER BY id, seq`

	// A column with no name is an expression.
	indexesSQL = `
SELECT l.name, l."unique", l.origin, COALESCE(i.name, '(expression)'), COALESCE(m.sql, '')
FROM pragma_index_list(?, 'main') l
JOIN pragma_index_info(l.name, 'main') i
LEFT JOIN main.sqlite_master m ON m.type = 'index' AND m.name = l.name
ORDER BY l.name, i.seqno`

	// A part that is not a column has a cid below zero: -2 for an expression, -1 for the row id.
	uniqueIndexesSQL = `
SELECT l.name, i.cid, COALESCE(i.name, '')
FROM pragma_index_list(?, 'main') l
JOIN pragma_index_info(l.name, 'main') i
WHERE l."unique" AND NOT l.partial
ORDER BY l.name, i.seqno`

	triggersSQL = `
SELECT name, COALESCE(sql, '')
FROM main.sqlite_master
WHERE type = 'trigger' AND tbl_name = ? COLLATE NOCASE
ORDER BY name`
)

func notFound(schema, name string) error {
	return fmt.Errorf("%w: %s.%s", engine.ErrRelationNotFound, schema, name)
}

// rowIDNames are what SQLite calls a row id by. A column of one of these names is that column, not the row id.
var rowIDNames = []string{"rowid", "oid", "_rowid_"}

type relationRow struct {
	kind         string
	definition   string
	withoutRowID bool
	// rowID is an ordinary table with a row id: not a view, a virtual table, or a table WITHOUT ROWID.
	rowID bool
}

func (d *DB) lookup(ctx context.Context, schema, name string) (relationRow, error) {
	if schema != Schema {
		return relationRow{}, notFound(schema, name)
	}
	var r relationRow
	var listed string
	query := relationSQL
	if d.minor < 37 {
		query = olderRelationSQL
	}
	err := d.db.QueryRowContext(ctx, query, name).Scan(&r.kind, &r.definition, &r.withoutRowID, &listed)
	if errors.Is(err, sql.ErrNoRows) {
		return relationRow{}, notFound(schema, name)
	}
	if err != nil {
		return relationRow{}, fmt.Errorf("failed to look up the relation: %w", err)
	}
	if def, err := parseDefinition(r.definition); d.minor < 37 && err == nil {
		r.withoutRowID = listed == "table" && def.withoutRowID()
	}
	r.rowID = listed == "table" && !r.withoutRowID
	return r, nil
}

func (d *DB) Relation(ctx context.Context, schema, name string) (*dbselectv1.RelationDetails, error) {
	found, err := d.lookup(ctx, schema, name)
	if err != nil {
		return nil, err
	}
	r := dbselectv1.RelationDetails_builder{
		Schema:        proto.String(schema),
		Name:          proto.String(name),
		Kind:          relationKinds[found.kind].Enum(),
		EstimatedRows: proto.Float64(-1),
		Definition:    proto.String(found.definition + ";"),
	}.Build()
	if found.kind == "view" {
		r.SetViewQuery(viewQuery(found.definition))
		r.SetViewColumns(viewColumns(found.definition))
	}

	columns, err := d.columns(ctx, name)
	if err != nil {
		return nil, fmt.Errorf("failed to describe columns: %w", err)
	}
	key := primaryKey(columns)
	r.SetPrimaryKey(key)
	rowKey, err := d.keyOf(ctx, name, columns, found.rowID)
	if err != nil {
		return nil, err
	}
	r.SetRowKey(rowKey)
	def, err := parseDefinition(found.definition)
	if err == nil && found.kind != "view" {
		r.SetOptions(def.options())
	}
	// An INTEGER PRIMARY KEY is the row's id: left out of an insert, SQLite assigns it.
	rowID := ""
	if len(key) == 1 && !found.withoutRowID {
		rowID = key[0]
	}
	for i, c := range columns {
		detail := dbselectv1.ColumnDetails_builder{
			Name:       proto.String(c.name),
			Ordinal:    proto.Uint32(uint32(i + 1)),
			DataType:   proto.String(c.declared),
			Category:   categoryOf(c.declared).Enum(),
			Nullable:   proto.Bool(!c.notNull),
			PrimaryKey: proto.Bool(c.key > 0),
		}.Build()
		switch {
		case c.generated == 2:
			detail.SetGenerated("virtual")
		case c.generated == 3:
			detail.SetGenerated("stored")
		case c.fallback.Valid:
			detail.SetDefaultValue(c.fallback.String)
		case c.name == rowID && strings.EqualFold(c.declared, "INTEGER"):
			detail.SetIdentity("rowid")
		}
		if def != nil {
			def.describe(detail)
		}
		r.SetColumns(append(r.GetColumns(), detail))
	}

	origins, err := d.indexes(ctx, r)
	if err != nil {
		return nil, fmt.Errorf("failed to describe indexes: %w", err)
	}
	if err := d.constraints(ctx, r, origins, found.definition); err != nil {
		return nil, fmt.Errorf("failed to describe constraints: %w", err)
	}
	err = d.each(ctx, triggersSQL, []any{name}, func(rows *sql.Rows) error {
		var triggerName, body string
		if err := rows.Scan(&triggerName, &body); err != nil {
			return err
		}
		r.SetTriggers(append(r.GetTriggers(), dbselectv1.Trigger_builder{
			Name:       proto.String(triggerName),
			Definition: proto.String(body),
			Enabled:    proto.Bool(true),
		}.Build()))
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to describe triggers: %w", err)
	}
	return r, nil
}

// indexes describes the relation's indexes and returns where each came from: c for CREATE INDEX, u for a UNIQUE
// constraint, pk for a primary key.
func (d *DB) indexes(ctx context.Context, r *dbselectv1.RelationDetails) (map[string]string, error) {
	var index *dbselectv1.Index
	origins := map[string]string{}
	err := d.each(ctx, indexesSQL, []any{r.GetName()}, func(rows *sql.Rows) error {
		var indexName, origin, columnName, created string
		var unique bool
		if err := rows.Scan(&indexName, &unique, &origin, &columnName, &created); err != nil {
			return err
		}
		if index == nil || index.GetName() != indexName {
			index = dbselectv1.Index_builder{
				Name:       proto.String(indexName),
				Unique:     proto.Bool(unique),
				Primary:    proto.Bool(origin == "pk"),
				Method:     proto.String("btree"),
				Definition: proto.String(created),
			}.Build()
			origins[indexName] = origin
			r.SetIndexes(append(r.GetIndexes(), index))
		}
		index.SetColumns(append(index.GetColumns(), columnName))
		return nil
	})
	if err != nil {
		return nil, err
	}
	// The index behind a constraint was never written as a statement, so it is shown as the constraint.
	for _, index := range r.GetIndexes() {
		switch origins[index.GetName()] {
		case "pk":
			index.SetDefinition("PRIMARY KEY (" + dialect.Columns(index.GetColumns()) + ")")
		case "u":
			index.SetDefinition("UNIQUE (" + dialect.Columns(index.GetColumns()) + ")")
		}
	}
	return origins, nil
}

// constraints lists the keys, the foreign keys, and the checks. SQLite keeps no name for a constraint: each is
// listed under the name its definition writes, else a key under its index's name and a key without an index, a
// foreign key, and a check under the one PostgreSQL would give it (definition.label). A definition this package cannot
// read lists no check, and its foreign keys and a key without an index under no name.
func (d *DB) constraints(ctx context.Context, r *dbselectv1.RelationDetails, origins map[string]string, text string) error {
	add := func(c *dbselectv1.Constraint, onDelete string) {
		definition := dialect.Constraint(c, onDelete) + engine.OnUpdate(c.GetOnUpdate())
		if c.GetBeyond() != "" {
			definition, _ = withClauses(definition, c.GetBeyond())
		}
		c.SetDefinition(definition)
		r.SetConstraints(append(r.GetConstraints(), c))
	}
	def, err := parseDefinition(text)
	if err != nil {
		def = &definition{}
	}
	def.label(r.GetName())
	keyed := false
	for _, index := range r.GetIndexes() {
		kind, clauses := dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE, uniqueClause
		switch origins[index.GetName()] {
		case "pk":
			kind, clauses = dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY, primaryKeyClause
			keyed = true
		case "u":
		default:
			continue
		}
		// A key its definition names is listed by that name, and so is its index, as PostgreSQL names a key's.
		beyond := ""
		for _, c := range def.constraints(clauses) {
			if clauses == primaryKeyClause || slices.EqualFunc(c.columns, index.GetColumns(), strings.EqualFold) {
				beyond = def.beyond(c)
				if c.name != "" {
					index.SetName(c.name)
				}
				break
			}
		}
		add(dbselectv1.Constraint_builder{
			Name:    proto.String(index.GetName()),
			Kind:    kind.Enum(),
			Columns: index.GetColumns(),
			Beyond:  proto.String(beyond),
		}.Build(), "")
	}
	if !keyed && len(r.GetPrimaryKey()) > 0 {
		key := dbselectv1.Constraint_builder{
			Kind:    dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY.Enum(),
			Columns: r.GetPrimaryKey(),
		}.Build()
		if keys := def.constraints(primaryKeyClause); len(keys) > 0 {
			key.SetName(keys[0].label)
			key.SetBeyond(def.beyond(keys[0]))
		}
		add(key, "")
	}

	var foreign []*dbselectv1.Constraint
	var onDelete []string
	current := -1
	err = d.each(ctx, foreignKeysSQL, []any{r.GetName()}, func(rows *sql.Rows) error {
		var id int
		var table, from, to, action, onUpdate string
		if err := rows.Scan(&id, &table, &from, &to, &action, &onUpdate); err != nil {
			return err
		}
		if id != current {
			current = id
			foreign = append(foreign, dbselectv1.Constraint_builder{
				Kind:             dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY.Enum(),
				ReferencedSchema: proto.String(Schema),
				ReferencedTable:  proto.String(table),
				OnDelete:         proto.String(action),
				OnUpdate:         proto.String(onUpdate),
			}.Build())
			if action == "NO ACTION" {
				action = ""
			}
			onDelete = append(onDelete, action)
		}
		c := foreign[len(foreign)-1]
		c.SetColumns(append(c.GetColumns(), from))
		if to != "" {
			c.SetReferencedColumns(append(c.GetReferencedColumns(), to))
		}
		return nil
	})
	if err != nil {
		return err
	}
	written := def.foreignKeysWritten()
	for i, c := range foreign {
		// A foreign key that names no columns points at the other table's primary key.
		if len(c.GetReferencedColumns()) == 0 {
			columns, err := d.columns(ctx, c.GetReferencedTable())
			if err != nil && describe(err) == nil {
				return err
			}
			c.SetReferencedColumns(primaryKey(columns))
		}
		if clause := written(c.GetReferencedTable(), c.GetColumns()); clause != nil {
			c.SetName(clause.label)
			c.SetBeyond(def.beyond(clause))
		}
		add(c, onDelete[i])
	}
	for _, c := range def.constraints(checkClause) {
		add(dbselectv1.Constraint_builder{
			Name:       proto.String(c.label),
			Kind:       dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK.Enum(),
			Columns:    c.columns,
			Definition: proto.String(c.check),
			Check:      proto.String(c.check),
		}.Build(), "")
	}
	engine.CheckColumns(r, sqlsplit.SQLite)
	return nil
}

// primaryKey is the columns of the key, in the key's order.
func primaryKey(columns []columnInfo) []string {
	var keyed []columnInfo
	for _, c := range columns {
		if c.key > 0 {
			keyed = append(keyed, c)
		}
	}
	slices.SortFunc(keyed, func(a, b columnInfo) int { return a.key - b.key })
	names := make([]string, len(keyed))
	for i, c := range keyed {
		names[i] = c.name
	}
	return names
}

// keyed is a relation's columns and the columns an edit finds a row by, or none.
func (d *DB) keyed(ctx context.Context, schema, name string) ([]columnInfo, []string, error) {
	found, err := d.lookup(ctx, schema, name)
	if err != nil {
		return nil, nil, err
	}
	columns, err := d.columns(ctx, name)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to describe columns: %w", err)
	}
	key, err := d.keyOf(ctx, name, columns, found.rowID)
	return columns, key, err
}

// keyOf is the primary key, else the unique index of fewest columns, none of which takes NULL, else the row id under a
// name no column has.
func (d *DB) keyOf(ctx context.Context, name string, columns []columnInfo, rowID bool) ([]string, error) {
	if key := primaryKey(columns); len(key) > 0 {
		return key, nil
	}
	notNull := make(map[string]bool, len(columns))
	for _, c := range columns {
		notNull[c.name] = c.notNull
	}
	var indexes []string
	parts := map[string][]string{}
	usable := map[string]bool{}
	err := d.each(ctx, uniqueIndexesSQL, []any{name}, func(rows *sql.Rows) error {
		var index, column string
		var cid int
		if err := rows.Scan(&index, &cid, &column); err != nil {
			return err
		}
		if _, seen := parts[index]; !seen {
			indexes = append(indexes, index)
			usable[index] = true
		}
		usable[index] = usable[index] && cid >= 0 && notNull[column]
		parts[index] = append(parts[index], column)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to look up the row key: %w", err)
	}
	var key []string
	for _, index := range indexes {
		if usable[index] && (key == nil || len(parts[index]) < len(key)) {
			key = parts[index]
		}
	}
	if key != nil || !rowID {
		return key, nil
	}
	for _, alias := range rowIDNames {
		if !slices.ContainsFunc(columns, func(c columnInfo) bool { return strings.EqualFold(c.name, alias) }) {
			return []string{alias}, nil
		}
	}
	return nil, nil
}
