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
	enginetest.Exec(t, db, "RECREATE TABLE login_test (id INTEGER)", "INSERT INTO login_test VALUES (1)")
	t.Cleanup(func() { enginetest.Exec(t, db, "DROP TABLE login_test") })
	enginetest.Login(t, enginetest.Logins{
		Scripter: db,
		Admin:    enginetest.OpenURL(t, Driver{}, enginetest.As(t, url, "SYSDBA", "dbselect-sysdba")),
		Open: func(t *testing.T, username, password string) engine.DB {
			return enginetest.OpenURL(t, Driver{}, enginetest.As(t, url, username, password))
		},
		Username: "dbselect_ai_test",
		Drop:     []string{"DROP USER dbselect_ai_test"},
		Read:     "SELECT id FROM login_test",
		Refused: []string{
			"INSERT INTO login_test VALUES (2)",
			"CREATE TABLE login_made (id INTEGER)",
			"DROP TABLE login_test",
		},
	})
}
