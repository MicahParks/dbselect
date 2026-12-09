package postgres

import (
	"os"
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestReadOnlyLogin(t *testing.T) { eachServer(t, testReadOnlyLogin) }

// testReadOnlyLogin runs the script on each release. Before 15 every role may create in public, which the
// read-only default alone holds: the script says so, and the login creates there once it turns the default off.
func testReadOnlyLogin(t *testing.T, url string) {
	if serverOf(url).pooler {
		t.Skip("roles are the cluster's, and the server's own run makes them")
	}
	db := enginetest.OpenURL(t, Driver{}, url)
	enginetest.Exec(t, db, "DROP TABLE IF EXISTS public.login_test", "CREATE TABLE public.login_test (id INT)", "INSERT INTO public.login_test VALUES (1)")
	t.Cleanup(func() { enginetest.Exec(t, db, "DROP TABLE public.login_test") })
	script, err := db.(engine.LoginScripter).ReadOnlyLoginScript(t.Context(), engine.Login{Username: "dbselect_ai_test", Password: enginetest.LoginPassword})
	if err != nil {
		t.Fatal(err)
	}
	publicCreates := major(db.Info().ServerVersion) < 15
	if strings.Contains(script, "REVOKE CREATE ON SCHEMA public FROM PUBLIC") != publicCreates {
		t.Errorf("PostgreSQL %s: the script's word on public's CREATE is wrong:\n%s", db.Info().ServerVersion, script)
	}
	refused := []string{
		"INSERT INTO login_test VALUES (2)",
		"SET default_transaction_read_only = off; INSERT INTO login_test VALUES (2)",
		"CREATE TABLE pgtest.login_made (id INT)",
		"DROP TABLE login_test",
	}
	var runs []string
	if creates := "SET default_transaction_read_only = off; CREATE TABLE public.login_made (id INT)"; publicCreates {
		runs = append(runs, creates)
	} else {
		refused = append(refused, creates)
	}
	enginetest.Login(t, enginetest.Logins{
		Scripter: db,
		Admin:    db,
		Open: func(t *testing.T, username, password string) engine.DB {
			return enginetest.OpenURL(t, Driver{}, enginetest.As(t, url, username, password))
		},
		Username: "dbselect_ai_test",
		Drop: []string{
			"DROP OWNED BY dbselect_ai_test",
			"DROP ROLE IF EXISTS dbselect_ai_test",
		},
		Read:    "SELECT id FROM login_test",
		Refused: refused,
		Runs:    runs,
	})
}

// TestCockroachReadOnlyLogin runs the script on the secure node, whose PASSWORD an insecure node refuses, as an admin.
// CockroachDB lets every role create in public, as PostgreSQL did before 15, which the script leaves to the customer.
func TestCockroachReadOnlyLogin(t *testing.T) {
	raw := os.Getenv(cockroachTLSEnv)
	if raw == "" {
		t.Skipf("%s is not set", cockroachTLSEnv)
	}
	db := enginetest.OpenURL(t, Driver{}, raw)
	enginetest.Exec(t, db, "DROP TABLE IF EXISTS public.login_test", "CREATE TABLE public.login_test (id INT8 PRIMARY KEY)", "INSERT INTO public.login_test VALUES (1)")
	t.Cleanup(func() { enginetest.Exec(t, db, "DROP TABLE public.login_test") })
	script, err := db.(engine.LoginScripter).ReadOnlyLoginScript(t.Context(), engine.Login{Username: "dbselect_ai_test", Password: enginetest.LoginPassword})
	if err != nil || !strings.Contains(script, "REVOKE CREATE ON SCHEMA public FROM PUBLIC") {
		t.Fatalf("the script leaves out public's CREATE: %v\n%s", err, script)
	}
	schemas, err := engine.UserSchemas(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	// DROP OWNED BY leaves the default privileges another role granted it, which keep the role from being dropped.
	revoke := "ALTER DEFAULT PRIVILEGES IN SCHEMA "
	for i, schema := range schemas {
		if i > 0 {
			revoke += ", "
		}
		revoke += ident(schema)
	}
	revoke += " REVOKE ALL ON TABLES FROM dbselect_ai_test"
	enginetest.Login(t, enginetest.Logins{
		Scripter: db,
		Admin:    enginetest.OpenURL(t, Driver{}, cockroachAs(t, raw, "dbselect_admin")),
		Open: func(t *testing.T, username, password string) engine.DB {
			return enginetest.OpenURL(t, Driver{}, enginetest.As(t, raw, username, password))
		},
		Username: "dbselect_ai_test",
		Drop: []string{
			revoke,
			"DROP OWNED BY dbselect_ai_test",
			"DROP ROLE IF EXISTS dbselect_ai_test",
		},
		Read: "SELECT id FROM login_test",
		// Last, the read-only default turned off: public's CREATE would let the login make a table after it.
		Refused: []string{
			"INSERT INTO login_test VALUES (2)",
			"CREATE TABLE login_made (id INT8)",
			"DROP TABLE login_test",
			"SET default_transaction_read_only = off; INSERT INTO login_test VALUES (2)",
		},
	})
}
