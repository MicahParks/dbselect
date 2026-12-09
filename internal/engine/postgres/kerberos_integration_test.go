package postgres

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
	"github.com/MicahParks/dbselect/internal/kerberos"
	"github.com/MicahParks/dbselect/internal/sshtunnel"
)

// kerberosParams sign in to the compose server's database kerberos at host by Kerberos.
func kerberosParams(host string, k kerberos.Params) engine.Params {
	return engine.Params{Host: host, Port: kerberosPort, Database: "kerberos", Password: "dbselect", PoolSize: 4,
		ApplicationName: "dbselect/test", ConnectTimeout: 10 * time.Second, Kerberos: &k}
}

// signedInAs opens p, sees the server name the principal its pool's connection signed in as, and signs a second
// connection in beside it.
func signedInAs(t *testing.T, tunnels *sshtunnel.Tunnels, p engine.Params) {
	t.Helper()
	db, err := openParams(t.Context(), tunnels, p, "")
	if err != nil {
		t.Fatalf("%v: %v", err, describe(err))
	}
	defer db.Close()
	held, err := db.pool.Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer held.Release()
	var signedIn string
	if err := held.QueryRow(t.Context(), "SELECT principal FROM pg_stat_gssapi WHERE pid = pg_backend_pid() AND gss_authenticated").Scan(&signedIn); err != nil || signedIn != principal {
		t.Errorf("the server saw %q: %v", signedIn, err)
	}
	second, err := db.pool.Acquire(t.Context())
	if err != nil {
		t.Fatalf("a second connection: %v", err)
	}
	second.Release()
}

// TestKerberosServers signs in to the compose server by names its principal, postgres/localhost, does not hold:
// through an SSH tunnel, whose local end names nothing, and by an IP address and an alias, each naming the principal;
// and by a krb5.conf in place of a KDC on the form.
func TestKerberosServers(t *testing.T) {
	dir := kerberosDB(t)
	password := kerberos.Params{Principal: principal, KDC: kdc, Credentials: kerberos.Password}
	named := password
	named.ServicePrincipal = "postgres/localhost"
	alias, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}

	t.Run("through an SSH tunnel, the principal the saved host's", func(t *testing.T) {
		tunnels, ssh, server := enginetest.Tunnel(t)
		p := kerberosParams("localhost", password)
		p.SSH = ssh
		signedInAs(t, tunnels, p)
		if server.Forwards() < 2 {
			t.Errorf("%d connections went through the tunnel", server.Forwards())
		}
	})
	t.Run("through an SSH tunnel by a keytab, to an IP address, the principal named", func(t *testing.T) {
		tunnels, ssh, server := enginetest.Tunnel(t)
		p := kerberosParams("127.0.0.1", kerberos.Params{Principal: principal, KDC: kdc, Credentials: kerberos.Keytab,
			Keytab: filepath.Join(dir, "dbselect.keytab"), ServicePrincipal: "postgres/localhost"})
		p.SSH = ssh
		signedInAs(t, tunnels, p)
		if server.Forwards() < 2 {
			t.Errorf("%d connections went through the tunnel", server.Forwards())
		}
	})
	t.Run("by an IP address, the principal named", func(t *testing.T) {
		signedInAs(t, nil, kerberosParams("127.0.0.1", named))
	})
	t.Run("by an alias, the machine's own name, the principal named", func(t *testing.T) {
		if addrs, err := net.LookupHost(alias); err != nil || len(addrs) == 0 {
			t.Skipf("%s does not resolve: %v", alias, err)
		}
		signedInAs(t, nil, kerberosParams(alias, named))
	})
	t.Run("a krb5.conf from KRB5_CONFIG, no KDC named", func(t *testing.T) {
		conf := filepath.Join(t.TempDir(), "krb5.conf")
		text := "[libdefaults]\n default_realm = DBSELECT.TEST\n dns_canonicalize_hostname = fallback\n[realms]\n DBSELECT.TEST = {\n  kdc = " + kdc + "\n }\n"
		if err := os.WriteFile(conf, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("KRB5_CONFIG", conf)
		signedInAs(t, nil, kerberosParams("localhost", kerberos.Params{Principal: "dbselect", Credentials: kerberos.Password}))
	})

	// The principal is the host as typed, never canonicalized: a name its principal does not hold is the client's
	// refusal, naming the principal it asked for.
	for name, host := range map[string]string{"an IP address": "127.0.0.1", "an alias": alias} {
		t.Run("by "+name+", the principal derived from it, is refused", func(t *testing.T) {
			_, err := openParams(t.Context(), nil, kerberosParams(host, password), "")
			var kerr *kerberos.Error
			if want := "postgres/" + host; !errors.As(err, &kerr) || !strings.Contains(describe(err).GetMessage(), want) {
				t.Errorf("err = %v, want Kerberos's refusal naming %s", err, want)
			}
		})
	}
}

// TestKerberosExpiry holds a connection of each pool while its tickets, which last ticketLife, end: the held
// connection stays signed in, and a new one signs in by a password or a keytab, which log in again, and not by a
// ticket cache, which only kinit renews.
func TestKerberosExpiry(t *testing.T) {
	const ticketLife = 10 * time.Second
	dir := kerberosDB(t)
	conf, cache, ends := enginetest.ShortTickets(t, ticketLife)
	tests := map[string]struct {
		params kerberos.Params
		// renews is whether a new connection signs in once the first tickets end.
		renews bool
	}{
		"a password": {params: kerberos.Params{Principal: principal, Credentials: kerberos.Password, Config: conf}, renews: true},
		"a keytab": {params: kerberos.Params{Principal: principal, Credentials: kerberos.Keytab, Config: conf,
			Keytab: filepath.Join(dir, "dbselect.keytab")}, renews: true},
		"a ticket cache": {params: kerberos.Params{Credentials: kerberos.TicketCache, Config: conf}},
	}
	pools := make(map[string]*DB)
	held := make(map[string]*pgxpool.Conn)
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
			db, err := openParams(t.Context(), nil, kerberosParams("localhost", tt.params), "")
			if err != nil {
				t.Fatalf("%s: %v: %v", name, err, describe(err))
			}
			t.Cleanup(db.Close)
			conn, err := db.pool.Acquire(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(conn.Release)
			pools[name], held[name] = db, conn
		}
	}()
	if until := time.Until(ends); until > ticketLife || until <= 0 {
		t.Fatalf("the cache's ticket ends in %s, not within %s", until, ticketLife)
	}
	t.Parallel()
	time.Sleep(time.Until(ends.Add(2 * time.Second)))

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if err := held[name].Ping(t.Context()); err != nil {
				t.Errorf("the held connection: %v", err)
			}
			var one int
			err := pools[name].pool.QueryRow(t.Context(), "SELECT 1").Scan(&one)
			if conns := pools[name].pool.Stat().TotalConns(); conns != 2 && tt.renews {
				t.Errorf("the pool has %d connections, not a new one beside the held", conns)
			}
			want := "kerberos: the ticket cache's ticket for " + principal + " ended at "
			switch {
			case tt.renews && err != nil:
				t.Fatalf("a new connection: %v", err)
			case !tt.renews && !strings.HasPrefix(describe(err).GetMessage(), want):
				t.Fatalf("a new connection: %v, want Kerberos's refusal %q", err, want)
			}
		})
	}
}
