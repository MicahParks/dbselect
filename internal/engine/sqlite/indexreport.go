package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

var _ engine.IndexReporter = (*DB)(nil)

const (
	// reportIndexesSQL is each index with a row per part of its key. A part with no name is an expression, whose text is
	// in the index's own statement alone.
	reportIndexesSQL = `
SELECT m.name, l.name, l."unique", l.origin, l.partial, COALESCE(x.name, ''), x."desc", x.coll, COALESCE(s.sql, '')
FROM main.sqlite_master m
JOIN pragma_index_list(m.name, 'main') l
JOIN pragma_index_xinfo(l.name, 'main') x
LEFT JOIN main.sqlite_master s ON s.type = 'index' AND s.name = l.name
WHERE m.type = 'table' AND x.key = 1
ORDER BY m.name, l.name, x.seqno`

	reportTablesSQL = `
SELECT name FROM main.sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite\_%' ESCAPE '\'`

	// reportKeysSQL is each foreign key with a row per column, less one on a table's row id, which the table is
	// already sorted by.
	reportKeysSQL = `
SELECT 'main', m.name, CAST(f.id AS TEXT), f."from", 'main', f."table"
FROM main.sqlite_master m, pragma_foreign_key_list(m.name, 'main') f
WHERE m.type = 'table'
  AND NOT EXISTS (SELECT 1 FROM pragma_table_info(m.name, 'main') c
                  WHERE c.name = f."from" COLLATE NOCASE AND c.pk = 1 AND c.type = 'INTEGER' COLLATE NOCASE
                    AND NOT EXISTS (SELECT 1 FROM pragma_index_list(m.name, 'main') l WHERE l.origin = 'pk'))
ORDER BY m.name, f.id, f.seq`
)

// IndexFacts reads the file's schema. SQLite counts nothing, so no index is called unused and no size is known: only
// reading the whole file would tell it.
func (d *DB) IndexFacts(ctx context.Context, schemas []string, step func(dbselectv1.IndexReportStep)) (*engine.IndexFacts, error) {
	f := &engine.IndexFacts{ReadTime: time.Now(), Tables: map[engine.TableName]*engine.TableFact{}}
	step(dbselectv1.IndexReportStep_INDEX_REPORT_STEP_INDEXES)
	err := d.each(ctx, reportTablesSQL, nil, func(rows *sql.Rows) error {
		t := &engine.TableFact{Schema: Schema}
		if err := rows.Scan(&t.Name); err != nil {
			return err
		}
		f.Tables[engine.TableName{Schema: Schema, Name: t.Name}] = t
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to read the tables: %w", err)
	}
	var expressions []string
	err = d.each(ctx, reportIndexesSQL, nil, func(rows *sql.Rows) error {
		x := &engine.IndexFact{Schema: Schema, Method: "btree", Shape: engine.IndexOrdered}
		var part engine.IndexPart
		var origin, collation, text string
		var partial, descending bool
		if err := rows.Scan(&x.Table, &x.Name, &x.Unique, &origin, &partial, &part.Column, &descending, &collation, &text); err != nil {
			return err
		}
		if last := len(f.Indexes) - 1; last >= 0 && f.Indexes[last].Name == x.Name {
			x = f.Indexes[last]
		} else {
			switch origin {
			case "pk":
				x.Owner = "the primary key"
			case "u":
				x.Owner = "a unique constraint"
			}
			expressions = nil
			if text != "" {
				x.Definition = strings.TrimSuffix(strings.TrimSpace(text), ";") + ";"
				expressions, x.Filter = indexParts(text)
			}
			if partial && x.Filter == "" {
				x.Filter = text
			}
			f.Indexes = append(f.Indexes, x)
		}
		if descending {
			part.Order = "DESC"
		}
		if collation != "BINARY" {
			part.Class = "COLLATE " + collation
		}
		if at := len(x.Keys); part.Column == "" {
			if part.Expression = text; at < len(expressions) {
				part.Expression = expressions[at]
			}
		}
		x.Keys = append(x.Keys, part)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to read the indexes: %w", err)
	}
	step(dbselectv1.IndexReportStep_INDEX_REPORT_STEP_FOREIGN_KEYS)
	if f.Keys, err = sqldb.ReportKeys(ctx, d.db, reportKeysSQL); err != nil {
		return nil, fmt.Errorf("failed to read the foreign keys: %w", err)
	}
	for i, k := range f.Keys {
		// SQLite names none, and its number means nothing to a reader.
		f.Keys[i].Name = k.Table + "(" + strings.Join(k.Columns, ", ") + ")"
	}
	return f, nil
}

// indexParts splits a CREATE INDEX into its key's parts and its condition, whitespace and comments aside.
func indexParts(text string) (parts []string, filter string) {
	tokens, err := tokenize(text)
	if err != nil {
		return nil, ""
	}
	depth, from := 0, 0
	for i, t := range tokens {
		switch {
		case t.text == "(":
			if depth++; depth == 1 && parts == nil {
				from = i + 1
			}
		case t.text == ")":
			if depth--; depth == 0 && from > 0 {
				parts, from = append(parts, joined(tokens[from:i])), 0
			}
		case t.text == "," && depth == 1 && from > 0:
			parts, from = append(parts, joined(tokens[from:i])), i+1
		case t.is("WHERE") && depth == 0:
			return parts, joined(tokens[i+1:])
		}
	}
	return parts, ""
}

func joined(tokens []token) string {
	words := make([]string, len(tokens))
	for i, t := range tokens {
		words[i] = t.text
	}
	return strings.Join(words, " ")
}

// DefineIndexes has nothing to add: SQLite keeps the statement that made an index, and none for a constraint's.
func (*DB) DefineIndexes(context.Context, []*engine.IndexFact) error { return nil }

func (*DB) IndexSpelling() engine.IndexSpelling {
	return engine.IndexSpelling{
		Forms:     []dbselectv1.IndexStatementForm{engine.PlainForm},
		NameLimit: 128,
		Create: func(x engine.NewIndex) []*dbselectv1.IndexStatement {
			name := quote(x.Schema, x.Name)
			return []*dbselectv1.IndexStatement{engine.CreatesIndex(engine.PlainForm,
				"CREATE INDEX "+name+" ON "+quote(x.Table)+" ("+dialect.Columns(x.Columns)+");", "DROP INDEX "+name+";")}
		},
		Drop: func(x *engine.IndexFact) []*dbselectv1.IndexStatement {
			return []*dbselectv1.IndexStatement{engine.DropsIndex(engine.PlainForm, "DROP INDEX "+quote(x.Schema, x.Name)+";", x.Definition)}
		},
	}
}
