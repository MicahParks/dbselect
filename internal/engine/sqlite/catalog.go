package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

const (
	relationsSQL = `SELECT name, type FROM main.sqlite_master WHERE type IN ('table', 'view') ORDER BY name`

	// A hidden column of a virtual table is left out, as SELECT * leaves it out. SQLite before 3.36 ends a generated
	// column's type with these words.
	columnsSQL = `
SELECT name, CASE WHEN hidden > 1 AND type LIKE '%generated always' THEN trim(substr(type, 1, length(type) - 16)) ELSE type END,
       "notnull", dflt_value, pk, hidden
FROM pragma_table_xinfo(?, 'main')
WHERE hidden <> 1
ORDER BY cid`
)

var relationKinds = map[string]dbselectv1.RelationKind{
	"table": dbselectv1.RelationKind_RELATION_KIND_TABLE,
	"view":  dbselectv1.RelationKind_RELATION_KIND_VIEW,
}

type columnInfo struct {
	name     string
	declared string
	notNull  bool
	fallback sql.NullString
	// key is the column's place in the primary key, counting from 1, and zero outside it.
	key int
	// generated is 2 for a virtual generated column and 3 for a stored one.
	generated int
	// keeps is a column whose type converts nothing: none, BLOB, or the ANY of a STRICT table.
	keeps bool
}

func (d *DB) columns(ctx context.Context, relation string) ([]columnInfo, error) {
	var out []columnInfo
	err := d.each(ctx, columnsSQL, []any{relation}, func(rows *sql.Rows) error {
		var c columnInfo
		if err := rows.Scan(&c.name, &c.declared, &c.notNull, &c.fallback, &c.key, &c.generated); err != nil {
			return err
		}
		c.keeps = affinity(c.declared) == "none"
		out = append(out, c)
		return nil
	})
	anyType := func(c columnInfo) bool { return strings.EqualFold(c.declared, "any") }
	if err != nil || !slices.ContainsFunc(out, anyType) {
		return out, err
	}
	var text sql.NullString
	err = d.each(ctx, "SELECT sql FROM main.sqlite_master WHERE type = 'table' AND name = ? COLLATE NOCASE", []any{relation}, func(rows *sql.Rows) error {
		return rows.Scan(&text)
	})
	if def, unread := parseDefinition(text.String); unread == nil && def.strict() {
		for i, c := range out {
			out[i].keeps = c.keeps || anyType(c)
		}
	}
	return out, err
}

// Catalog lists the file's own schema. An attached database or a temporary table belongs to the one pooled
// connection that made it, so neither is listed.
func (d *DB) Catalog(ctx context.Context, includeSystem bool) ([]*dbselectv1.Schema, error) {
	schema := dbselectv1.Schema_builder{Name: proto.String(Schema)}.Build()
	err := d.each(ctx, relationsSQL, nil, func(rows *sql.Rows) error {
		var name, kind string
		if err := rows.Scan(&name, &kind); err != nil {
			return err
		}
		if isSystem(name) && !includeSystem {
			return nil
		}
		schema.SetRelations(append(schema.GetRelations(), dbselectv1.Relation_builder{
			Name:          proto.String(name),
			Kind:          relationKinds[kind].Enum(),
			EstimatedRows: proto.Float64(-1),
		}.Build()))
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list relations: %w", err)
	}
	for _, relation := range schema.GetRelations() {
		columns, err := d.columns(ctx, relation.GetName())
		// A view over a table that is gone has no columns to list, and is still a view to show.
		if err != nil && describe(err) == nil {
			return nil, fmt.Errorf("failed to list columns: %w", err)
		}
		for _, c := range columns {
			relation.SetColumns(append(relation.GetColumns(), c.name))
		}
	}
	return []*dbselectv1.Schema{schema}, nil
}

// each runs a catalog query on the pool.
func (d *DB) each(ctx context.Context, query string, args []any, fn func(rows *sql.Rows) error) error {
	return sqldb.Each(ctx, d.db, query, args, fn)
}
