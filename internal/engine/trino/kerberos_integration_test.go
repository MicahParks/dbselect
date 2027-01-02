package trino

import (
	neturl "net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
	"github.com/MicahParks/dbselect/internal/kerberos"
)

// TestKerberosExpiry signs each statement of a pool in while its tickets, which last ticketLife, end: a password or
// a keytab logs in again, and a ticket cache's, which only kinit renews, is refused as Kerberos's.
func TestKerberosExpiry(t *testing.T) {
	const ticketLife = 10 * time.Second
	dir := os.Getenv(kerberosEnv)
	if dir == "" || os.Getenv(env) == "" {
		t.Skipf("%s or %s is not set", env, kerberosEnv)
	}
	conf, cache, ends := enginetest.ShortTickets(t, ticketLife)
	tests := map[string]struct {
		params kerberos.Params
		// renews is whether a statement signs in once the first tickets end.
		renews bool
	}{
		"a password": {params: kerberos.Params{Principal: principal, Credentials: kerberos.Password, Config: conf}, renews: true},
		"a keytab": {params: kerberos.Params{Principal: principal, Credentials: kerberos.Keytab, Config: conf,
			Keytab: filepath.Join(dir, "dbselect.keytab")}, renews: true},
		"a ticket cache": {params: kerberos.Params{Credentials: kerberos.TicketCache, Config: conf}},
	}
	pools := make(map[string]*DB)
	// KRB5CCNAME names the cache while no other test runs, before this one waits beside them, which t.Setenv bars.
	func() {
		before, had := os.LookupEnv("KRB5CCNAME")
		_ = os.Setenv("KRB5CCNAME", "FILE:"+cache)
		defer func() {
			if had {
				_ = os.Setenv("KRB5CCNAME", before)
			} else {
				_ = os.Unsetenv("KRB5CCNAME")
			}
		}()
		for name, tt := range tests {
			k := tt.params
			opened, err := Driver{}.Open(t.Context(), engine.Params{Host: "localhost", Port: httpsPort, Database: "memory",
				TLSMode: "require", Password: "dbselect", Kerberos: &k, PoolSize: 4, ConnectTimeout: 10 * time.Second})
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			t.Cleanup(opened.Close)
			pools[name] = opened.(*DB)
		}
	}()
	if until := time.Until(ends); until > ticketLife || until <= 0 {
		t.Fatalf("the cache's ticket ends in %s, not within %s", until, ticketLife)
	}
	t.Parallel()
	time.Sleep(time.Until(ends.Add(2 * time.Second)))

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			db := pools[name]
			var user string
			err := db.db.QueryRowContext(t.Context(), "SELECT current_user").Scan(&user)
			want := "kerberos: the ticket cache's ticket for " + principal + " ended at "
			switch {
			case tt.renews && (err != nil || user != principal):
				t.Fatalf("current_user = %q: %v", user, err)
			case !tt.renews && !strings.HasPrefix(db.Describe(err).GetMessage(), want):
				t.Fatalf("err = %v, described as %v, want %q", err, db.Describe(err), want)
			}
		})
	}
}

// TestKerberosCoordinator signs in to trino-kerberos, whose principal is HTTP/localhost and which maps it to its
// short name, directly and behind trino-lb, a load balancer that ends TLS, by each of the credentials.
func TestKerberosCoordinator(t *testing.T) {
	dir := os.Getenv(kerberosEnv)
	coordinator, balanced := os.Getenv("DBSELECT_TEST_TRINO_KERBEROS_URL"), os.Getenv("DBSELECT_TEST_TRINO_LB_URL")
	if dir == "" || coordinator == "" || balanced == "" || os.Getenv(tlsEnv) == "" {
		t.Skipf("%s, %s, DBSELECT_TEST_TRINO_KERBEROS_URL, or DBSELECT_TEST_TRINO_LB_URL is not set", kerberosEnv, tlsEnv)
	}
	signIn := func(t *testing.T, server string, k kerberos.Params) engine.Params {
		t.Helper()
		u, err := neturl.Parse(server)
		if err != nil {
			t.Fatal(err)
		}
		port, err := strconv.ParseUint(u.Port(), 10, 16)
		if err != nil {
			t.Fatal(err)
		}
		return engine.Params{Host: u.Hostname(), Port: uint32(port), Database: "memory", TLSMode: "verify", Password: "dbselect",
			Kerberos: &k, PoolSize: 4, ConnectTimeout: 10 * time.Second}
	}
	named := func(k kerberos.Params) kerberos.Params {
		k.ServicePrincipal = "HTTP/localhost"
		return k
	}
	credentials := map[string]struct {
		params kerberos.Params
		cache  bool
	}{
		"a password": {params: kerberos.Params{Principal: principal, KDC: kdc, Credentials: kerberos.Password}},
		"a keytab": {params: kerberos.Params{Principal: principal, KDC: kdc, Credentials: kerberos.Keytab,
			Keytab: filepath.Join(dir, "dbselect.keytab")}},
		"kinit's ticket": {params: kerberos.Params{Realm: "DBSELECT.TEST", KDC: kdc, Credentials: kerberos.TicketCache}, cache: true},
	}
	servers := map[string]string{"directly": coordinator, "behind a load balancer that ends TLS": balanced}
	// Its health says that it started. The first query it is ever asked loads its planner, for longer than a sign-in waits.
	first := signIn(t, coordinator, named(credentials["a password"].params))
	first.ConnectTimeout = time.Minute
	warmed, err := Driver{}.Open(t.Context(), first)
	if err != nil {
		t.Fatal(err)
	}
	warmed.Close()
	for where, server := range servers {
		for name, tt := range credentials {
			t.Run(where+", by "+name, func(t *testing.T) {
				if tt.cache {
					t.Setenv("KRB5CCNAME", "FILE:"+filepath.Join(dir, "dbselect.ccache"))
				}
				opened, err := Driver{}.Open(t.Context(), signIn(t, server, named(tt.params)))
				if err != nil {
					t.Fatalf("%v: %v", err, describe(err))
				}
				db := opened.(*DB)
				defer db.Close()
				if info := db.Info(); info.Username != "dbselect" {
					t.Errorf("signed in as %q, not the principal's short name", info.Username)
				}
				// Each statement is signed, and its every page fetched at the URI the coordinator names.
				done := make(chan error, 3)
				for range 3 {
					go func() {
						var rows int
						done <- db.db.QueryRowContext(t.Context(), "SELECT count(*) FROM tpch.tiny.lineitem").Scan(&rows)
					}()
				}
				for range 3 {
					if err := <-done; err != nil {
						t.Error(err)
					}
				}
			})
		}
	}

	t.Run("the principal derived from the host, trino/localhost, is the coordinator's refusal", func(t *testing.T) {
		_, err := Driver{}.Open(t.Context(), signIn(t, balanced, kerberos.Params{Principal: principal, KDC: kdc, Credentials: kerberos.Password}))
		if qe := describe(err); qe == nil || qe.GetCode() != "401" {
			t.Errorf("err = %v, described as %v", err, qe)
		}
	})
}
