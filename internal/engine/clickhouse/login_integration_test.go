package clickhouse

import (
	"net/url"
	"os"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// TestReadOnlyLogin runs the script of a connection to the suite's database, which reads it alone, and of one that
// names no database, whose session is in default and which reads every user database: the suite's and login_other.
func TestReadOnlyLogin(t *testing.T) {
	raw := os.Getenv(env)
	if raw == "" {
		t.Skipf("%s is not set", env)
	}
	db := enginetest.OpenURL(t, Driver{}, raw)
	adminURL := enginetest.As(t, raw, "dbselect_admin", "dbselect")
	admin := enginetest.OpenURL(t, Driver{}, adminURL)
	enginetest.Exec(t, admin,
		"DROP DATABASE IF EXISTS login_other", "CREATE DATABASE login_other",
		"CREATE TABLE login_other.login_test (id Int32) ENGINE = MergeTree ORDER BY id", "INSERT INTO login_other.login_test VALUES (1)",
		"DROP TABLE IF EXISTS dbselect.login_test", "CREATE TABLE dbselect.login_test (id Int32) ENGINE = MergeTree ORDER BY id", "INSERT INTO dbselect.login_test VALUES (1)",
	)
	t.Cleanup(func() { enginetest.Exec(t, admin, "DROP TABLE dbselect.login_test", "DROP DATABASE login_other") })
	u, err := url.Parse(adminURL)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = ""
	tests := map[string]struct {
		scripter engine.DB
		read     string
		refused  []string
	}{
		"the connection's database": {
			scripter: db,
			read:     "SELECT id FROM dbselect.login_test",
			refused:  []string{"SELECT id FROM login_other.login_test"},
		},
		"no database named": {
			scripter: enginetest.OpenURL(t, Driver{}, u.String()),
			read:     "SELECT a.id FROM dbselect.login_test a JOIN login_other.login_test b ON b.id = a.id",
			refused: []string{
				"INSERT INTO login_other.login_test VALUES (2)",
				"ALTER TABLE login_other.login_test DELETE WHERE id = 1",
				"CREATE TABLE login_other.login_made (id Int32) ENGINE = Memory",
				"DROP TABLE login_other.login_test",
			},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			enginetest.Login(t, enginetest.Logins{
				Scripter: tt.scripter,
				Admin:    admin,
				Open: func(t *testing.T, username, password string) engine.DB {
					return enginetest.OpenURL(t, Driver{}, enginetest.As(t, raw, username, password))
				},
				Username: "dbselect_ai_test",
				Drop:     []string{"DROP USER IF EXISTS dbselect_ai_test"},
				Read:     tt.read,
				Refused: append([]string{
					"INSERT INTO dbselect.login_test VALUES (2)",
					"ALTER TABLE dbselect.login_test DELETE WHERE id = 1",
					"CREATE TABLE dbselect.login_made (id Int32) ENGINE = Memory",
					"CREATE TEMPORARY TABLE login_made (id Int32)",
					"DROP TABLE dbselect.login_test",
				}, tt.refused...),
			})
		})
	}
}
