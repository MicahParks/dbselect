package oracle

import (
	"strconv"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestRunOnMany(t *testing.T) {
	t.Parallel()
	eachEnd(t, testRunOnMany)
}

// testRunOnMany makes a user where the other engines make a database: the server has one pluggable database, and a
// tenant of Oracle's is as often a schema.
func testRunOnMany(t *testing.T, s server) {
	url := s.url()
	admin := enginetest.OpenURL(t, Driver{}, enginetest.As(t, url, "system", "dbselect-sys"))
	const password = "Many-pass-1"
	enginetest.RunsOnMany(t, enginetest.Fleet{
		Driver: Driver{},
		Make: func(t *testing.T, n int, statements ...string) engine.Params {
			name := "DBSELECT_MANY_" + strconv.Itoa(n)
			drop := "DROP USER " + name + " CASCADE"
			enginetest.Try(t, admin, drop)
			enginetest.Exec(t, admin, `CREATE USER `+name+` IDENTIFIED BY "`+password+`" QUOTA UNLIMITED ON users DEFAULT TABLESPACE users`,
				"GRANT CREATE SESSION, CREATE TABLE TO "+name)
			t.Cleanup(func() { enginetest.Exec(t, admin, drop) })
			made := enginetest.As(t, url, name, password)
			db := enginetest.OpenURL(t, Driver{}, made)
			enginetest.ExecCommitted(t, db, statements...)
			db.Close()
			return engine.Params{URL: made}
		},
		Refused: enginetest.SignedOut(t),
		Down:    enginetest.Unreachable(t),
		Writes: []string{
			"EXPLAIN PLAN FOR SELECT 1 FROM dual", "WITH FUNCTION f RETURN NUMBER IS BEGIN p; RETURN 1; END; SELECT f FROM dual",
			"SELECT id FROM accounts FOR UPDATE", "DECLARE x INT; BEGIN NULL; END;", "SELECT s.NEXTVAL FROM dual",
		},
	})
}
