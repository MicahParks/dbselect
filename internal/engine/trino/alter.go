package trino

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// plain is a name Trino reads the same with quotes and without.
var plain = regexp.MustCompile(`^[a-z_][a-z0-9_]*$`)

func unsupported(what string) error {
	return fmt.Errorf("%w %s", engine.ErrUnsupported, what)
}

// PlanCreate makes a table of columns. What a connector adds to one, as a table's format or its partitioning, is
// its WITH clause, which the SQL editor writes.
func (d *DB) PlanCreate(schema, name string, t *dbselectv1.TableSpec) ([]engine.Statement, error) {
	if len(t.GetPrimaryKey()) > 0 {
		return nil, unsupported("a primary key: Trino has no keys")
	}
	st, err := dialect.CreateTable(d.rel(schema, name), t)
	if err != nil {
		return nil, err
	}
	return []engine.Statement{st}, nil
}

func (d *DB) PlanDrop(schema, name string) ([]engine.Statement, error) {
	return []engine.Statement{engine.DropTable(d.rel(schema, name))}, nil
}

func (d *DB) PlanAlter(_ context.Context, schema, name string, changes []*dbselectv1.TableChange) ([]engine.Statement, error) {
	for _, change := range changes {
		if change.WhichChange() == dbselectv1.TableChange_DropIndex_case {
			return nil, unsupported("dropping an index: Trino has none")
		}
	}
	rel := d.rel(schema, name)
	return engine.Alterer{
		Dialect: dialect,
		Rel:     rel,
		Table:   name,
		// A bare name would be made in the session's catalog and schema, which may be another's or none.
		RenameTable: func(to string) string { return "RENAME TO " + d.rel(schema, to) },
		AlterColumn: func(c *dbselectv1.AlterColumn) ([]string, error) {
			alter := "ALTER TABLE " + rel + " ALTER COLUMN " + quote(c.GetName()) + " "
			var statements []string
			if c.HasDataType() {
				statements = append(statements, alter+"SET DATA TYPE "+strings.TrimSpace(c.GetDataType()))
			}
			if c.HasNullable() {
				if !c.GetNullable() {
					return nil, unsupported("adding NOT NULL to a column: Trino only drops it")
				}
				// Trino 484 looks for a column named with its quotes here, and nowhere else, so a name that
				// needs none is written without them; one that needs them is Trino's to refuse.
				name := quote(c.GetName())
				if plain.MatchString(c.GetName()) {
					name = c.GetName()
				}
				statements = append(statements, "ALTER TABLE "+rel+" ALTER COLUMN "+name+" DROP NOT NULL")
			}
			if c.HasDefaultValue() {
				if value := strings.TrimSpace(c.GetDefaultValue()); value != "" {
					statements = append(statements, alter+"SET DEFAULT "+value)
				} else {
					statements = append(statements, alter+"DROP DEFAULT")
				}
			}
			return statements, nil
		},
	}.Plan(changes)
}

// ApplyDDL runs the statements one by one, each committed as it runs, and stops at the first Trino refuses. On a
// read-only session each runs in a read-only transaction, where Trino refuses it.
func (d *DB) ApplyDDL(ctx context.Context, stmts []engine.Statement) (int, error) {
	if len(stmts) == 0 {
		return 0, errors.New("nothing to change")
	}
	for applied, st := range stmts {
		err := d.guarded(ctx, func(conn *sql.Conn) error {
			_, err := conn.ExecContext(ctx, st.SQL)
			return engine.Alone(err, func(err error) bool { return d.Describe(err) != nil })
		})
		if err != nil {
			return applied, err
		}
	}
	return len(stmts), nil
}
