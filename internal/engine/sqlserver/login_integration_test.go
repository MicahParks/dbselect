package sqlserver

import (
	"testing"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestReadOnlyLogin(t *testing.T) {
	eachServer(t, testReadOnlyLogin)
}

func testReadOnlyLogin(t *testing.T, _, url string) {
	db := enginetest.OpenURL(t, Driver{}, url)
	enginetest.Exec(t, db, "DROP TABLE IF EXISTS login_test", "CREATE TABLE login_test (id INT)", "INSERT INTO login_test VALUES (1)")
	t.Cleanup(func() { enginetest.Exec(t, db, "DROP TABLE login_test") })
	enginetest.Login(t, enginetest.Logins{
		Scripter: db,
		Admin:    enginetest.OpenURL(t, Driver{}, enginetest.As(t, url, "sa", "Dbselect-sa-1")),
		Open: func(t *testing.T, username, password string) engine.DB {
			return enginetest.OpenURL(t, Driver{}, enginetest.As(t, url, username, password))
		},
		Username: "dbselect_ai_test",
		Drop: []string{
			"USE dbselect; DROP USER IF EXISTS dbselect_ai_test",
			"IF SUSER_ID('dbselect_ai_test') IS NOT NULL DROP LOGIN dbselect_ai_test",
		},
		Read: "SELECT id FROM dbo.login_test",
		Refused: []string{
			"INSERT INTO dbo.login_test VALUES (2)",
			"CREATE TABLE dbo.login_made (id INT)",
			"DROP TABLE dbo.login_test",
		},
	})
}
