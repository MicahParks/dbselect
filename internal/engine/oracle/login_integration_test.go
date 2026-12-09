package oracle

import (
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestReadOnlyLogin(t *testing.T) { eachServer(t, testReadOnlyLogin) }

// testReadOnlyLogin runs the script on each release: from 23 a schema privilege, before it the block that grants
// READ on each table and view there is.
func testReadOnlyLogin(t *testing.T, s server) {
	url := s.url()
	db := open(t, s)
	enginetest.Try(t, db, "DROP VIEW login_view", "DROP TABLE login_test PURGE")
	enginetest.Exec(t, db, "CREATE TABLE login_test (id NUMBER)", "INSERT INTO login_test VALUES (1)", "COMMIT", "CREATE VIEW login_view AS SELECT id FROM login_test")
	t.Cleanup(func() { enginetest.Exec(t, db, "DROP VIEW login_view", "DROP TABLE login_test PURGE") })
	script, err := db.ReadOnlyLoginScript(t.Context(), engine.Login{Username: "dbselect_ai_test", Password: enginetest.LoginPassword})
	if err != nil {
		t.Fatal(err)
	}
	if schema, block := strings.Contains(script, "READ ANY TABLE ON SCHEMA"), strings.Contains(script, "EXECUTE IMMEDIATE 'GRANT READ ON"); schema != (s.major >= 23) || block != (s.major < 23) {
		t.Errorf("%s wrote the script of another release:\n%s", s.release, script)
	}
	enginetest.Login(t, enginetest.Logins{
		Scripter: db,
		Admin:    enginetest.OpenURL(t, Driver{}, enginetest.As(t, url, "system", "dbselect-sys")),
		Open: func(t *testing.T, username, password string) engine.DB {
			return enginetest.OpenURL(t, Driver{}, enginetest.As(t, url, username, password))
		},
		Username: "dbselect_ai_test",
		Drop:     []string{"DROP USER dbselect_ai_test CASCADE"},
		Read:     "SELECT t.id FROM dbselect.login_test t JOIN dbselect.login_view v ON v.id = t.id",
		Refused: []string{
			"INSERT INTO dbselect.login_test VALUES (2)",
			"INSERT INTO dbselect.login_view VALUES (2)",
			"SELECT id FROM dbselect.login_test FOR UPDATE",
			"CREATE TABLE login_made (id NUMBER)",
			"DROP TABLE dbselect.login_test",
		},
	})
}
