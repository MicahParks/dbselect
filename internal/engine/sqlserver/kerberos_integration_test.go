package sqlserver

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/kerberos"
)

// The compose AD realm (profile ad): its KDC, SQL Server in the domain, and alice's login there.
const (
	adEnv     = "DBSELECT_TEST_AD"
	adKDC     = "localhost:1089"
	adPort    = 1435
	alice     = "alice@AD.DBSELECT.TEST"
	aliceUser = `DBSELECT\alice`
	adServer  = "MSSQLSvc/sqlserver-ad.ad.dbselect.test:1433"
)

func adDir(t *testing.T) string {
	t.Helper()
	dir := os.Getenv(adEnv)
	if dir == "" {
		t.Skipf("%s is not set", adEnv)
	}
	if _, err := os.Stat(filepath.Join(dir, "alice.ccache")); err != nil {
		t.Skipf("no ticket cache: just db ad copies one to %s", dir)
	}
	return dir
}

func adParams(host string, k kerberos.Params) engine.Params {
	return engine.Params{Host: host, Port: adPort, Password: "dbselect", Kerberos: &k, PoolSize: 4,
		ConnectTimeout: 10 * time.Second, ApplicationName: "dbselect/test"}
}

func TestKerberos(t *testing.T) {
	dir := adDir(t)
	tests := map[string]struct {
		host   string
		params kerberos.Params
		cache  bool
	}{
		"a password":     {host: "localhost", params: kerberos.Params{Principal: alice, KDC: adKDC, Credentials: kerberos.Password}},
		"a keytab":       {host: "localhost", params: kerberos.Params{Principal: "alice", Realm: "AD.DBSELECT.TEST", KDC: adKDC, Credentials: kerberos.Keytab, Keytab: filepath.Join(dir, "alice.keytab")}},
		"kinit's ticket": {host: "localhost", params: kerberos.Params{Realm: "AD.DBSELECT.TEST", KDC: adKDC, Credentials: kerberos.TicketCache}, cache: true},
		"the server's principal named": {host: "127.0.0.1",
			params: kerberos.Params{Principal: alice, KDC: adKDC, Credentials: kerberos.Password, ServicePrincipal: adServer}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if tt.cache {
				t.Setenv("KRB5CCNAME", "FILE:"+filepath.Join(dir, "alice.ccache"))
			}
			opened, err := Driver{}.Open(t.Context(), adParams(tt.host, tt.params))
			if err != nil {
				t.Fatalf("%v: %v", err, describe(err))
			}
			db := opened.(*DB)
			t.Cleanup(db.Close)
			if db.Info().Username != aliceUser {
				t.Errorf("signed in as %s", db.Info().Username)
			}
			var scheme string
			if err := db.db.QueryRowContext(t.Context(), "SELECT CAST(CONNECTIONPROPERTY('auth_scheme') AS NVARCHAR(40))").Scan(&scheme); err != nil || scheme != "KERBEROS" {
				t.Errorf("auth_scheme = %q, %v", scheme, err)
			}
			// The pool's next connections sign in again, at once.
			done := make(chan error, 3)
			for range 3 {
				go func() {
					conn, err := db.db.Conn(t.Context())
					if err == nil {
						err = conn.PingContext(t.Context())
						_ = conn.Close()
					}
					done <- err
				}()
			}
			for range 3 {
				if err := <-done; err != nil {
					t.Error(err)
				}
			}
		})
	}

	refusals := map[string]struct {
		host     string
		password string
		params   kerberos.Params
		want     string
	}{
		"a wrong password is Kerberos's refusal": {host: "localhost", password: "wrong",
			params: kerberos.Params{Principal: alice, KDC: adKDC, Credentials: kerberos.Password},
			want:   "kerberos: " + alice + " could not log in"},
		"a host whose derived principal the directory lacks": {host: "127.0.0.1", password: "dbselect",
			params: kerberos.Params{Principal: alice, KDC: adKDC, Credentials: kerberos.Password},
			want:   "kerberos: no ticket for MSSQLSvc/127.0.0.1:1435"},
	}
	for name, tt := range refusals {
		t.Run(name, func(t *testing.T) {
			p := adParams(tt.host, tt.params)
			p.Password = tt.password
			_, err := Driver{}.Open(t.Context(), p)
			if qe := describe(err); qe == nil || !strings.HasPrefix(qe.GetMessage(), tt.want) {
				t.Errorf("err = %v, described as %v", err, qe)
			}
		})
	}
}
