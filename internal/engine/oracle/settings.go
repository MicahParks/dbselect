package oracle

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strconv"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// indexSettings are an index's settings beside its definition, a line for each, as CREATE INDEX takes them: none that is
// what Oracle would give it. The partitions of one that is not divided as its table is are not among them.
const indexSettings = `CASE WHEN i.index_type LIKE '%NORMAL%' OR i.index_type LIKE '%BITMAP%' THEN
         CASE WHEN EXISTS (SELECT 1 FROM sys.all_part_indexes p WHERE p.owner = i.owner AND p.index_name = i.index_name AND p.locality = 'LOCAL') THEN 'LOCAL' || CHR(10) END ||
         CASE WHEN i.visibility = 'INVISIBLE' THEN 'INVISIBLE' || CHR(10) END ||
         CASE WHEN i.compression = 'ENABLED' THEN 'COMPRESS ' || i.prefix_length || CHR(10) WHEN i.compression LIKE 'ADVANCED%' THEN 'COMPRESS ' || i.compression || CHR(10) END ||
         CASE WHEN i.logging = 'NO' AND i.temporary = 'N' THEN 'NOLOGGING' || CHR(10) END ||
         CASE WHEN TRIM(i.degree) = 'DEFAULT' THEN 'PARALLEL' || CHR(10) WHEN TRIM(i.degree) NOT IN ('0', '1') THEN 'PARALLEL ' || TRIM(i.degree) || CHR(10) END ||
         CASE WHEN i.temporary = 'N' AND i.tablespace_name <> COALESCE((SELECT u.default_tablespace FROM sys.user_users u WHERE u.username = i.owner),
                   (SELECT t.tablespace_name FROM sys.all_tables t WHERE t.owner = i.table_owner AND t.table_name = i.table_name))
              THEN 'TABLESPACE "' || i.tablespace_name || '"' END END`

const (
	unseen     = "INVISIBLE"
	asItsTable = "LOCAL"
)

// indexClauses are the settings of an index that the one in its place can have. unique is one that refuses a value it
// has, and key one that a constraint makes.
func indexClauses(was *dbselectv1.Index, columns []string, unique, key bool) []string {
	var out []string
	for _, s := range was.GetSettings() {
		prefix, compressed := strings.CutPrefix(s, "COMPRESS ")
		n, err := strconv.Atoi(prefix)
		switch {
		case s == asItsTable && unique && !(was.GetUnique() && !slices.ContainsFunc(was.GetColumns(), func(c string) bool { return !slices.Contains(columns, c) })):
			// Each partition of a unique one needs the columns that divide the table.
			continue
		case compressed && err == nil:
			most := len(columns)
			if unique {
				most--
			}
			if most < 1 {
				continue
			}
			s = "COMPRESS " + strconv.Itoa(min(n, most))
		case key && strings.HasPrefix(s, "PARALLEL"):
			continue
		}
		out = append(out, s)
	}
	return out
}

// indexLoses says what an index made again on columns can't have of the one it replaces.
func (d *DB) indexLoses(ctx context.Context, schema string, was *dbselectv1.Index, columns []string, unique bool) ([]string, error) {
	if was == nil {
		return nil, nil
	}
	if slices.Contains(was.GetSettings(), asItsTable) && !slices.Contains(indexClauses(was, columns, unique, false), asItsTable) {
		return []string{"The index " + was.GetName() + " is made again without its partitions: a unique index can be divided as its table is only where it has the columns that divide the table."}, nil
	}
	if d.plan != nil {
		return nil, nil
	}
	var own int
	if err := d.one(ctx, "SELECT COUNT(*) FROM sys.all_part_indexes p WHERE p.owner = :1 AND p.index_name = :2 AND p.locality = 'GLOBAL'", schema, was.GetName()).Scan(&own); err != nil {
		return nil, fmt.Errorf("failed to read the index's partitions: %w", err)
	}
	if own == 0 {
		return nil, nil
	}
	return []string{"The index " + was.GetName() + " is made again without its partitions, which are its own and not its table's."}, nil
}

// degree is what gives a key's index the parallelism of the one it replaces, which no constraint's clause takes.
func degree(was *dbselectv1.Index) string {
	i := slices.IndexFunc(was.GetSettings(), func(s string) bool { return strings.HasPrefix(s, "PARALLEL") })
	if i < 0 {
		return ""
	}
	return was.GetSettings()[i]
}

const namedIndexSQL = `SELECT MAX(c.index_name) FROM sys.all_constraints c
WHERE c.owner = :1 AND c.table_name = :2 AND c.constraint_name = :3 AND NVL(c.index_owner, c.owner) = c.owner`

// keyIndex is the index that goes with a key, and nil where it has none. One of another name than the key's is known
// only where the database is there to ask.
func (d *DB) keyIndex(ctx context.Context, schema, table, key string) (*dbselectv1.Index, error) {
	indexes := d.plan.Relation(table).GetIndexes()
	if d.plan == nil {
		var err error
		if indexes, err = d.indexes(ctx, schema, table, []any{schema, table}); err != nil {
			return nil, fmt.Errorf("failed to read the key's index: %w", err)
		}
		var index sql.NullString
		if err := d.one(ctx, namedIndexSQL, schema, table, key).Scan(&index); err != nil {
			return nil, fmt.Errorf("failed to read the key's index: %w", err)
		}
		if index.Valid && index.String != key {
			alone, err := d.servesAlone(ctx, schema, table, key)
			if err != nil || !alone {
				return nil, err
			}
			key = index.String
		}
	}
	i := slices.IndexFunc(indexes, func(i *dbselectv1.Index) bool { return i.GetName() == key })
	if i < 0 {
		return nil, nil
	}
	return indexes[i], nil
}

// usingIndex is what makes a key, with the settings of the index it replaces.
func usingIndex(add string, was *dbselectv1.Index, c *dbselectv1.ConstraintSpec) string {
	settings := indexClauses(was, c.GetColumns(), true, true)
	_, state := divided(c.GetBeyond())
	if len(settings) == 0 || !isKey(c.GetKind()) || strings.HasPrefix(state, "DISABLE") {
		return add
	}
	if state != "" {
		add = strings.TrimSuffix(add, " "+state)
		state = " " + state
	}
	return add + " USING INDEX " + strings.Join(settings, " ") + state
}
