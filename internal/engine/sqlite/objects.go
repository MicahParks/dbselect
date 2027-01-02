package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

var (
	_ engine.ViewAlterer    = (*DB)(nil)
	_ engine.TriggerAlterer = (*DB)(nil)
	_ engine.ViewCreator    = (*DB)(nil)
)

// AltersViews and AltersTriggers: SQLite drops and makes either again, in the transaction ApplyDDL holds. It
// keeps no comment, has no sequence, and disables no trigger.
func (*DB) AltersViews() {}

func (*DB) AltersTriggers() {}

// viewQuery is a view's query: its CREATE VIEW's text after the AS that ends the view's name and columns.
func viewQuery(definition string) string {
	_, query, found := sqlsplit.CutWord(definition, sqlsplit.SQLite, "AS")
	if !found {
		return ""
	}
	return strings.TrimSpace(query)
}

// viewColumns are the names a view's CREATE VIEW gives its columns before its AS.
func viewColumns(definition string) []string {
	head, _, _ := sqlsplit.CutWord(definition, sqlsplit.SQLite, "AS")
	tokens, err := tokenize(head)
	if err != nil {
		return nil
	}
	p := &parser{text: head, tokens: tokens}
	for !p.done() && !p.symbol("(") {
		p.i++
	}
	names, err := p.names()
	if err != nil {
		return nil
	}
	return names
}

const viewTriggersSQL = `
SELECT COALESCE(sql, '')
FROM main.sqlite_master
WHERE type = 'trigger' AND tbl_name = ? COLLATE NOCASE
ORDER BY name`

// objects are the Alterer's hooks for a view's query and triggers.
func (d *DB) objects(ctx context.Context, a *engine.Alterer, schema, name string) {
	a.Syntax = sqlsplit.SQLite
	a.ViewQuery = func(query string, kept *dbselectv1.ViewHead) ([]string, error) {
		var kind, definition string
		err := d.db.QueryRowContext(ctx, "SELECT type, COALESCE(sql, '') FROM main.sqlite_master WHERE name = ? AND type IN ('table', 'view')", name).Scan(&kind, &definition)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, notFound(schema, name)
		}
		if err != nil {
			return nil, err
		}
		if kind != "view" {
			return nil, errors.New("only a view's query can be replaced")
		}
		head, _, found := sqlsplit.CutWord(definition, sqlsplit.SQLite, "AS")
		if !found {
			return nil, errors.New("the view's definition has no AS")
		}
		if kept != nil {
			head = "CREATE VIEW " + a.Rel + dialect.ViewColumns(kept.GetColumns())
		}
		// Dropping a view drops its triggers, which are made again after it.
		stmts := []string{"DROP VIEW " + a.Rel, strings.TrimSpace(head) + " AS\n" + strings.TrimRight(strings.TrimSpace(query), ";")}
		err = d.each(ctx, viewTriggersSQL, []any{name}, func(rows *sql.Rows) error {
			var trigger string
			if err := rows.Scan(&trigger); err != nil {
				return err
			}
			stmts = append(stmts, trigger)
			return nil
		})
		return stmts, err
	}
	a.DropTrigger = func(trigger string) string { return "DROP TRIGGER " + quote(schema, trigger) }
}

func (d *DB) PlanCreateView(schema string, view *dbselectv1.NewView) ([]engine.Statement, error) {
	rel, err := relation(schema, view.GetName())
	if err != nil {
		return nil, err
	}
	return []engine.Statement{engine.DDL("CREATE VIEW " + rel + dialect.ViewColumns(view.GetColumns()) + " AS\n" + view.GetQuery())}, nil
}

func (d *DB) PlanDropView(schema, name string) ([]engine.Statement, error) {
	rel, err := relation(schema, name)
	if err != nil {
		return nil, err
	}
	return []engine.Statement{engine.DDL("DROP VIEW " + rel)}, nil
}
