package sqlite

import (
	"context"
	"database/sql"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

const diagramColumnsSQL = `
SELECT m.name, c.name,
       CASE WHEN c.hidden > 1 AND c.type LIKE '%generated always' THEN trim(substr(c.type, 1, length(c.type) - 16)) ELSE c.type END,
       CASE WHEN c."notnull" = 0 THEN 1 ELSE 0 END, CASE WHEN c.pk > 0 THEN 1 ELSE 0 END
FROM main.sqlite_master m, pragma_table_xinfo(m.name, 'main') c
WHERE m.type = 'table' AND m.name NOT LIKE 'sqlite\_%' ESCAPE '\' AND c.hidden <> 1
ORDER BY m.name, c.cid`

// A key's id tells it from the table's others, since SQLite names none; a key to the primary key names no column, so
// its columns are the referenced table's key in order.
const diagramKeysSQL = `
SELECT CAST(f.id AS TEXT), m.name, f."from", 'main', f."table",
       COALESCE(f."to", (SELECT p.name FROM pragma_table_info(f."table", 'main') p WHERE p.pk = f.seq + 1), '')
FROM main.sqlite_master m, pragma_foreign_key_list(m.name, 'main') f
WHERE m.type = 'table'
ORDER BY m.name, f.id, f.seq`

const diagramTablesSQL = `SELECT name, COALESCE(sql, '') FROM main.sqlite_master WHERE type = 'table'`

var _ engine.SchemaDiagrammer = (*DB)(nil)

// SchemaDiagram reads the file's tables and foreign keys through the table pragmas: main is its one schema.
func (d *DB) SchemaDiagram(ctx context.Context, schema string) (*dbselectv1.SchemaDiagram, error) {
	if schema != Schema {
		return dbselectv1.SchemaDiagram_builder{}.Build(), nil
	}
	columns, err := sqldb.DiagramColumns(ctx, d.db, diagramColumnsSQL)
	if err != nil {
		return nil, err
	}
	keys, err := sqldb.DiagramKeys(ctx, d.db, diagramKeysSQL)
	if err != nil {
		return nil, err
	}
	// A key is named as Relation names it: by its definition, else as PostgreSQL would name it.
	names := map[string]func(references string, columns []string) string{}
	err = d.each(ctx, diagramTablesSQL, nil, func(rows *sql.Rows) error {
		var name, text string
		if err := rows.Scan(&name, &text); err != nil {
			return err
		}
		def, err := parseDefinition(text)
		if err != nil {
			def = &definition{}
		}
		def.label(name)
		names[name] = def.foreignKeyNames()
		return nil
	})
	if err != nil {
		return nil, err
	}
	for i, key := range keys {
		keys[i].Name = ""
		if named, ok := names[key.Table]; ok {
			keys[i].Name = named(key.RefTable, key.Columns)
		}
	}
	return engine.BuildDiagram(schema, columns, keys), nil
}
