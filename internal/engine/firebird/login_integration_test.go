package firebird

import (
	"os"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestReadOnlyLogin(t *testing.T) {
	url := os.Getenv(env)
	if url == "" {
		t.Skipf("%s is not set", env)
	}
	db := open(t)
	// Firebird runs a function of the database's own in place of a built-in one of its name.
	enginetest.Try(t, db, "DROP FUNCTION REPLACE")
	enginetest.Exec(t, db, "RECREATE TABLE login_test (id INTEGER)", "INSERT INTO login_test VALUES (1)", `RECREATE TABLE "login""s" (id INTEGER)`,
		"CREATE FUNCTION REPLACE (a VARCHAR(63), b VARCHAR(1), c VARCHAR(2)) RETURNS VARCHAR(63) AS BEGIN RETURN 'PLANTED'; END")
	t.Cleanup(func() {
		enginetest.Exec(t, db, "DROP FUNCTION REPLACE", "DROP TABLE login_test", `DROP TABLE "login""s"`)
	})
	enginetest.Login(t, enginetest.Logins{
		Scripter: db,
		Admin:    enginetest.OpenURL(t, Driver{}, enginetest.As(t, url, "SYSDBA", "dbselect-sysdba")),
		Open: func(t *testing.T, username, password string) engine.DB {
			return enginetest.OpenURL(t, Driver{}, enginetest.As(t, url, username, password))
		},
		Username: "dbselect_ai_test",
		Drop:     []string{"DROP USER dbselect_ai_test"},
		Read:     `SELECT t.id FROM login_test t WHERE NOT EXISTS (SELECT 1 FROM "login""s")`,
		Refused: []string{
			"INSERT INTO login_test VALUES (2)",
			"CREATE TABLE login_made (id INTEGER)",
			"DROP TABLE login_test",
		},
	})
}
