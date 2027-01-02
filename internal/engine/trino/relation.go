package trino

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// columnsSQL reads a relation's columns from the tables Trino's JDBC driver reads them from: the one place that
// has a column's comment beside its type.
const columnsSQL = `
SELECT column_name, ordinal_position, type_name, is_nullable, remarks
FROM system.jdbc.columns
WHERE table_cat = ? AND table_schem = ? AND table_name = ?
ORDER BY ordinal_position`

// defaultsSQL reads the columns' defaults, which system.jdbc.columns leaves empty.
const defaultsSQL = `
SELECT column_name, column_default
FROM %s.information_schema.columns
WHERE table_schema = ? AND table_name = ? AND column_default IS NOT NULL`

// column is one of a relation's columns.
type column struct {
	name, dataType, comment string
	ordinal                 uint32
	nullable                bool
}

func (d *DB) columns(ctx context.Context, schema, name string) ([]column, error) {
	var out []column
	err := d.each(ctx, columnsSQL, []any{d.catalog, schema, name}, func(rows *sql.Rows) error {
		var c column
		var nullable, comment sql.NullString
		if err := rows.Scan(&c.name, &c.ordinal, &c.dataType, &nullable, &comment); err != nil {
			return err
		}
		c.nullable, c.comment = nullable.String != "NO", comment.String
		out = append(out, c)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list columns: %w", err)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: %s.%s", engine.ErrRelationNotFound, schema, name)
	}
	return out, nil
}

func (d *DB) Relation(ctx context.Context, schema, name string) (*dbselectv1.RelationDetails, error) {
	var tableType string
	err := d.db.QueryRowContext(ctx,
		"SELECT table_type FROM "+quote(d.catalog)+".information_schema.tables WHERE table_schema = ? AND table_name = ?", schema, name).
		Scan(&tableType)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: %s.%s", engine.ErrRelationNotFound, schema, name)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to look up the relation: %w", err)
	}
	kind := kindOf(tableType)
	// What follows the columns is told where the connector and the login's rights allow, and left out elsewhere.
	var materialized int
	if d.db.QueryRowContext(ctx, "SELECT count(*) FROM system.metadata.materialized_views WHERE catalog_name = ? AND schema_name = ? AND name = ?",
		d.catalog, schema, name).Scan(&materialized) == nil && materialized > 0 {
		kind = dbselectv1.RelationKind_RELATION_KIND_MATERIALIZED_VIEW
	}
	var comment sql.NullString
	_ = d.db.QueryRowContext(ctx, "SELECT comment FROM system.metadata.table_comments WHERE catalog_name = ? AND schema_name = ? AND table_name = ?",
		d.catalog, schema, name).Scan(&comment)

	rel := d.rel(schema, name)
	r := dbselectv1.RelationDetails_builder{
		Schema:        new(schema),
		Name:          new(name),
		Kind:          kind.Enum(),
		Comment:       new(comment.String),
		EstimatedRows: new(float64(-1)),
	}.Build()
	columns, err := d.columns(ctx, schema, name)
	if err != nil {
		return nil, err
	}
	defaults := map[string]string{}
	if err := d.each(ctx, fmt.Sprintf(defaultsSQL, quote(d.catalog)), []any{schema, name}, func(rows *sql.Rows) error {
		var column, value string
		if err := rows.Scan(&column, &value); err != nil {
			return err
		}
		defaults[column] = value
		return nil
	}); err != nil {
		return nil, fmt.Errorf("failed to list the columns' defaults: %w", err)
	}
	for _, c := range columns {
		r.SetColumns(append(r.GetColumns(), dbselectv1.ColumnDetails_builder{
			Name:         new(c.name),
			Ordinal:      new(c.ordinal),
			DataType:     new(c.dataType),
			Category:     categoryOf(c.dataType).Enum(),
			Nullable:     new(c.nullable),
			DefaultValue: new(defaults[c.name]),
			Comment:      new(c.comment),
		}.Build()))
	}

	show := "SHOW CREATE TABLE "
	switch kind {
	case dbselectv1.RelationKind_RELATION_KIND_VIEW:
		show = "SHOW CREATE VIEW "
	case dbselectv1.RelationKind_RELATION_KIND_MATERIALIZED_VIEW:
		show = "SHOW CREATE MATERIALIZED VIEW "
	}
	var definition string
	if d.db.QueryRowContext(ctx, show+rel).Scan(&definition) == nil {
		r.SetDefinition(definition)
	}
	if kind == dbselectv1.RelationKind_RELATION_KIND_TABLE {
		if rows, ok := d.statistics(ctx, rel, nil); ok {
			r.SetEstimatedRows(rows)
		}
	}
	return r, nil
}

// statistics is the rows the connector's statistics count in a relation or a query, where it keeps any.
func (d *DB) statistics(ctx context.Context, of string, args []any) (float64, bool) {
	var count sql.NullFloat64
	err := d.each(ctx, "SHOW STATS FOR "+of, args, func(rows *sql.Rows) error {
		var columnName, low, high sql.NullString
		var size, distinct, nulls, rowCount sql.NullFloat64
		if err := rows.Scan(&columnName, &size, &distinct, &nulls, &rowCount, &low, &high); err != nil {
			return err
		}
		// The row that names no column is the relation's own.
		if !columnName.Valid {
			count = rowCount
		}
		return nil
	})
	return count.Float64, err == nil && count.Valid
}
