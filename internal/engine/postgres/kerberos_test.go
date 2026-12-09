package postgres

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/kerberos"
)

const (
	// kerberosEnv is the directory `just db` copies the KDC's keytab, ticket cache, and krb5.conf to.
	kerberosEnv = "DBSELECT_TEST_KERBEROS"
	principal   = "dbselect@DBSELECT.TEST"
	kdc         = "localhost:1088"
)

// kerberosDB is the directory of the compose realm's files, for the database kerberos, which the compose pg_hba.conf
// signs in to by Kerberos alone and dev/postgres-init.sql makes.
func kerberosDB(t *testing.T) string {
	t.Helper()
	dir := os.Getenv(kerberosEnv)
	if dir == "" || os.Getenv("DBSELECT_TEST_DATABASE_URL") == "" {
		t.Skipf("DBSELECT_TEST_DATABASE_URL or %s is not set", kerberosEnv)
	}
	if _, err := os.Stat(filepath.Join(dir, "dbselect.ccache")); err != nil {
		t.Skipf("no ticket cache: just db copies one to %s", dir)
	}
	return dir
}

// kerberosPort is the compose PostgreSQL's, whose pg_hba.conf signs in to its database kerberos by Kerberos alone.
const kerberosPort = 5433

func openKerberos(ctx context.Context, username string, k kerberos.Params) (*DB, error) {
	return openParams(ctx, nil, engine.Params{
		Host:            "localhost",
		Port:            kerberosPort,
		Database:        "kerberos",
		Username:        username,
		Password:        "dbselect",
		PoolSize:        4,
		ApplicationName: "dbselect/test",
		ConnectTimeout:  10 * time.Second,
		Kerberos:        &k,
	}, "")
}

func TestKerberos(t *testing.T) {
	dir := kerberosDB(t)
	keytab := kerberos.Params{Principal: "dbselect", Realm: "DBSELECT.TEST", KDC: kdc, Credentials: kerberos.Keytab, Keytab: filepath.Join(dir, "dbselect.keytab")}
	tests := map[string]struct {
		username string
		params   kerberos.Params
		cache    bool
		role     string
	}{
		"a password":                 {params: kerberos.Params{Principal: principal, KDC: kdc, Credentials: kerberos.Password}, role: "dbselect"},
		"a keytab":                   {params: keytab, role: "dbselect"},
		"kinit's ticket":             {params: kerberos.Params{Realm: "DBSELECT.TEST", KDC: kdc, Credentials: kerberos.TicketCache}, cache: true, role: "dbselect"},
		"a role pg_ident.conf maps":  {username: "kerberos_reader", params: keytab, role: "kerberos_reader"},
		"a server principal by name": {params: kerberos.Params{Principal: principal, KDC: kdc, Credentials: kerberos.Password, ServicePrincipal: "postgres/localhost@DBSELECT.TEST"}, role: "dbselect"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			testKerberos(t, dir, tt.username, tt.params, tt.cache, tt.role)
		})
	}
}

// testKerberos signs in to the database kerberos as role, and three of the pool's connections and a console after
// it.
func testKerberos(t *testing.T, dir string, username string, params kerberos.Params, cache bool, role string) {
	if cache {
		t.Setenv("KRB5CCNAME", "FILE:"+filepath.Join(dir, "dbselect.ccache"))
	}
	db, err := openKerberos(t.Context(), username, params)
	if err != nil {
		t.Fatalf("%v: %v", err, describe(err))
	}
	defer db.Close()
	if db.Info().Username != role {
		t.Errorf("signed in as %s, not %s", db.Info().Username, role)
	}
	var signedIn string
	if err := db.pool.QueryRow(t.Context(), "SELECT principal FROM pg_stat_gssapi WHERE pid = pg_backend_pid() AND gss_authenticated").Scan(&signedIn); err != nil || signedIn != principal {
		t.Errorf("the server saw %q: %v", signedIn, err)
	}
	// The pool's next connections sign in again, at once, and a console signs in on its own.
	done := make(chan error, 3)
	for range 3 {
		go func() {
			conn, err := db.pool.Acquire(t.Context())
			if err == nil {
				err = conn.Conn().PgConn().Exec(t.Context(), "SELECT 1").Close()
				conn.Hijack().Close(t.Context())
			}
			done <- err
		}()
	}
	for range 3 {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	console, err := pgx.ConnectConfig(t.Context(), db.console)
	if err != nil {
		t.Fatalf("console: %v", err)
	}
	console.Close(t.Context())
}

func TestKerberosRefused(t *testing.T) {
	dir := kerberosDB(t)
	keytab := kerberos.Params{Principal: principal, KDC: kdc, Credentials: kerberos.Keytab, Keytab: filepath.Join(dir, "dbselect.keytab")}
	tests := map[string]struct {
		username string
		params   kerberos.Params
		// client is a refusal the client makes, a kerberos.Error; else the server's.
		client bool
	}{
		"a role pg_ident.conf does not map": {username: "kerberos_stranger", params: keytab},
		"a wrong password":                  {params: kerberos.Params{Principal: principal, KDC: kdc, Credentials: kerberos.Password}, client: true},
		"a server principal with no key":    {params: kerberos.Params{Principal: principal, KDC: kdc, Credentials: kerberos.Keytab, Keytab: keytab.Keytab, ServicePrincipal: "postgres/elsewhere"}, client: true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			testKerberosRefused(t, tt.username, tt.params, tt.client)
		})
	}
}

// testKerberosRefused tries to sign in to the database kerberos, which the client refuses where client is true,
// else the server.
func testKerberosRefused(t *testing.T, username string, params kerberos.Params, client bool) {
	k := params
	p := engine.Params{Host: "localhost", Port: kerberosPort, Database: "kerberos", Username: username, Password: "wrong", ConnectTimeout: 10 * time.Second, Kerberos: &k}
	db, err := openParams(t.Context(), nil, p, "")
	if err == nil {
		db.Close()
		t.Fatal("signed in")
	}
	var kerr *kerberos.Error
	if errors.As(err, &kerr) != client {
		t.Fatalf("refused by the wrong side: %v", err)
	}
	if describe(err) == nil {
		t.Errorf("%v is not described", err)
	}
}

// TestKerberosKeys proves each pool signs in with its own Initiator: another's, registered later and unable to log
// in, neither reaches it nor is reached by it.
func TestKerberosKeys(t *testing.T) {
	dir := kerberosDB(t)
	keytab := kerberos.Params{Principal: principal, KDC: kdc, Credentials: kerberos.Keytab, Keytab: filepath.Join(dir, "dbselect.keytab")}
	db, err := openKerberos(t.Context(), "", keytab)
	if err != nil {
		t.Fatalf("%v: %v", err, describe(err))
	}
	defer db.Close()
	ghost, err := kerberos.New(kerberos.Params{Principal: "ghost@DBSELECT.TEST", KDC: kdc, Credentials: kerberos.Password}, "ghost")
	if err != nil {
		t.Fatal(err)
	}
	key := register(ghost)
	defer unregister(key)

	ok, err := pgx.ConnectConfig(t.Context(), db.console)
	if err != nil {
		t.Fatalf("the pool's own key: %v", err)
	}
	ok.Close(t.Context())

	other := db.console.Copy()
	other.KerberosSpn = spnKeyed(key, "postgres/localhost")
	if conn, err := pgx.ConnectConfig(t.Context(), other); err == nil {
		conn.Close(t.Context())
		t.Fatal("signed in with the ghost's key")
	} else if kerr := (*kerberos.Error)(nil); !errors.As(err, &kerr) {
		t.Fatalf("the ghost's key failed for another reason: %v", err)
	}

	db.Close()
	closed := db.console.Copy()
	if conn, err := pgx.ConnectConfig(t.Context(), closed); err == nil {
		conn.Close(t.Context())
		t.Fatal("a closed pool's key signed in")
	}
}

func TestGSSKey(t *testing.T) {
	tests := map[string]string{
		"no key":     "postgres/localhost",
		"an unknown": "nokey|postgres/localhost",
		"an empty":   "|postgres/localhost",
	}
	for name, spn := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := (&gss{}).GetInitTokenFromSPN(spn); err == nil {
				t.Error("a token")
			}
		})
	}
	if _, _, err := (&gss{}).Continue(nil); err == nil {
		t.Error("a reply before the request was taken")
	}
}
