package postgres

import (
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// TestCockroachTLS signs in to the secure node by a password under each sslmode and through an SSH tunnel, and sees
// it refuse the rest: no TLS, a wrong password, a name its certificate lacks, and a CA that did not sign it.
func TestCockroachTLS(t *testing.T) {
	raw := os.Getenv(cockroachTLSEnv)
	if raw == "" {
		t.Skipf("%s is not set", cockroachTLSEnv)
	}
	ctx := t.Context()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.ParseUint(u.Port(), 10, 16)
	if err != nil {
		t.Fatal(err)
	}
	fields := func(host, mode, password string) engine.Params {
		return engine.Params{Engine: dbselectv1.Engine_ENGINE_COCKROACHDB, Host: host, Port: uint32(port), Database: "dbselect",
			Username: "dbselect", Password: password, TLSMode: mode, PoolSize: 1, ConnectTimeout: 10 * time.Second}
	}
	signsIn := func(t *testing.T, dr Driver, p engine.Params) {
		t.Helper()
		opened, err := dr.Open(ctx, p)
		if err != nil {
			t.Fatal(err)
		}
		defer opened.Close()
		if info := opened.Info(); info.Engine != dbselectv1.Engine_ENGINE_COCKROACHDB || info.Username != "dbselect" {
			t.Errorf("info = %+v", info)
		}
	}
	refused := func(t *testing.T, p engine.Params, want string) {
		t.Helper()
		opened, err := Driver{}.Open(ctx, p)
		if err == nil {
			opened.Close()
			t.Fatal("signed in")
		}
		if !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v", err)
		}
	}

	signIns := map[string]engine.Params{
		"allow":       fields("localhost", "allow", "dbselect"),
		"prefer":      fields("localhost", "prefer", "dbselect"),
		"require":     fields("localhost", "require", "dbselect"),
		"verify-ca":   fields("localhost", "verify-ca", "dbselect"),
		"verify-full": fields("localhost", "verify-full", "dbselect"),
		// 127.0.0.2 is this machine by a name the certificate does not hold.
		"verify-ca by a name the certificate lacks": fields("127.0.0.2", "verify-ca", "dbselect"),
		"a URL under verify-full":                   {URL: raw, ConnectTimeout: 10 * time.Second},
		"a cockroachdb:// URL under verify-full":    {URL: "cockroachdb://" + strings.TrimPrefix(raw, "postgresql://"), ConnectTimeout: 10 * time.Second},
	}
	for name, p := range signIns {
		t.Run(name, func(t *testing.T) { signsIn(t, Driver{}, p) })
	}

	t.Run("disable is refused by the server", func(t *testing.T) {
		refused(t, fields("localhost", "disable", "dbselect"), "SSL connection required")
	})
	t.Run("a wrong password is refused by the server", func(t *testing.T) {
		_, err := Driver{}.Open(ctx, fields("localhost", "verify-full", "wrong"))
		if qe := describe(err); qe.GetCode() != "28P01" {
			t.Errorf("err = %v, described as %v", err, qe)
		}
	})
	t.Run("verify-full refuses a name the certificate lacks", func(t *testing.T) {
		refused(t, fields("127.0.0.2", "verify-full", "dbselect"), "not 127.0.0.2")
	})
	t.Run("verify-ca refuses a certificate the CA did not sign", func(t *testing.T) {
		dir := os.Getenv("DBSELECT_TEST_TLS")
		if dir == "" {
			t.Skip("DBSELECT_TEST_TLS is not set")
		}
		other := u.Query()
		other.Set("sslmode", "verify-ca")
		// The client CA signed dbselect's client certificate, not the node's.
		other.Set("sslrootcert", filepath.Join(dir, "client.pem"))
		elsewhere := *u
		elsewhere.RawQuery = other.Encode()
		refused(t, engine.Params{URL: elsewhere.String(), ConnectTimeout: 10 * time.Second}, "certificate signed by unknown authority")
	})

	t.Run("through an SSH tunnel under verify-full", func(t *testing.T) {
		tunnels, ssh, server := enginetest.Tunnel(t)
		p := fields("localhost", "verify-full", "dbselect")
		p.SSH = ssh
		signsIn(t, Driver{Tunnels: tunnels}, p)
		if server.Forwards() == 0 {
			t.Error("nothing went through the tunnel")
		}
	})
}
