package clickhouse

import (
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

const (
	// tlsEnv is the directory `just db` copies the test CA to, which SSL_CERT_DIR names so the suite trusts it.
	tlsEnv = "DBSELECT_TEST_TLS"
	// The compose ClickHouse's native protocol and HTTP under TLS, on the test CA's certificate for localhost and
	// 127.0.0.1, and its HTTP behind nginx under /clickhouse.
	nativeTLSPort = 9441
	httpsPort     = 8444
	proxyPort     = 8125
	// maxSession is the compose server's max_session_timeout, its image's default.
	maxSession = 3600
)

// TestTransports opens the compose ClickHouse under each TLS mode and protocol, through an SSH tunnel, and behind a
// reverse proxy, and holds an HTTP session to the server's longest for a login that may read no system table.
func TestTransports(t *testing.T) {
	if os.Getenv(env) == "" {
		t.Skipf("%s is not set", env)
	}
	ctx := t.Context()
	fields := func(protocol, host string, port uint32, mode string) engine.Params {
		return engine.Params{Host: host, Port: port, Database: "dbselect", Username: "dbselect", Password: "dbselect",
			Protocol: protocol, TLSMode: mode, PoolSize: 4, ConnectTimeout: 10 * time.Second}
	}
	opens := func(t *testing.T, dr Driver, p engine.Params) *DB {
		t.Helper()
		opened, err := dr.Open(ctx, p)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(opened.Close)
		if info := opened.Info(); info.Username != p.Username && p.URL == "" {
			t.Errorf("info = %+v", info)
		}
		return opened.(*DB)
	}
	// keeps runs a console's SET and reads it back: the session holds across statements.
	keeps := func(t *testing.T, db *DB) {
		t.Helper()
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

	t.Run("TLS", func(t *testing.T) {
		if os.Getenv(tlsEnv) == "" {
			t.Skipf("%s is not set", tlsEnv)
		}
		tests := map[string]engine.Params{
			"native under require": fields("native", "localhost", nativeTLSPort, "require"),
			"native under verify":  fields("native", "localhost", nativeTLSPort, "verify"),
			"HTTPS under require":  fields(protocolHTTP, "localhost", httpsPort, "require"),
			"HTTPS under verify":   fields(protocolHTTP, "localhost", httpsPort, "verify"),
			"a URL's secure=true, verified": {URL: "clickhouse://dbselect:dbselect@localhost:9441/dbselect?secure=true",
				ConnectTimeout: 10 * time.Second},
			"a URL's protocol=http and secure=true, verified": {URL: "clickhouse://dbselect:dbselect@localhost:8444/dbselect?protocol=http&secure=true",
				ConnectTimeout: 10 * time.Second},
		}
		for name, p := range tests {
			t.Run(name, func(t *testing.T) { keeps(t, opens(t, Driver{}, p)) })
		}
		// 127.0.0.2 is this machine by a name the certificate does not hold.
		for _, protocol := range []string{"native", protocolHTTP} {
			t.Run(protocol+": verify refuses a name the certificate lacks", func(t *testing.T) {
				port := uint32(nativeTLSPort)
				if protocol == protocolHTTP {
					port = httpsPort
				}
				_, err := Driver{}.Open(ctx, fields(protocol, "127.0.0.2", port, "verify"))
				if err == nil || !strings.Contains(err.Error(), "not 127.0.0.2") {
					t.Errorf("err = %v", err)
				}
			})
		}
	})

	t.Run("through an SSH tunnel", func(t *testing.T) {
		tunnels, ssh, server := enginetest.Tunnel(t)
		tests := map[string]engine.Params{
			"native": fields("native", "localhost", 9001, "disable"),
			"HTTP":   fields(protocolHTTP, "localhost", 8124, "disable"),
		}
		if os.Getenv(tlsEnv) != "" {
			tests["HTTPS under verify"] = fields(protocolHTTP, "localhost", httpsPort, "verify")
		}
		for name, p := range tests {
			t.Run(name, func(t *testing.T) {
				before := server.Forwards()
				p.SSH = ssh
				keeps(t, opens(t, Driver{Tunnels: tunnels}, p))
				if server.Forwards() == before {
					t.Error("nothing went through the tunnel")
				}
			})
		}
	})

	t.Run("HTTP behind a reverse proxy, by a URL's http_path", func(t *testing.T) {
		db := opens(t, Driver{}, engine.Params{URL: "clickhouse://dbselect:dbselect@localhost:8125/dbselect?protocol=http&http_path=/clickhouse",
			PoolSize: 4, ConnectTimeout: 10 * time.Second})
		if info := db.Info(); info.Port != proxyPort || info.Username != "dbselect" {
			t.Errorf("info = %+v", info)
		}
		keeps(t, db)
	})

	t.Run("an HTTP session lasts the server's longest", func(t *testing.T) {
		// dbselect_plain reads its database alone: the longest is the server's refusal of a longer one.
		for _, login := range []string{"dbselect", "dbselect_plain"} {
			t.Run(login, func(t *testing.T) {
				p := fields(protocolHTTP, "localhost", 8124, "disable")
				p.Username = login
				db := opens(t, Driver{}, p)
				if got := db.connector.sessionTimeout.Load(); got != maxSession {
					t.Errorf("session_timeout = %d, want %d", got, maxSession)
				}
				keeps(t, db)
			})
		}
	})
}
