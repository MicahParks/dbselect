package firebird

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

func (*DB) AltersColumns()     {}
func (*DB) AltersKeys()        {}
func (*DB) AltersForeignKeys() {}
func (*DB) AltersChecks()      {}
func (*DB) CreatesIndexes()    {}
func (*DB) RollsBackDDL()      {}

// hasDefaultSQL reports a column with a default of its own, which DROP DEFAULT needs.
const hasDefaultSQL = `
SELECT COUNT(*) FROM RDB$RELATION_FIELDS
WHERE RDB$RELATION_NAME = ? AND RDB$FIELD_NAME = ? AND RDB$DEFAULT_SOURCE IS NOT NULL`

// PlanAlter plans changes that run in one transaction: Firebird takes back DDL with it. A column is added with
// ADD, dropped with DROP, renamed by ALTER COLUMN … TO, and changed a part at a time. Firebird renames no table.
func (d *DB) PlanAlter(ctx context.Context, schema, name string, changes []*dbselectv1.TableChange) ([]engine.Statement, error) {
	rel := quote(schema, name)
	alter := "ALTER TABLE " + rel + " "
	stmts, err := engine.Alterer{
		Dialect:    dialect,
		Rel:        rel,
		Table:      name,
		AddColumn:  "ADD ",
		DropColumn: "DROP ",
		RenameColumn: func(column, to string) string {
			return "ALTER COLUMN " + quote(column) + " TO " + quote(to)
		},
		CreateIndex: func(index string, unique bool) string {
			return engine.CreateIndex(unique) + quote(index) + " ON " + rel
		},
		DropIndex: func(index string) string { return "DROP INDEX " + quote(index) },
		AlterColumn: func(c *dbselectv1.AlterColumn) ([]string, error) {
			column := alter + "ALTER COLUMN " + quote(c.GetName()) + " "
			var stmts []string
			if c.HasDataType() {
				stmts = append(stmts, column+"TYPE "+strings.TrimSpace(c.GetDataType()))
			}
			if c.HasNullable() {
				if c.GetNullable() {
					stmts = append(stmts, column+"DROP NOT NULL")
				} else {
					stmts = append(stmts, column+"SET NOT NULL")
				}
			}
			if c.HasDefaultValue() {
				if value := strings.TrimSpace(c.GetDefaultValue()); value != "" {
					stmts = append(stmts, column+"SET DEFAULT "+value)
				} else {
					var defaults int
					if err := d.db.QueryRowContext(ctx, hasDefaultSQL, name, c.GetName()).Scan(&defaults); err != nil {
						return nil, fmt.Errorf("failed to read the column: %w", err)
					}
					if defaults > 0 {
						stmts = append(stmts, column+"DROP DEFAULT")
					}
				}
			}
			return stmts, nil
		},
		DropConstraint: func(c *dbselectv1.DropConstraint) (string, error) {
			if c.GetName() == "" {
				return "", errors.New("a constraint to drop needs its name")
			}
			return "DROP CONSTRAINT " + quote(c.GetName()), nil
		},
	}.Plan(changes)
	if err != nil {
		return nil, err
	}
	return d.keptComments(ctx, name, changes, stmts)
}

const indexCommentSQL = `SELECT COALESCE(RDB$DESCRIPTION, '') FROM RDB$INDICES WHERE RDB$RELATION_NAME = ? AND RDB$INDEX_NAME = ?`

// keptComments gives an index that takes the place of one of its name that one's comment.
func (d *DB) keptComments(ctx context.Context, table string, changes []*dbselectv1.TableChange, stmts []engine.Statement) ([]engine.Statement, error) {
	dropped := map[string]bool{}
	for i, c := range changes {
		if c.HasDropIndex() {
			dropped[c.GetDropIndex()] = true
		}
		if !c.HasAddIndex() || !dropped[engine.AddedIndexName(table, c.GetAddIndex())] {
			continue
		}
		index, comment := engine.AddedIndexName(table, c.GetAddIndex()), ""
		if err := d.db.QueryRowContext(ctx, indexCommentSQL, table, index).Scan(&comment); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("failed to read the index's comment: %w", err)
		}
		if comment == "" {
			continue
		}
		st := engine.DDL("COMMENT ON INDEX " + quote(index) + " IS " + engine.Literal(comment))
		st.Change = i
		at := slices.IndexFunc(stmts, func(st engine.Statement) bool { return st.Change > i })
		if at < 0 {
			at = len(stmts)
		}
		stmts = slices.Insert(stmts, at, st)
	}
	return stmts, nil
}

func (d *DB) PlanCreate(schema, name string, table *dbselectv1.TableSpec) ([]engine.Statement, error) {
	st, err := dialect.CreateTable(quote(schema, name), table)
	if err != nil {
		return nil, err
	}
	return []engine.Statement{st}, nil
}

func (d *DB) PlanDrop(schema, name string) ([]engine.Statement, error) {
	return []engine.Statement{engine.DropTable(quote(schema, name))}, nil
}

// ApplyDDL runs the statements in one transaction. Firebird makes an index, a key, or a table's drop at the
// commit, and only once no other transaction has the table in use, as a query tab's may, and a drop only once no
// other attachment keeps a statement on it compiled, as the pool's connections that browsed it do: so the pool's
// idle connections are closed first, and the transaction does not wait, so the commit refuses at once rather than
// hang until a tab lets the table go.
func (d *DB) ApplyDDL(ctx context.Context, stmts []engine.Statement) (int, error) {
	d.db.SetMaxIdleConns(0)
	d.db.SetMaxIdleConns(idleConns)
	return d.runner.ApplyDDL(ctx, stmts)
}
