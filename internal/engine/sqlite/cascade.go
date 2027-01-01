package sqlite

import (
	"context"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

// referencingSQL lists the foreign keys that point at a table, a row per column. SQLite names no key: one is its
// table and columns. A key that names no parent column references the parent's primary key, in order.
const referencingSQL = `
SELECT m.name || '(' || (SELECT group_concat(g."from", ', ') FROM pragma_foreign_key_list(m.name) g WHERE g.id = f.id) || ')',
       'main', m.name, f."from",
       COALESCE(f."to", (SELECT p.name FROM pragma_table_info(?1) p WHERE p.pk = f.seq + 1)), f.on_delete
FROM sqlite_master m, pragma_foreign_key_list(m.name) f
WHERE m.type = 'table' AND f."table" = ?1 COLLATE NOCASE
ORDER BY m.name, f.id, f.seq`

// cascader keeps a walk's rows in temporary tables, dropped before its transaction ends.
func (d *DB) cascader(q sqldb.Queryer) engine.Cascader {
	return engine.Cascader{
		Temp: func(t engine.TempTable) string {
			return "CREATE TEMP TABLE " + t.Name + " AS SELECT " + t.Select + " FROM " + t.Rel + " c WHERE 0"
		},
		TempName: func(name string) string { return name },
		DropTemp: func(name string) string { return "DROP TABLE IF EXISTS temp." + name },
		Referencing: func(ctx context.Context, schema, name string) ([]engine.ForeignKey, error) {
			if schema != Schema {
				return nil, nil
			}
			return sqldb.ForeignKeys(ctx, q, referencingSQL, name)
		},
		RecursiveUnion: true,
	}
}
