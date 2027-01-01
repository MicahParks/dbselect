package mysql

import (
	"net/url"
	"os"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// TestReadOnlyLogin runs the script of a connection to the suite's database, which reads it alone, and of one that
// names no database, which reads every user database: the suite's and login_other.
func TestReadOnlyLogin(t *testing.T) {
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			raw := os.Getenv(server.env)
			if raw == "" {
				t.Skipf("%s is not set", server.env)
			}
			db := enginetest.OpenURL(t, Driver{}, raw)
			admin := enginetest.As(t, raw, "root", "dbselect")
			root := enginetest.OpenURL(t, Driver{}, admin)
			enginetest.Exec(t, root,
				"DROP DATABASE IF EXISTS login_other", "CREATE DATABASE login_other",
				"CREATE TABLE login_other.login_test (id INT)", "INSERT INTO login_other.login_test VALUES (1)",
				"DROP TABLE IF EXISTS dbselect.login_test", "CREATE TABLE dbselect.login_test (id INT)", "INSERT INTO dbselect.login_test VALUES (1)",
			)
			t.Cleanup(func() { enginetest.Exec(t, root, "DROP TABLE dbselect.login_test", "DROP DATABASE login_other") })
			u, err := url.Parse(admin)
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
						"CREATE TABLE login_other.login_made (id INT)",
						"DROP TABLE login_other.login_test",
					},
				},
			}
			for name, tt := range tests {
				t.Run(name, func(t *testing.T) {
					enginetest.Login(t, enginetest.Logins{
						Scripter: tt.scripter,
						Admin:    root,
						Open: func(t *testing.T, username, password string) engine.DB {
							return enginetest.OpenURL(t, Driver{}, enginetest.As(t, raw, username, password))
						},
						Username: "dbselect_ai_test",
						Drop:     []string{"DROP USER IF EXISTS 'dbselect_ai_test'@'%'"},
						Read:     tt.read,
						Refused: append([]string{
							"INSERT INTO dbselect.login_test VALUES (2)",
							"CREATE TABLE dbselect.login_made (id INT)",
							"CREATE TEMPORARY TABLE dbselect.login_made (id INT)",
							"DROP TABLE dbselect.login_test",
						}, tt.refused...),
					})
				})
			}
		})
	}
}
