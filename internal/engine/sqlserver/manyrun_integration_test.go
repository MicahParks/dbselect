package sqlserver

import (
	"net/url"
	"strconv"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestRunOnMany(t *testing.T) {
	t.Parallel()
	eachServer(t, testRunOnMany)
}

func testRunOnMany(t *testing.T, _, raw string) {
	as := enginetest.As(t, raw, "sa", "Dbselect-sa-1")
	admin := enginetest.OpenURL(t, Driver{}, as)
	enginetest.RunsOnMany(t, enginetest.Fleet{
		Driver: Driver{},
		Make: func(t *testing.T, n int, statements ...string) engine.Params {
			name := "dbselect_many_" + strconv.Itoa(n)
			drop := "IF DB_ID('" + name + "') IS NOT NULL BEGIN ALTER DATABASE " + name + " SET SINGLE_USER WITH ROLLBACK IMMEDIATE DROP DATABASE " + name + " END"
			enginetest.Exec(t, admin, drop, "CREATE DATABASE "+name)
			t.Cleanup(func() { enginetest.Exec(t, admin, drop) })
			u, err := url.Parse(as)
			if err != nil {
				t.Fatal(err)
			}
			query := u.Query()
			query.Set("database", name)
			u.RawQuery = query.Encode()
			db := enginetest.OpenURL(t, Driver{}, u.String())
			enginetest.Exec(t, db, statements...)
			db.Close()
			return engine.Params{URL: u.String()}
		},
		Refused: enginetest.SignedOut(t),
		Down:    enginetest.Unreachable(t),
		Beside:  "dbselect_many_1",
		// A T-SQL statement needs no semicolon before the next, so a batch may write after its query.
		Writes: []string{
			"SELECT 1 AS x EXEC sp_who", "SELECT 1 AS x DISABLE TRIGGER t ON accounts", "SELECT 1 AS x DBCC USEROPTIONS",
			"SELECT 1 AS x RECEIVE * FROM q",
			"SELECT 1 AS x DENY SELECT ON accounts TO public", "sp_rename 'accounts', 'moved'", "DECLARE @x INT SELECT @x",
			"SELECT 1 AS x SET NOCOUNT ON", "SELECT NEXT VALUE FOR s",
		},
		Harmful: []string{"SELECT 1 AS x SHUTDOWN", "SELECT 1 AS x BACKUP DATABASE master TO DISK = 'x'", "SELECT 1 AS x DBCC FREEPROCCACHE"},
	})
}
