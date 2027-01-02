package sqlserver

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"

	mssql "github.com/microsoft/go-mssqldb"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// victims is a pool where a query is the victim of a deadlock as it is first run: at once, or after its first row.
type victims struct {
	*mssql.Connector
	after bool

	mu   sync.Mutex
	seen map[string]bool
	// left is how many more queries fail.
	left int
}

type (
	victimConn struct {
		*mssql.Conn
		of *victims
	}
	victimStmt struct {
		driver.Stmt
		of    *victims
		query string
	}
	victimRows struct {
		*mssql.Rows
		given bool
	}
)

func (v *victims) first(query string) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.seen[query] || v.left == 0 {
		return false
	}
	v.seen[query] = true
	v.left--
	return true
}

func (v *victims) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := v.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return victimConn{conn.(*mssql.Conn), v}, nil
}

func (c victimConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	stmt, err := c.Conn.PrepareContext(ctx, query)
	return victimStmt{stmt, c.of, query}, err
}

func (s victimStmt) QueryContext(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	victim := s.of.first(s.query)
	if victim && !s.of.after {
		return nil, mssql.Error{Number: deadlockVictim, Message: "chosen as the deadlock victim"}
	}
	rows, err := s.Stmt.(driver.StmtQueryContext).QueryContext(ctx, args)
	if got, ok := rows.(*mssql.Rows); ok && victim {
		return &victimRows{Rows: got}, err
	}
	return rows, err
}

func (r *victimRows) Next(dest []driver.Value) error {
	if r.given {
		return mssql.Error{Number: deadlockVictim, Message: "chosen as the deadlock victim"}
	}
	err := r.Rows.Next(dest)
	r.given = !errors.Is(err, io.EOF)
	return err
}

// TestReadsAgain: a read that loses a deadlock to another session's change of the schema is run again, and gives what it
// gives in peace.
func TestReadsAgain(t *testing.T) {
	eachOwned(t, func(t *testing.T, _, url string) {
		calm, db, of := victimized(t, url)
		enginetest.Exec(t, calm,
			"CREATE TABLE owners (id INT NOT NULL CONSTRAINT owners_pk PRIMARY KEY, name NVARCHAR(50) NOT NULL CONSTRAINT owners_name UNIQUE, v SQL_VARIANT, born DATE CONSTRAINT owners_born CHECK (born > '1900-01-01'), at DATETIME2(3) CONSTRAINT owners_at DEFAULT SYSUTCDATETIME())",
			"CREATE INDEX owners_born_i ON owners (born, name) INCLUDE (v) WHERE born IS NOT NULL",
			"CREATE TABLE pets (id INT IDENTITY NOT NULL CONSTRAINT pets_pk PRIMARY KEY, owner_id INT NOT NULL CONSTRAINT pets_owner REFERENCES owners (id), name VARCHAR(20))",
			"CREATE INDEX pets_owner_i ON pets (owner_id)",
			"INSERT INTO owners (id, name, v, born) VALUES (1, N'Ada', CONVERT(SQL_VARIANT, 5), '1985-12-10'), (2, N'Grace', CONVERT(SQL_VARIANT, N'x'), '1986-12-09')", "INSERT INTO pets (owner_id, name) VALUES (1, 'Byron'), (2, 'Cobol')",
			"CREATE SEQUENCE tickets AS BIGINT START WITH 3")
		for _, batch := range []string{
			"CREATE TRIGGER pets_kept ON pets AFTER DELETE AS SET NOCOUNT ON",
			"CREATE VIEW born AS SELECT o.id, o.name FROM dbo.owners o JOIN dbo.pets p ON p.owner_id = o.id",
			"CREATE PROCEDURE greet @who NVARCHAR(50), @times INT = 2 AS SELECT @who, @times FROM dbo.owners",
			"CREATE FUNCTION born_in (@year INT) RETURNS TABLE AS RETURN (SELECT id, name FROM dbo.owners WHERE YEAR(born) = @year)",
		} {
			enginetest.Exec(t, calm, batch)
		}
		object := enginetest.Object(dbselectv1.DependencyKind_DEPENDENCY_KIND_TABLE, "dbo", "owners")
		retype := []*dbselectv1.TableChange{
			dbselectv1.TableChange_builder{AlterColumn: dbselectv1.AlterColumn_builder{Name: proto.String("at"), DataType: proto.String("datetime2(5)")}.Build()}.Build(),
			dbselectv1.TableChange_builder{DropIndex: proto.String("owners_born_i")}.Build(),
		}
		for name, read := range map[string]func(db *DB) (any, error){
			"the structure": func(db *DB) (any, error) { return db.Relation(t.Context(), "dbo", "owners") },
			"another's":     func(db *DB) (any, error) { return db.Relation(t.Context(), "dbo", "pets") },
			"a view":        func(db *DB) (any, error) { return db.Relation(t.Context(), "dbo", "born") },
			"the list":      func(db *DB) (any, error) { return db.Catalog(t.Context(), false) },
			"the databases": func(db *DB) (any, error) {
				// Other tests make and drop theirs meanwhile.
				list, err := db.Databases(t.Context())
				return slices.ContainsFunc(list, func(d *dbselectv1.Database) bool { return d.GetName() == "dbselect_testreadsagain" }), err
			},
			"the diagram":      func(db *DB) (any, error) { return db.SchemaDiagram(t.Context(), "dbo") },
			"the routines":     func(db *DB) (any, error) { return db.Routines(t.Context(), "dbo") },
			"a routine":        func(db *DB) (any, error) { return db.Routine(t.Context(), "dbo", "greet") },
			"the sequence":     func(db *DB) (any, error) { return db.Sequence(t.Context(), "dbo", "tickets") },
			"the impact":       func(db *DB) (any, error) { return db.Assess(t.Context(), "dbo", "owners", retype) },
			"the foreign keys": func(db *DB) (any, error) { return db.Referencing(t.Context(), "dbo", "owners") },
			"the dependencies": func(db *DB) (any, error) {
				return db.Dependencies(t.Context(), engine.DependencyQuery{Object: object, Direction: dbselectv1.DependencyDirection_DEPENDENCY_DIRECTION_USED_BY})
			},
			"the rows": func(db *DB) (any, error) {
				set, _, err := db.Rows(t.Context(), engine.RowsParams{Schema: "dbo", Name: "owners", Limit: 10})
				return set, err
			},
			"a column's values": func(db *DB) (any, error) {
				values, _, err := db.DistinctValues(t.Context(), "dbo", "owners", "name", 10)
				return values, err
			},
			"a change's plan": func(db *DB) (any, error) {
				stmts, err := db.PlanAlter(t.Context(), "dbo", "owners", retype)
				return engine.Displays(stmts), err
			},
			"a compared table": func(db *DB) (any, error) {
				table, err := db.DataTable(t.Context(), "dbo", "owners")
				return []any{len(table.Columns), table.Hidden, table.Unsure}, err
			},
			"what a conversion meets": func(db *DB) (any, error) {
				target, err := db.Convert(t.Context(), "dbo")
				if err != nil {
					return nil, err
				}
				remains, err := db.Remains(t.Context(), "dbo")
				return []any{target.Taken, target.Tables, remains}, err
			},
		} {
			compareReads(t, of, calm, db, name, false, read)
			compareReads(t, of, calm, db, name, true, read)
		}
	})
}

// TestReportReadsAgain: the index report leaves out a part that a deadlock ends among its rows, and says so.
func TestReportReadsAgain(t *testing.T) {
	eachAlone(t, func(t *testing.T, _, url string) {
		calm, db, of := victimized(t, url)
		enginetest.Exec(t, calm,
			"CREATE TABLE owners (id INT NOT NULL CONSTRAINT owners_pk PRIMARY KEY, name NVARCHAR(50) NOT NULL CONSTRAINT owners_name UNIQUE, born DATE)",
			"CREATE INDEX owners_born_i ON owners (born, name) WHERE born IS NOT NULL",
			"CREATE TABLE pets (id INT NOT NULL CONSTRAINT pets_pk PRIMARY KEY, owner_id INT NOT NULL CONSTRAINT pets_owner REFERENCES owners (id))",
			"CREATE INDEX pets_owner_i ON pets (owner_id)")
		compareReads(t, of, calm, db, "what is indexed", false, func(db *DB) (any, error) {
			facts, err := db.IndexFacts(t.Context(), []string{"dbo"}, func(dbselectv1.IndexReportStep) {})
			if err != nil {
				return nil, err
			}
			return []any{len(facts.Indexes), len(facts.Gaps), facts.UseRead}, nil
		})
	})
}

// victimized are two pools of url's, the second of which is of's.
func victimized(t *testing.T, url string) (calm, db *DB, of *victims) {
	t.Helper()
	connector, err := mssql.NewConnector(url)
	if err != nil {
		t.Fatal(err)
	}
	calm, db, of = openAs(t, url, "dbselect"), openAs(t, url, "dbselect"), &victims{Connector: connector}
	_ = db.db.Close()
	db.db = sql.OpenDB(of)
	return calm, db, of
}

func compareReads(t *testing.T, of *victims, calm, db *DB, name string, after bool, read func(db *DB) (any, error)) {
	t.Helper()
	want, err := read(calm)
	if err != nil {
		t.Errorf("%s: %v", name, err)
		return
	}
	of.after, of.seen = after, map[string]bool{}
	// One deadlock a read, in each of its queries in turn.
	for of.left = 0; of.left == 0; {
		of.left = 1
		got, err := read(db)
		if err != nil {
			t.Errorf("%s, after a row %v: %v", name, after, err)
		} else if a, b := shownRead(got), shownRead(want); a != b {
			t.Errorf("%s, after a row %v, is\n%s\nnot\n%s", name, after, a, b)
		}
	}
	if len(of.seen) == 0 {
		t.Errorf("%s ran no query", name)
	}
}

func shownRead(v any) string {
	// Two writings of one message may differ by a blank.
	return strings.Join(strings.Fields(fmt.Sprintf("%v", v)), " ")
}
