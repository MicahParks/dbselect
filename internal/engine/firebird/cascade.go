package firebird

import (
	"context"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

// referencingSQL lists the foreign keys that point at a table, a row per column, filed under PUBLIC as the catalog
// files a database's tables: a key's referenced column is the one at its position in the key it references.
const referencingSQL = `
SELECT TRIM(rc.RDB$CONSTRAINT_NAME), '` + publicSchema + `', TRIM(rc.RDB$RELATION_NAME), TRIM(s.RDB$FIELD_NAME),
       TRIM(us.RDB$FIELD_NAME), TRIM(ref.RDB$DELETE_RULE)
FROM RDB$REF_CONSTRAINTS ref
JOIN RDB$RELATION_CONSTRAINTS rc ON rc.RDB$CONSTRAINT_NAME = ref.RDB$CONSTRAINT_NAME
JOIN RDB$RELATION_CONSTRAINTS uq ON uq.RDB$CONSTRAINT_NAME = ref.RDB$CONST_NAME_UQ
JOIN RDB$INDEX_SEGMENTS s ON s.RDB$INDEX_NAME = rc.RDB$INDEX_NAME
JOIN RDB$INDEX_SEGMENTS us ON us.RDB$INDEX_NAME = uq.RDB$INDEX_NAME AND us.RDB$FIELD_POSITION = s.RDB$FIELD_POSITION
WHERE uq.RDB$RELATION_NAME = ?
ORDER BY rc.RDB$RELATION_NAME, rc.RDB$CONSTRAINT_NAME, s.RDB$FIELD_POSITION`

// Bounds of a statement of the cascade walk: Firebird 5 takes 32,767 parameters and 10 MB of text (tried
// 2026-11-26), Firebird 4 and before an IN list of 1,500 values at most (their documentation).
const (
	cascadeParams = 1500
	cascadeLength = 10 << 20
)

// cascader keeps the walk's rows in Go: Firebird 5 reads no table, a global temporary one included, in the
// transaction that made it (tried 2026-11-20). Firebird checks a foreign key at each row, so rows that reference
// each other go deepest first, which the kept walk does wherever a table's keys reach it.
func (d *DB) cascader(q sqldb.Queryer) engine.Cascader {
	return engine.Cascader{
		Kept: &engine.Kept{Params: cascadeParams, Length: cascadeLength},
		Referencing: func(ctx context.Context, _, name string) ([]engine.ForeignKey, error) {
			return sqldb.ForeignKeys(ctx, q, referencingSQL, name)
		},
	}
}

func (d *DB) PreviewDelete(ctx context.Context, schema, name string, keys []*dbselectv1.RowKey) ([]*dbselectv1.DependentRows, error) {
	return d.runner.PreviewDelete(ctx, schema, name, keys)
}

func (d *DB) ApplyCascade(ctx context.Context, schema, name string, c engine.Changes) (uint64, []string, []*dbselectv1.DependentRows, error) {
	return d.runner.ApplyCascade(ctx, schema, name, c)
}
