package clickhouse

import (
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
	"github.com/MicahParks/dbselect/internal/kerberos"
)

const (
	// kerberosEnv is the directory `just db` copies the KDC's keytab, ticket cache, and krb5.conf to.
	kerberosEnv    = "DBSELECT_TEST_KERBEROS"
	httpPortNumber = 8124
	// principal signs in to the compose ClickHouse's HTTP interface as dbselect, by its key for HTTP/localhost.
	principal = "dbselect@DBSELECT.TEST"
	kdc       = "localhost:1088"
)

// TestKerberos signs in to the compose ClickHouse by Kerberos over HTTP and HTTPS, by each of the credentials, and
// holds the server's proof of itself to each response.
func TestKerberos(t *testing.T) {
	dir := os.Getenv(kerberosEnv)
	if dir == "" || os.Getenv(env) == "" {
		t.Skipf("%s or %s is not set", env, kerberosEnv)
	}
	if _, err := os.Stat(filepath.Join(dir, "dbselect.ccache")); err != nil {
		t.Skipf("no ticket cache: just db copies one to %s", dir)
	}
	ctx := t.Context()
	password := kerberos.Params{Principal: principal, KDC: kdc, Credentials: kerberos.Password}
	signIn := func(k kerberos.Params, port uint32, mode string) engine.Params {
		return engine.Params{Host: "localhost", Port: port, Database: "dbselect", Protocol: protocolHTTP, TLSMode: mode,
			Password: "dbselect", Kerberos: &k, PoolSize: 4, ConnectTimeout: 10 * time.Second}
	}
	// signsIn opens p as dbselect, runs the pool's statements at once, each signed, and a console's SET read back,
	// its session held across requests.
	signsIn := func(t *testing.T, dr Driver, p engine.Params) {
		t.Helper()
		opened, err := dr.Open(ctx, p)
		if err != nil {
			t.Fatal(err)
		}
		db := opened.(*DB)
		defer db.Close()
		if info := db.Info(); info.Username != "dbselect" || info.Database != "dbselect" {
			t.Errorf("info = %+v", info)
		}
		done := make(chan error, 3)
		for range 3 {
			go func() {
				var user string
				done <- db.db.QueryRowContext(ctx, "SELECT currentUser()").Scan(&user)
			}()
		}
		for range 3 {
			if err := <-done; err != nil {
				t.Error(err)
			}
		}
		console, err := db.Console(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer console.Close()
		for _, sql := range []string{"SET max_threads = 3", "SELECT getSetting('max_threads')"} {
			got, err := execute(ctx, console, engine.ExecParams{SQL: sql, MaxRows: 10})
			if err != nil || got.failed() != nil {
				t.Fatal(sql, err, got.failed())
			}
			if cells := got.cells(); strings.HasPrefix(sql, "SELECT") && !slices.Equal(cells[0], []string{"3"}) {
				t.Errorf("the session = %q", cells)
			}
		}
	}

	tests := map[string]struct {
		params kerberos.Params
		cache  bool
	}{
		"a password":       {params: password},
		"a keytab":         {params: kerberos.Params{Principal: "dbselect", Realm: "DBSELECT.TEST", KDC: kdc, Credentials: kerberos.Keytab, Keytab: filepath.Join(dir, "dbselect.keytab")}},
		"kinit's ticket":   {params: kerberos.Params{Realm: "DBSELECT.TEST", KDC: kdc, Credentials: kerberos.TicketCache}, cache: true},
		"a ticket by name": {params: kerberos.Params{Principal: principal, KDC: kdc, Credentials: kerberos.TicketCache}, cache: true},
		"the server's principal named, with its realm": {params: kerberos.Params{Principal: principal, KDC: kdc, Credentials: kerberos.Password,
			ServicePrincipal: "HTTP/localhost@DBSELECT.TEST"}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if tt.cache {
				t.Setenv("KRB5CCNAME", "FILE:"+filepath.Join(dir, "dbselect.ccache"))
			}
			signsIn(t, Driver{}, signIn(tt.params, httpPortNumber, "disable"))
		})
	}

	t.Run("HTTPS under verify", func(t *testing.T) {
		if os.Getenv(tlsEnv) == "" {
			t.Skipf("%s is not set", tlsEnv)
		}
		signsIn(t, Driver{}, signIn(password, httpsPort, "verify"))
	})

	t.Run("through an SSH tunnel, by the saved host's principal", func(t *testing.T) {
		tunnels, ssh, server := enginetest.Tunnel(t)
		p := signIn(password, httpPortNumber, "disable")
		p.SSH = ssh
		before := server.Forwards()
		signsIn(t, Driver{Tunnels: tunnels}, p)
		if server.Forwards() == before {
			t.Error("nothing went through the tunnel")
		}
	})

	t.Run("the native protocol is refused", func(t *testing.T) {
		p := signIn(password, 9001, "disable")
		p.Protocol = "native"
		_, err := Driver{}.Open(ctx, p)
		if qe := describe(err); !errors.Is(err, errSettings) || !strings.Contains(qe.GetMessage(), "HTTP interface alone") {
			t.Errorf("err = %v, described as %v", err, qe)
		}
	})

	t.Run("a wrong password is Kerberos's refusal", func(t *testing.T) {
		p := signIn(password, httpPortNumber, "disable")
		p.Password = "wrong"
		_, err := Driver{}.Open(ctx, p)
		if qe := describe(err); qe == nil || !strings.HasPrefix(qe.GetMessage(), "kerberos: dbselect@DBSELECT.TEST could not log in") {
			t.Errorf("err = %v, described as %v", err, qe)
		}
	})

	t.Run("a server's principal the realm does not know", func(t *testing.T) {
		named := password
		named.ServicePrincipal = "HTTP/elsewhere"
		_, err := Driver{}.Open(ctx, signIn(named, httpPortNumber, "disable"))
		if qe := describe(err); qe == nil || !strings.Contains(qe.GetMessage(), "HTTP/elsewhere") {
			t.Errorf("err = %v, described as %v", err, qe)
		}
	})

	// A server that does not prove it holds the service's key is refused: ClickHouse's reply, dropped or changed on
	// its way by a proxy in front of it, named as the saved host so the principal is still HTTP/localhost's.
	for name, reply := range map[string]func(http.Header){
		"no reply": func(h http.Header) { h.Del("WWW-Authenticate") },
		"another reply": func(h http.Header) {
			h.Set("WWW-Authenticate", "Negotiate "+base64.StdEncoding.EncodeToString([]byte("not an AP-REP")))
		},
	} {
		t.Run("a server that sends "+name+" is refused", func(t *testing.T) {
			target, err := url.Parse("http://localhost:" + httpPort)
			if err != nil {
				t.Fatal(err)
			}
			proxy := httputil.NewSingleHostReverseProxy(target)
			proxy.ModifyResponse = func(resp *http.Response) error {
				reply(resp.Header)
				return nil
			}
			front := httptest.NewServer(proxy)
			defer front.Close()
			u, err := url.Parse(front.URL)
			if err != nil {
				t.Fatal(err)
			}
			port, err := strconv.ParseUint(u.Port(), 10, 16)
			if err != nil {
				t.Fatal(err)
			}
			_, err = Driver{}.Open(ctx, signIn(password, uint32(port), "disable"))
			if qe := describe(err); qe == nil || !strings.HasPrefix(qe.GetMessage(), "kerberos: HTTP/localhost") {
				t.Errorf("err = %v, described as %v", err, qe)
			}
		})
	}
}
