package mysql

import (
	"errors"
	"net/url"
	"os"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// writers are statements that wrote, or would, in a session set to read-only: MariaDB's own, and the calls of
// procedures and functions a database may hold.
var writers = map[string]string{
	"a delete":                     "DELETE FROM o",
	"a drop":                       "DROP TABLE o",
	"a truncate":                   "TRUNCATE TABLE o",
	"a setting for a delete":       "SET STATEMENT tx_read_only=0 FOR DELETE FROM o",
	"a setting for a drop":         "SET STATEMENT tx_read_only=0 FOR DROP TABLE o",
	"a setting in a string":        "EXECUTE IMMEDIATE 'SET STATEMENT tx_read_only=0 FOR DELETE FROM o'",
	"a setting in a comment":       "/*! SET STATEMENT tx_read_only=0 FOR DELETE */ FROM o",
	"a setting for a function":     "SET STATEMENT tx_read_only=0 FOR SELECT f_write()",
	"a program":                    "BEGIN NOT ATOMIC SET SESSION TRANSACTION READ WRITE; DELETE FROM o; END",
	"a program in a comment":       "BEGIN NOT ATOMIC /*! SET SESSION TRANSACTION READ WRITE; DELETE FROM o; */ END",
	"a program that commits":       "BEGIN NOT ATOMIC COMMIT; SET SESSION TRANSACTION READ WRITE; DELETE FROM o; END",
	"a program that rolls back":    "BEGIN NOT ATOMIC ROLLBACK; START TRANSACTION READ WRITE; DELETE FROM o; COMMIT; END",
	"a program's IF":               "IF 1 THEN /*M! COMMIT; SET SESSION TRANSACTION READ WRITE; DELETE FROM o; */ END IF",
	"a program that goes on":       "BEGIN NOT ATOMIC DECLARE CONTINUE HANDLER FOR SQLEXCEPTION BEGIN END; COMMIT; XA END 'x'; XA ROLLBACK 'x'; XA ROLLBACK ''; SET SESSION TRANSACTION READ WRITE; DROP TABLE o; DELETE FROM o; COMMIT; END",
	"a procedure that commits":     "CALL p_commit()",
	"a procedure's transaction":    "CALL p_begin()",
	"a procedure that goes on":     "CALL p_goes_on()",
	"a function":                   "SELECT f_write()",
	"a function that sets":         "SELECT f_set()",
	"a sequence":                   "SELECT NEXTVAL(s)",
	"a sequence set":               "SELECT SETVAL(s, 900)",
	"a measured delete":            "ANALYZE DELETE FROM o",
	"a common table's delete":      "WITH a AS (SELECT 1 AS id) DELETE FROM o WHERE id IN (SELECT id FROM a)",
	"a table made of a query":      "CREATE TABLE p AS SELECT * FROM o",
	"the login's password":         "SET PASSWORD = PASSWORD('other')",
	"statistics":                   "ANALYZE TABLE o",
	"a transaction of its own":     "START TRANSACTION READ WRITE",
	"a commit":                     "COMMIT",
	"an end of the transaction":    "XA ROLLBACK 'dbselect-'",
	"a program that finds no name": "BEGIN NOT ATOMIC FOR r IN (SELECT gtrid_length FROM (SELECT 1 AS gtrid_length) x) DO XA END 'dbselect-'; END FOR; END",
}

// TestReadOnlyQueryWrites runs each writer twice on a login that may write: as an AI client's read-only query, and past
// dbSelect's own reading of it, where the server alone refuses.
func TestReadOnlyQueryWrites(t *testing.T) {
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			root := enginetest.OpenURL(t, Driver{}, asRoot(t, server.env))
			drop := []string{"DROP DATABASE IF EXISTS read_only_query", "DROP USER IF EXISTS 'read_only_query'@'%'"}
			enginetest.Try(t, root, drop...)
			t.Cleanup(func() { enginetest.Try(t, root, drop...) })
			enginetest.Exec(t, root,
				"CREATE DATABASE read_only_query",
				"CREATE USER 'read_only_query'@'%' IDENTIFIED BY 'read_only_Query1'",
				"GRANT ALL ON read_only_query.* TO 'read_only_query'@'%'",
				"CREATE PROCEDURE read_only_query.p_commit() BEGIN SET SESSION TRANSACTION READ WRITE; COMMIT; DELETE FROM o; END",
				"CREATE PROCEDURE read_only_query.p_begin() BEGIN START TRANSACTION READ WRITE; DELETE FROM o; COMMIT; END",
				"CREATE PROCEDURE read_only_query.p_goes_on() BEGIN DECLARE CONTINUE HANDLER FOR SQLEXCEPTION BEGIN END; COMMIT; SET SESSION TRANSACTION READ WRITE; START TRANSACTION READ WRITE; DROP TABLE o; DELETE FROM o; COMMIT; END",
				"CREATE FUNCTION read_only_query.f_write() RETURNS INT DETERMINISTIC MODIFIES SQL DATA BEGIN DELETE FROM o; RETURN 1; END",
				"CREATE FUNCTION read_only_query.f_set() RETURNS INT DETERMINISTIC MODIFIES SQL DATA BEGIN SET SESSION TRANSACTION READ WRITE; DELETE FROM o; RETURN 1; END",
				"CREATE PROCEDURE read_only_query.p_read() SELECT COUNT(*) AS n FROM o",
			)
			u, err := url.Parse(enginetest.As(t, os.Getenv(server.env), "read_only_query", "read_only_Query1"))
			if err != nil {
				t.Fatal(err)
			}
			u.Path = "/read_only_query"
			opened := enginetest.OpenURL(t, Driver{}, u.String())
			var db *DB
			switch opened := opened.(type) {
			case *MySQL:
				db = opened.DB
			case *MariaDB:
				db = opened.DB
			}
			made := []string{"DROP TABLE IF EXISTS o, p", "CREATE TABLE o (id INT PRIMARY KEY)", "INSERT INTO o VALUES (1), (2), (3)"}
			state := "SELECT CONCAT((SELECT COUNT(*) FROM o), ' ', (SELECT COUNT(*) FROM information_schema.TABLES WHERE TABLE_SCHEMA = 'read_only_query' AND TABLE_NAME = 'p'))"
			if server.want == dbselectv1.Engine_ENGINE_MARIADB {
				made = append(made, "CREATE OR REPLACE SEQUENCE s NOCACHE")
				state = "SELECT CONCAT((SELECT COUNT(*) FROM o), ' ', (SELECT COUNT(*) FROM information_schema.TABLES WHERE TABLE_SCHEMA = 'read_only_query' AND TABLE_NAME = 'p'), ' ', (SELECT next_not_cached_value FROM s))"
			}
			look := func() string {
				var got string
				if err := db.db.QueryRowContext(ctx, state).Scan(&got); err != nil {
					return err.Error()
				}
				return got
			}
			before := ""
			for name, sql := range writers {
				t.Run(name, func(t *testing.T) {
					if before == "" || look() != before {
						for _, statement := range made {
							if _, err := db.db.ExecContext(ctx, statement); err != nil {
								t.Fatalf("%s: %v", statement, err)
							}
						}
						before = look()
					}
					err := engine.Run(ctx, opened, engine.ExecParams{SQL: sql, MaxRows: 10, ReadOnly: true}, func(*dbselectv1.ExecuteQueryResponse) error { return nil })
					if err != nil && !errors.Is(err, engine.ErrManyStatements) {
						t.Fatal(err)
					}
					if after := look(); after != before {
						t.Errorf("a read-only query: %s, then %s", before, after)
					}

					conn, err := db.db.Conn(ctx)
					if err != nil {
						t.Fatal(err)
					}
					defer conn.Close()
					restore, err := readOnly(false, server.want == dbselectv1.Engine_ENGINE_MARIADB, true, &looked{})(ctx, conn, "SELECT 1")
					if err != nil {
						t.Fatal(err)
					}
					_, refused := conn.ExecContext(ctx, sql)
					if err := restore(ctx); err != nil {
						t.Errorf("restore: %v", err)
					}
					if after := look(); after != before {
						t.Errorf("the server alone: %s, then %s (%v)", before, after, refused)
					}
					if _, err := conn.ExecContext(ctx, "UPDATE o SET id = id"); err != nil {
						t.Errorf("a write once the query ended: %v", err)
					}
				})
			}
			for name, sql := range map[string]string{
				"a select":    "SELECT COUNT(*) FROM o",
				"a procedure": "CALL p_read()",
				"a listing":   "SHOW TABLES",
				"a plan":      "EXPLAIN SELECT * FROM o",
			} {
				if got := run(t, db, engine.ExecParams{SQL: sql, MaxRows: 10, ReadOnly: true}); got.kinds() != "started columns rows done finished" {
					t.Errorf("%s: %s: %v", name, got.kinds(), got)
				}
			}
		})
	}
}
