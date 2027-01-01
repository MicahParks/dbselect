package mysql

import (
	"os"
	"strconv"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestRunOnMany(t *testing.T) {
	t.Parallel()
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			server.ends(t)
			t.Parallel()
			raw := os.Getenv(server.env)
			if raw == "" {
				t.Skipf("%s is not set", server.env)
			}
			url := enginetest.As(t, raw, "root", "dbselect")
			admin := enginetest.OpenURL(t, Driver{}, url)
			enginetest.RunsOnMany(t, enginetest.Fleet{
				Driver: Driver{},
				Make: func(t *testing.T, n int, statements ...string) engine.Params {
					name := "dbselect_many_" + strconv.Itoa(n)
					drop := "DROP DATABASE IF EXISTS " + name
					enginetest.Exec(t, admin, drop, "CREATE DATABASE "+name)
					t.Cleanup(func() { enginetest.Exec(t, admin, drop) })
					made := enginetest.Database(t, url, name)
					db := enginetest.OpenURL(t, Driver{}, made)
					enginetest.Exec(t, db, statements...)
					db.Close()
					return engine.Params{URL: made}
				},
				Refused: enginetest.SignedOut(t),
				Down:    enginetest.Unreachable(t),
				Beside:  "dbselect_many_1",
				Bump:    "CREATE FUNCTION bump() RETURNS INT DETERMINISTIC MODIFIES SQL DATA BEGIN INSERT INTO accounts VALUES (9, 'f'); RETURN 1; END",
				Call:    "SELECT bump()",
				Writes: []string{
					"SET GLOBAL max_connections = @@global.max_connections", "REPLACE INTO accounts VALUES (9, 'w')",
					"SELECT 1 INTO OUTFILE '/nowhere/x'", "SELECT 1 /*!50000 INTO OUTFILE '/nowhere/x' */",
					"SELECT 1 /*M! INTO OUTFILE '/nowhere/x' */", "SELECT 1--1 INTO OUTFILE '/nowhere/x'",
					"LOAD DATA INFILE '/nowhere/x' INTO TABLE accounts", "HANDLER accounts OPEN",
				},
			})
			databases, err := admin.(engine.RunDatabaseLister).RunDatabases(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			for _, d := range databases {
				if isSystem(d.GetName()) {
					t.Errorf("the system's database %s is listed", d.GetName())
				}
			}
		})
	}
}
