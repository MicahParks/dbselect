package sqlite

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"slices"
	"strings"

	"zombiezen.com/go/sqlite"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

func (*DB) RollsBackDDL() {}

func (*DB) CreatesIndexes() {}

func (*DB) RenamesTables() {}

// AltersColumns, AltersKeys, AltersForeignKeys, and AltersChecks are made by making the table again.
func (*DB) AltersColumns() {}

func (*DB) AltersKeys() {}

func (*DB) AltersForeignKeys() {}

func (*DB) AltersChecks() {}

var _ engine.SchemaComparer = (*DB)(nil)

func (*DB) DocumentsSchemas() {}

// Comparison is SQLite's: a table's changes planned in one call, since a rebuild reads the table as it stands, and
// a unique key's index named by SQLite where the key names none.
func (*DB) Comparison() engine.Comparison {
	return engine.Comparison{
		Filed:       unended,
		Syntax:      sqlsplit.SQLite,
		IndexMethod: "btree",
		Identity:    func(identity string) (string, bool) { return "", identity == "rowid" },
		Generated:   func(name string) bool { return strings.HasPrefix(name, "sqlite_autoindex_") },
		Whole:       true,
		Clauses:     withClauses,
		Options:     func(options string) (string, string) { return options, "" },
	}
}

// PlanAlter plans what SQLite's ALTER TABLE does, and its indexes. A column's type, nullability, and default, a
// key, a foreign key, and a check are fixed when a table is made, and so is a column a key, an index, or a
// foreign key names: changing one makes the table again (planRebuild).
func (d *DB) PlanAlter(ctx context.Context, schema, name string, changes []*dbselectv1.TableChange) ([]engine.Statement, error) {
	rel, err := relation(schema, name)
	if err != nil {
		return nil, err
	}
	if d.minor < 35 && slices.ContainsFunc(changes, (*dbselectv1.TableChange).HasDropColumn) {
		return nil, &refusal{code: sqlite.ResultError, message: "the server's SQLite, " + d.info.ServerVersion + ", cannot drop a column: 3.35 or later can"}
	}
	a := engine.Alterer{
		Dialect: dialect,
		Rel:     rel,
		Table:   name,
		// An index is named with its schema, and its table without.
		CreateIndex: func(index string, unique bool) string {
			return engine.CreateIndex(unique) + quote(schema, index) + " ON " + quote(name)
		},
		DropIndex:   func(index string) string { return "DROP INDEX " + quote(schema, index) },
		RenameTable: func(to string) string { return "RENAME TO " + quote(to) },
	}
	d.objects(ctx, &a, schema, name)
	rebuild, err := d.rebuilds(ctx, name, changes)
	if err != nil {
		return nil, err
	}
	if !rebuild {
		return a.Plan(changes)
	}
	return d.planRebuild(ctx, a, name, changes)
}

func (d *DB) PlanCreate(schema, name string, table *dbselectv1.TableSpec) ([]engine.Statement, error) {
	return d.PlanCreateKeyed(schema, name, table, nil)
}

var _ engine.KeyDeclarer = (*DB)(nil)

func (d *DB) PlanCreateKeyed(schema, name string, table *dbselectv1.TableSpec, keys []*dbselectv1.ConstraintSpec) ([]engine.Statement, error) {
	rel, err := relation(schema, name)
	if err != nil {
		return nil, err
	}
	clauses := make([]string, len(keys))
	for i, key := range keys {
		if clauses[i], err = constraintClause(key); err != nil {
			return nil, err
		}
	}
	st, err := dialect.CreateTable(rel, table, clauses...)
	if err != nil {
		return nil, err
	}
	return []engine.Statement{st}, nil
}

func (d *DB) PlanDrop(schema, name string) ([]engine.Statement, error) {
	rel, err := relation(schema, name)
	if err != nil {
		return nil, err
	}
	return []engine.Statement{engine.DropTable(rel)}, nil
}

// ApplyDDL runs the statements in one transaction. A rebuild turns foreign keys off and on around it, where they
// are on: the pragma does nothing inside a transaction, and a table dropped with them on deletes or changes the
// rows that reference it. So statements that hold one, a schema compare's of several among them, run with them off
// throughout, the pragmas left out.
func (d *DB) ApplyDDL(ctx context.Context, stmts []engine.Statement) (int, error) {
	if len(stmts) == 0 {
		return 0, errors.New("nothing to change")
	}
	conn, err := d.db.Conn(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = conn.Close() }()
	inner := stmts
	pragma := func(st engine.Statement) bool { return st.SQL == foreignKeysOff || st.SQL == foreignKeysOn }
	if slices.ContainsFunc(stmts, func(st engine.Statement) bool { return st.SQL == foreignKeysOff }) {
		inner = checksLast(slices.DeleteFunc(slices.Clone(stmts), pragma))
		restore, err := keysOff(ctx, conn)
		if err != nil {
			return 0, err
		}
		defer restore()
	}
	tx, err := d.BeginKept(ctx, conn, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	for _, st := range inner {
		if err := runDDL(ctx, tx.Tx, st.SQL); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return len(stmts), nil
}

// checksLast is statements with their foreign key checks after all of them: a table's own changes may come before those
// of the table it references, whose key it is to find. Each checks its table by the name it has by then, if it is there.
func checksLast(stmts []engine.Statement) []engine.Statement {
	var out, checks []engine.Statement
	for i, st := range stmts {
		table, isCheck := strings.CutPrefix(st.SQL, keyCheck)
		if !isCheck {
			out = append(out, st)
			continue
		}
		table = strings.TrimSuffix(table, ")")
		dropped := false
		for _, later := range stmts[i+1:] {
			rel := quote(Schema) + "." + table
			if to, renamed := strings.CutPrefix(later.SQL, "ALTER TABLE "+rel+" RENAME TO "); renamed {
				table = to
			}
			dropped = dropped || later.SQL == "DROP TABLE "+rel
		}
		check := engine.DDL(keyCheck + table + ")")
		if !dropped && !slices.ContainsFunc(checks, func(c engine.Statement) bool { return c.SQL == check.SQL }) {
			checks = append(checks, check)
		}
	}
	return append(out, checks...)
}

// keysOff turns the connection's foreign keys off where they are on, and returns what turns them back on. A
// connection that cannot have them back is closed, never pooled.
func keysOff(ctx context.Context, conn *sql.Conn) (func(), error) {
	var on bool
	if err := conn.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&on); err != nil {
		return nil, err
	}
	if !on {
		return func() {}, nil
	}
	if _, err := conn.ExecContext(ctx, foreignKeysOff); err != nil {
		return nil, err
	}
	return func() {
		if _, err := conn.ExecContext(context.WithoutCancel(ctx), foreignKeysOn); err != nil {
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		}
	}, nil
}

// runDDL runs one statement, reading a foreign key check's rows and naming the view a view's check failed on.
func runDDL(ctx context.Context, tx *sql.Tx, query string) error {
	if strings.HasPrefix(query, keyCheck) {
		return checkKeys(ctx, tx, query)
	}
	_, err := tx.ExecContext(ctx, query)
	view, isView := strings.CutPrefix(query, viewCheckStart)
	var refused *refusal
	if isView && strings.HasSuffix(view, viewCheckEnd) && errors.As(err, &refused) {
		tokens, _ := tokenize(strings.TrimSuffix(view, viewCheckEnd))
		if len(tokens) == 1 {
			return &refusal{code: refused.code, message: "view " + tokens[0].name() + ": " + refused.message}
		}
	}
	return err
}

// broken is a table's rows whose foreign key finds no row of parent.
type broken struct {
	table, parent string
	count         int
	ids           []string
}

func checkKeys(ctx context.Context, tx *sql.Tx, query string) error {
	var found []*broken
	err := sqldb.Each(ctx, tx, query, nil, func(rows *sql.Rows) error {
		var table, parent string
		var id sql.NullString
		var key int
		if err := rows.Scan(&table, &id, &parent, &key); err != nil {
			return err
		}
		var b *broken
		for _, f := range found {
			if f.table == table && f.parent == parent {
				b = f
			}
		}
		if b == nil {
			b = &broken{table: table, parent: parent}
			found = append(found, b)
		}
		b.count++
		if id.Valid && len(b.ids) < 5 {
			b.ids = append(b.ids, id.String)
		}
		return nil
	})
	if err != nil || len(found) == 0 {
		return err
	}
	parts := make([]string, len(found))
	for i, b := range found {
		rows := "1 row references"
		if b.count > 1 {
			rows = fmt.Sprintf("%d rows reference", b.count)
		}
		parts[i] = fmt.Sprintf("%s: %s no row of %s", b.table, rows, b.parent)
		if len(b.ids) > 0 {
			parts[i] += " (row id " + strings.Join(b.ids, ", ")
			if b.count > len(b.ids) {
				parts[i] += ", …"
			}
			parts[i] += ")"
		}
	}
	return &refusal{code: sqlite.ResultConstraintForeignKey, message: "the change breaks a foreign key: " + strings.Join(parts, "; ")}
}
