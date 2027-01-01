package mysql

import (
	"errors"
	"net/url"
	"slices"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// unheldServers are servers that take no XA transaction: each of the suite's, through a proxy that refuses it, and a
// Galera cluster where the machine has one.
func unheldServers(t *testing.T, test func(t *testing.T, raw string, mariadb bool)) {
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			raw := asRoot(t, server.env)
			test(t, enginetest.WithoutXA(t, raw), server.want == dbselectv1.Engine_ENGINE_MARIADB)
		})
	}
	for name, env := range map[string]string{"Galera": "DBSELECT_TEST_GALERA_URL", "Galera 10.6": "DBSELECT_TEST_GALERA106_URL"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			test(t, asRoot(t, env), true)
		})
	}
}

// loginURL is a URL in a database, signed in as a login of the test's.
func loginURL(t *testing.T, raw, database, username string) string {
	t.Helper()
	u, err := url.Parse(enginetest.As(t, raw, username, "unheld_Login1"))
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + database
	return u.String()
}

// unheldBypasses each wrote, as a login that may, in the read-only transaction that is all such a server has.
var unheldBypasses = map[string]string{
	"a procedure that commits": "CALL p_commit()",
	"a setting for a drop":     "SET STATEMENT tx_read_only=0 FOR DROP TABLE p",
	"a program that commits":   "BEGIN NOT ATOMIC COMMIT; SET SESSION TRANSACTION READ WRITE; DELETE FROM o WHERE id = 2; END",
}

// TestReadOnlyUnheld runs an AI client's statements as a login that may write, on a server that cannot hold them to
// reading: each is refused, one that reads too, while a statement the customer vouches for still reads and no more.
func TestReadOnlyUnheld(t *testing.T) {
	unheldServers(t, func(t *testing.T, raw string, mariadb bool) {
		ctx := t.Context()
		root := enginetest.OpenURL(t, Driver{}, raw)
		drop := []string{"DROP DATABASE IF EXISTS unheld_query", "DROP USER IF EXISTS 'unheld_writer'@'%'"}
		enginetest.Try(t, root, drop...)
		t.Cleanup(func() { enginetest.Try(t, root, drop...) })
		enginetest.Exec(t, root,
			"CREATE DATABASE unheld_query",
			"CREATE USER 'unheld_writer'@'%' IDENTIFIED BY 'unheld_Login1'",
			"GRANT ALL ON unheld_query.* TO 'unheld_writer'@'%'",
			"CREATE PROCEDURE unheld_query.p_commit() BEGIN SET SESSION TRANSACTION READ WRITE; COMMIT; DELETE FROM o WHERE id = 1; END",
		)
		opened := enginetest.OpenURL(t, Driver{}, loginURL(t, raw, "unheld_query", "unheld_writer"))
		db := dbOf(opened)
		made := func(t *testing.T) {
			t.Helper()
			for _, statement := range []string{"DROP TABLE IF EXISTS o, p", "CREATE TABLE o (id INT PRIMARY KEY)", "CREATE TABLE p (id INT PRIMARY KEY)", "INSERT INTO o VALUES (1), (2), (3)"} {
				if _, err := db.db.ExecContext(ctx, statement); err != nil {
					t.Fatalf("%s: %v", statement, err)
				}
			}
		}
		look := func(t *testing.T) string {
			t.Helper()
			var got string
			if err := db.db.QueryRowContext(ctx, "SELECT CONCAT((SELECT COUNT(*) FROM o), ' ', (SELECT COUNT(*) FROM information_schema.TABLES WHERE TABLE_SCHEMA = 'unheld_query'))").Scan(&got); err != nil {
				return err.Error()
			}
			return got
		}
		statements := map[string]string{"a read": "SELECT COUNT(*) FROM o", "a listing": "SHOW TABLES", "a delete": "DELETE FROM o"}
		for name, sql := range unheldBypasses {
			if mariadb || name == "a procedure that commits" {
				statements[name] = sql
			}
		}
		for name, sql := range statements {
			t.Run(name, func(t *testing.T) {
				made(t)
				before := look(t)
				err := engine.Run(ctx, opened, engine.ExecParams{SQL: sql, MaxRows: 10, ReadOnly: true}, func(*dbselectv1.ExecuteQueryResponse) error { return nil })
				var unheld *engine.NotHeldError
				if mayRead(sql, db.syntax) == nil && !errors.As(err, &unheld) {
					t.Errorf("as an AI client's: %v, want it not held", err)
				}
				if after := look(t); after != before {
					t.Errorf("as an AI client's: %s, then %s", before, after)
				}
				read := false
				err = engine.Run(ctx, opened, engine.ExecParams{SQL: sql, MaxRows: 10, ReadOnly: true, Vouched: true}, func(e *dbselectv1.ExecuteQueryResponse) error {
					read = read || e.HasRows()
					return nil
				})
				if reads := name == "a read" || name == "a listing"; read != reads || errors.As(err, &unheld) {
					t.Errorf("as the customer's: read %t, %v", read, err)
				}
				if after := look(t); after != before {
					t.Errorf("as the customer's: %s, then %s", before, after)
				}
				if _, bypass := unheldBypasses[name]; !bypass {
					return
				}
				conn, err := db.db.Conn(ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer conn.Close()
				restore, err := readOnly(false, mariadb, true, &looked{})(ctx, conn, "SELECT 1")
				if err != nil {
					t.Fatal(err)
				}
				_, _ = conn.ExecContext(ctx, sql)
				if err := restore(ctx); err != nil {
					t.Error(err)
				}
				if after := look(t); after == before {
					t.Errorf("the transaction alone held it: %s, so the server may need no more", after)
				}
			})
		}
	})
}

func dbOf(opened engine.DB) *DB {
	if mariadb, ok := opened.(*MariaDB); ok {
		return mariadb.DB
	}
	return opened.(*MySQL).DB
}

// TestReadOnlyLogins runs a read as logins of every kind of grant, on a server that cannot hold it to reading: only one
// that can do nothing but read runs it, the script's own among them.
func TestReadOnlyLogins(t *testing.T) {
	type login struct {
		// grants give the login ME, and first is run before it is made.
		first  []string
		grants []string
		// why is what the refusal says it may do, empty for one that only reads.
		why string
		// last undoes what dropping the database, the login, and the roles does not.
		last []string
		// on has the login begin with its role turned on.
		on bool
		// namesake is what the login's name has at every host, where the login itself is made for the test's alone.
		namesake string
		// mariadb is for MariaDB alone, and public for its versions that grant to PUBLIC.
		mariadb bool
		public  bool
	}
	const unnamed = "INSERT INTO mysql.db (Host, Db, User, Select_priv, Insert_priv, Create_priv) VALUES ('%', 'unheld_every', '', 'Y', 'Y', 'Y')"
	logins := map[string]login{
		"a schema to read":          {grants: []string{"SELECT, SHOW VIEW ON unheld_login.* TO ME"}},
		"a table to read":           {grants: []string{"SELECT ON unheld_login.o TO ME"}},
		"a column to read":          {grants: []string{"SELECT (id) ON unheld_login.o TO ME"}},
		"schemas by a pattern":      {grants: []string{"SELECT ON `unheld\\_log%`.* TO ME"}},
		"the server to read":        {grants: []string{"SELECT ON *.* TO ME"}},
		"every schema in sight":     {grants: []string{"SHOW DATABASES, PROCESS ON *.* TO ME", "SELECT ON unheld_login.* TO ME"}},
		"a role that reads":         {on: true, grants: []string{"SELECT ON unheld_login.* TO unheld_outer", "unheld_outer TO ME"}},
		"all of a schema":           {grants: []string{"ALL ON unheld_login.* TO ME"}, why: "ALL PRIVILEGES on `unheld_login`.*"},
		"a schema to write":         {grants: []string{"SELECT, INSERT ON unheld_login.* TO ME"}, why: "INSERT on `unheld_login`.*"},
		"a table to write":          {grants: []string{"SELECT ON unheld_login.* TO ME", "DELETE ON unheld_login.o TO ME"}, why: "DELETE on `unheld_login`.`o`"},
		"a column to write":         {grants: []string{"SELECT (id), UPDATE (id) ON unheld_login.o TO ME"}, why: "UPDATE on `unheld_login`.`o`"},
		"a routine":                 {grants: []string{"SELECT ON unheld_login.* TO ME", "EXECUTE ON PROCEDURE unheld_login.p TO ME"}, why: "EXECUTE on PROCEDURE `unheld_login`.`p`"},
		"the server's files":        {grants: []string{"SELECT, FILE ON *.* TO ME"}, why: "FILE on *.*"},
		"temporary tables":          {grants: []string{"SELECT, CREATE TEMPORARY TABLES ON unheld_login.* TO ME"}, why: "CREATE TEMPORARY TABLES"},
		"reads it may give":         {grants: []string{"SELECT ON unheld_login.* TO ME WITH GRANT OPTION"}, why: "may give its privileges"},
		"a role it may give":        {on: true, grants: []string{"SELECT ON unheld_login.* TO unheld_outer", "unheld_outer TO ME WITH ADMIN OPTION"}, why: "may give its role"},
		"a role it has not on":      {grants: []string{"SELECT ON unheld_login.* TO ME", "UPDATE ON unheld_login.* TO unheld_outer", "unheld_outer TO ME"}, why: "by a role, it has UPDATE"},
		"a role's role":             {grants: []string{"SELECT ON unheld_login.* TO ME", "DROP ON unheld_login.* TO unheld_inner", "unheld_inner TO unheld_outer", "unheld_outer TO ME"}, why: "by a role, it has DROP"},
		"another login's rights":    {mariadb: true, grants: []string{"SELECT ON unheld_login.* TO ME", "PROXY ON 'unheld_reader'@'localhost' TO ME"}, why: "act as another login"},
		"what every login may do":   {first: []string{"CREATE DATABASE unheld_every", unnamed, "FLUSH PRIVILEGES"}, last: []string{"DELETE FROM mysql.db WHERE User = '' AND Db = 'unheld_every'", "FLUSH PRIVILEGES"}, grants: []string{"SELECT ON unheld_login.* TO ME"}, why: "lets it do more in `unheld_every` than its grants list"},
		"that, reading the server":  {first: []string{"CREATE DATABASE unheld_every", unnamed, "FLUSH PRIVILEGES"}, last: []string{"DELETE FROM mysql.db WHERE User = '' AND Db = 'unheld_every'", "FLUSH PRIVILEGES"}, grants: []string{"SELECT ON *.* TO ME"}, why: "every login do more than read in `unheld_every`"},
		"that, by a table's grant":  {first: []string{"CREATE DATABASE unheld_every", "CREATE TABLE unheld_every.t (id INT)", unnamed, "FLUSH PRIVILEGES"}, last: []string{"DELETE FROM mysql.db WHERE User = '' AND Db = 'unheld_every'", "FLUSH PRIVILEGES"}, grants: []string{"SELECT ON unheld_login.* TO ME", "SELECT ON unheld_every.t TO ME"}, why: "lets it do more in `unheld_every` than its grants list"},
		"that, every schema seen":   {first: []string{"CREATE DATABASE unheld_every", unnamed, "FLUSH PRIVILEGES"}, last: []string{"DELETE FROM mysql.db WHERE User = '' AND Db = 'unheld_every'", "FLUSH PRIVILEGES"}, grants: []string{"SHOW DATABASES ON *.* TO ME", "SELECT ON unheld_login.* TO ME"}, why: "lets it do more in `unheld_every` than its grants list"},
		"databases that are gone":   {first: []string{"INSERT INTO mysql.db (Host, Db, User, Create_priv, Insert_priv) VALUES ('%', 'test\\_%', '', 'Y', 'Y')", "FLUSH PRIVILEGES"}, last: []string{"DELETE FROM mysql.db WHERE User = '' AND Db LIKE 'test%'", "FLUSH PRIVILEGES"}, grants: []string{"SELECT ON unheld_login.* TO ME"}, why: "lets it do more in `test_dbselect` than its grants list"},
		"reads, and every view":     {grants: []string{"SHOW VIEW ON *.* TO ME", "SELECT ON unheld_login.* TO ME"}},
		"a row for another host":    {first: []string{"CREATE DATABASE unheld_every", strings.Replace(unnamed, "'%'", "'nowhere.example.com'", 1), "FLUSH PRIVILEGES"}, last: []string{"DELETE FROM mysql.db WHERE User = '' AND Db = 'unheld_every'", "FLUSH PRIVILEGES"}, grants: []string{"SELECT ON *.* TO ME"}},
		"its name elsewhere":        {namesake: "ALL ON unheld_every.*", first: []string{"CREATE DATABASE unheld_every", "CREATE TABLE unheld_every.t (id INT)"}, grants: []string{"SELECT ON *.* TO ME"}, why: "its name at another host may do more than read in `unheld_every`"},
		"that, on a table":          {namesake: "INSERT ON unheld_login.o", grants: []string{"SELECT ON *.* TO ME"}, why: "its name at another host may do more than read in `unheld_login`"},
		"that, on a routine":        {namesake: "EXECUTE ON PROCEDURE unheld_login.p", grants: []string{"SELECT ON *.* TO ME"}, why: "its name at another host may do more than read in `unheld_login`"},
		"that, unread":              {namesake: "ALL ON unheld_every.*", first: []string{"CREATE DATABASE unheld_every", "CREATE TABLE unheld_every.t (id INT)"}, grants: []string{"SELECT ON unheld_login.* TO ME"}, why: "lets it do more in `unheld_every` than its grants list"},
		"its name, that only reads": {namesake: "SELECT, SHOW VIEW ON unheld_login.*", grants: []string{"SELECT ON *.* TO ME"}},
		"a schema of another case":  {first: []string{"CREATE DATABASE UNHELD_LOGIN", "CREATE TABLE UNHELD_LOGIN.t (id INT)", strings.Replace(unnamed, "unheld_every", "UNHELD_LOGIN", 1), "FLUSH PRIVILEGES"}, last: []string{"DROP DATABASE UNHELD_LOGIN", "DELETE FROM mysql.db WHERE User = '' AND Db = 'UNHELD_LOGIN'", "FLUSH PRIVILEGES"}, grants: []string{"SELECT ON unheld_login.* TO ME"}, why: "lets it do more in `UNHELD_LOGIN` than its grants list"},
		"a grant to PUBLIC":         {public: true, first: []string{"CREATE DATABASE unheld_every", "GRANT INSERT ON unheld_every.* TO PUBLIC"}, last: []string{"REVOKE INSERT ON unheld_every.* FROM PUBLIC"}, grants: []string{"SELECT ON unheld_login.* TO ME"}, why: "INSERT on `unheld_every`.*, which this server gives every login"},
		"a grant to PUBLIC to read": {public: true, first: []string{"CREATE DATABASE unheld_every", "GRANT SELECT ON unheld_every.* TO PUBLIC"}, last: []string{"REVOKE SELECT ON unheld_every.* FROM PUBLIC"}, grants: []string{"SELECT ON unheld_login.* TO ME"}},
	}
	unheldServers(t, func(t *testing.T, raw string, mariadb bool) {
		ctx := t.Context()
		root := enginetest.OpenURL(t, Driver{}, raw)
		// from is where the server finds the test to come from.
		var from string
		if err := dbOf(root).db.QueryRowContext(ctx, "SELECT SUBSTRING_INDEX(USER(), '@', -1)").Scan(&from); err != nil {
			t.Fatal(err)
		}
		drop := []string{
			"DROP DATABASE IF EXISTS unheld_every", "DROP USER IF EXISTS 'unheld_reader'@'%'", "DROP USER IF EXISTS 'unheld_reader'@'" + from + "'",
			"DROP ROLE IF EXISTS unheld_outer", "DROP ROLE IF EXISTS unheld_inner",
		}
		clear := func(more ...string) { enginetest.Try(t, root, append(slices.Clone(drop), more...)...) }
		t.Cleanup(func() { clear("DROP DATABASE IF EXISTS unheld_login") })
		clear("DROP DATABASE IF EXISTS unheld_login")
		enginetest.Exec(t, root, "CREATE DATABASE unheld_login", "CREATE TABLE unheld_login.o (id INT PRIMARY KEY)", "INSERT INTO unheld_login.o VALUES (1), (2)", "CREATE PROCEDURE unheld_login.p() BEGIN COMMIT; SET SESSION TRANSACTION READ WRITE; DELETE FROM unheld_login.o; END")
		check := func(t *testing.T, why string) {
			t.Helper()
			opened := enginetest.OpenURL(t, Driver{}, loginURL(t, raw, "unheld_login", "unheld_reader"))
			defer opened.Close()
			var rows []string
			err := engine.Run(ctx, opened, engine.ExecParams{SQL: "SELECT id FROM o ORDER BY id", MaxRows: 10, ReadOnly: true}, func(e *dbselectv1.ExecuteQueryResponse) error {
				for _, row := range e.GetRows().GetRows() {
					rows = append(rows, row.GetCells()[0].GetText())
				}
				if e.HasFailed() {
					return errors.New(e.GetFailed().GetError().GetMessage())
				}
				return nil
			})
			var unheld *engine.NotHeldError
			switch {
			case why == "" && (err != nil || strings.Join(rows, " ") != "1 2"):
				t.Errorf("a login that only reads was refused: %v, %v, %+v", rows, err, unheld)
			case why != "" && (!errors.As(err, &unheld) || !strings.Contains(unheld.Login, why) || len(rows) > 0):
				t.Errorf("read %v, %+v, %v, want a refusal for %q", rows, unheld, err, why)
			}
			if err != nil && strings.Contains(err.Error(), "unheld_reader") {
				t.Errorf("the refusal names the login: %v", err)
			}
		}
		t.Run("the script's", func(t *testing.T) {
			scripter := enginetest.OpenURL(t, Driver{}, strings.Replace(raw, "/dbselect", "/unheld_login", 1))
			defer scripter.Close()
			script, err := scripter.(engine.LoginScripter).ReadOnlyLoginScript(ctx, engine.Login{Username: "unheld_reader", Password: "unheld_Login1"})
			if err != nil {
				t.Fatal(err)
			}
			console, err := root.Console(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer console.Close()
			enginetest.Run(t, console, script)
			check(t, "")
			db := dbOf(enginetest.OpenURL(t, Driver{}, loginURL(t, raw, "unheld_login", "unheld_reader")))
			for _, sql := range []string{"CALL p()", "SET STATEMENT tx_read_only=0 FOR DROP TABLE o", "BEGIN NOT ATOMIC COMMIT; SET SESSION TRANSACTION READ WRITE; DELETE FROM o; END"} {
				conn, err := db.db.Conn(ctx)
				if err != nil {
					t.Fatal(err)
				}
				restore, err := readOnly(false, mariadb, false, &looked{})(ctx, conn, "SELECT 1")
				if err != nil {
					t.Fatal(err)
				}
				if _, err := conn.ExecContext(ctx, sql); err == nil {
					t.Errorf("%s ran as a login that only reads", sql)
				}
				if err := restore(ctx); err != nil {
					t.Error(err)
				}
				_ = conn.Close()
			}
			check(t, "")
		})
		for name, l := range logins {
			t.Run(name, func(t *testing.T) {
				if (l.mariadb || l.public) && !mariadb || l.public && strings.HasPrefix(root.Info().ServerVersion, "10.6") {
					t.Skip("the server has no such grant")
				}
				clear()
				enginetest.Exec(t, root, "CREATE USER 'unheld_reader'@'%' IDENTIFIED BY 'unheld_Login1'", "CREATE ROLE unheld_outer", "CREATE ROLE unheld_inner")
				me := "'unheld_reader'@'%'"
				if l.namesake != "" {
					me = "'unheld_reader'@'" + from + "'"
					enginetest.Exec(t, root, "CREATE USER "+me+" IDENTIFIED BY 'unheld_Login1'")
				}
				t.Cleanup(func() { enginetest.Try(t, root, l.last...) })
				enginetest.Exec(t, root, l.first...)
				if l.namesake != "" {
					enginetest.Exec(t, root, "GRANT "+l.namesake+" TO 'unheld_reader'@'%'")
				}
				for _, g := range l.grants {
					enginetest.Exec(t, root, "GRANT "+strings.ReplaceAll(g, "ME", me))
				}
				if l.on {
					// To its own default roles MySQL adds one by TO, and MariaDB by FOR.
					to := "TO"
					if mariadb {
						to = "FOR"
					}
					enginetest.Exec(t, root, "SET DEFAULT ROLE unheld_outer "+to+" 'unheld_reader'@'%'")
				}
				check(t, l.why)
			})
		}
	})
}

// TestReadOnlyRoleKept reads a login's roles on MariaDB, which turns each on to do so, and finds the one that was on.
func TestReadOnlyRoleKept(t *testing.T) {
	unheldServers(t, func(t *testing.T, raw string, mariadb bool) {
		if !mariadb {
			t.Skip("MySQL lists a role's grants without turning it on")
		}
		ctx := t.Context()
		root := enginetest.OpenURL(t, Driver{}, raw)
		drop := []string{"DROP USER IF EXISTS 'unheld_kept'@'%'", "DROP ROLE IF EXISTS unheld_first", "DROP ROLE IF EXISTS unheld_second"}
		enginetest.Try(t, root, drop...)
		t.Cleanup(func() { enginetest.Try(t, root, drop...) })
		enginetest.Exec(t, root, "CREATE ROLE unheld_first", "CREATE ROLE unheld_second", "CREATE USER 'unheld_kept'@'%' IDENTIFIED BY 'unheld_Login1'",
			"GRANT unheld_first TO 'unheld_kept'@'%'", "GRANT unheld_second TO 'unheld_kept'@'%'")
		db := dbOf(enginetest.OpenURL(t, Driver{}, loginURL(t, raw, "", "unheld_kept")))
		for _, on := range []string{"", "unheld_first", "unheld_second"} {
			conn, err := db.db.Conn(ctx)
			if err != nil {
				t.Fatal(err)
			}
			set, role := "SET ROLE NONE", ""
			if on != "" {
				set = "SET ROLE " + on
			}
			if _, err := conn.ExecContext(ctx, set); err != nil {
				t.Fatal(err)
			}
			if why := mayWrite(ctx, conn, true, &looked{}); why != "" {
				t.Errorf("with the role %q on: %s", on, why)
			}
			if err := conn.QueryRowContext(ctx, "SELECT COALESCE(CURRENT_ROLE(), '')").Scan(&role); err != nil || role != on {
				t.Errorf("the role %q was on, and then %q: %v", on, role, err)
			}
			_ = conn.Close()
		}
	})
}

// TestReadOnlyRefused reads on a server that refuses a read-only transaction itself, as TiDB does: a login that only
// reads does, and one that may write reads nothing, for an AI client or for the customer.
func TestReadOnlyRefused(t *testing.T) {
	refused := func(t *testing.T, root engine.DB, raw string) {
		ctx := t.Context()
		drop := []string{"DROP DATABASE IF EXISTS unheld_refused", "DROP USER IF EXISTS 'unheld_reads'@'%'", "DROP USER IF EXISTS 'unheld_writes'@'%'"}
		enginetest.Try(t, root, drop...)
		t.Cleanup(func() { enginetest.Try(t, root, drop...) })
		enginetest.Exec(t, root,
			"CREATE DATABASE unheld_refused", "CREATE TABLE unheld_refused.o (id INT PRIMARY KEY)", "INSERT INTO unheld_refused.o VALUES (1), (2)",
			"CREATE USER 'unheld_reads'@'%' IDENTIFIED BY 'unheld_Login1'", "GRANT SELECT, SHOW VIEW ON unheld_refused.* TO 'unheld_reads'@'%'",
			"CREATE USER 'unheld_writes'@'%' IDENTIFIED BY 'unheld_Login1'", "GRANT ALL ON unheld_refused.* TO 'unheld_writes'@'%'")
		for login, writes := range map[string]bool{"unheld_reads": false, "unheld_writes": true} {
			opened := enginetest.OpenURL(t, Driver{}, loginURL(t, raw, "unheld_refused", login))
			for _, vouched := range []bool{false, true} {
				read := false
				err := engine.Run(ctx, opened, engine.ExecParams{SQL: "SELECT id FROM o", MaxRows: 10, ReadOnly: true, Vouched: vouched}, func(e *dbselectv1.ExecuteQueryResponse) error {
					read = read || e.HasRows()
					return nil
				})
				var unheld *engine.NotHeldError
				if read == writes || errors.As(err, &unheld) != (writes && !vouched) {
					t.Errorf("%s, vouched %t: read %t, %v", login, vouched, read, err)
				}
			}
		}
	}
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			raw := enginetest.WithoutReadOnly(t, asRoot(t, server.env))
			refused(t, enginetest.OpenURL(t, Driver{}, raw), raw)
		})
	}
	t.Run("TiDB", func(t *testing.T) {
		raw := asRoot(t, "DBSELECT_TEST_TIDB_URL")
		refused(t, enginetest.OpenURL(t, Driver{}, raw), raw)
	})
}
