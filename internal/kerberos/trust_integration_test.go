package kerberos

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jcmturner/gokrb5/v8/iana/etypeID"
	"github.com/jcmturner/gokrb5/v8/keytab"
	"github.com/jcmturner/gokrb5/v8/service"
	"github.com/jcmturner/gokrb5/v8/spnego"
)

// The compose trust's two realms (profile trust): WEST trusts EAST, and EAST trusts no one.
const (
	trustEnv  = "DBSELECT_TEST_KERBEROS_TRUST"
	east      = "EAST.DBSELECT.TEST"
	west      = "WEST.DBSELECT.TEST"
	eastKDC   = "localhost:1091"
	westKDC   = "localhost:1092"
	eastUser  = "dbselect@" + east
	westHTTP  = "HTTP/server.west.dbselect.test"
	eastHTTP  = "HTTP/server.east.dbselect.test"
	serverKey = "dbselect-server"
)

func trustDir(t *testing.T) string {
	t.Helper()
	dir := os.Getenv(trustEnv)
	if dir == "" {
		t.Skipf("%s is not set", trustEnv)
	}
	if _, err := os.Stat(filepath.Join(dir, "dbselect.ccache")); err != nil {
		t.Skipf("no ticket cache: dev/db.sh -a kerberos copies one to %s", dir)
	}
	return dir
}

// trustConfig is the krb5.conf of a machine in EAST that reaches WEST's servers: both realms' KDCs, and each realm's
// hosts mapped to it.
func trustConfig(t *testing.T) string {
	t.Helper()
	text := "[libdefaults]\n default_realm = " + east + "\n udp_preference_limit = 1\n" +
		"[realms]\n " + east + " = {\n  kdc = " + eastKDC + "\n }\n " + west + " = {\n  kdc = " + westKDC + "\n }\n" +
		"[domain_realm]\n .east.dbselect.test = " + east + "\n .west.dbselect.test = " + west + "\n"
	path := filepath.Join(t.TempDir(), "krb5.conf")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// serverKeytab is the key a realm's HTTP/server.<realm> holds, made from its password as its KDC made it.
func serverKeytab(t *testing.T, spn, realm string) *keytab.Keytab {
	t.Helper()
	kt := keytab.New()
	for _, etype := range []int32{etypeID.AES256_CTS_HMAC_SHA1_96, etypeID.AES128_CTS_HMAC_SHA1_96} {
		if err := kt.AddEntry(spn, realm, serverKey, time.Now(), 1, etype); err != nil {
			t.Fatal(err)
		}
	}
	return kt
}

func TestCrossRealm(t *testing.T) {
	dir := trustDir(t)
	conf := trustConfig(t)
	tests := map[string]struct {
		params Params
		cache  bool
	}{
		"a password":     {params: Params{Principal: eastUser, Credentials: Password, Config: conf}},
		"kinit's ticket": {params: Params{Credentials: TicketCache, Config: conf}, cache: true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if tt.cache {
				t.Setenv("KRB5CCNAME", "FILE:"+filepath.Join(dir, "dbselect.ccache"))
			}
			i, err := New(tt.params, "dbselect")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(i.Close)
			token, accept, err := i.InitSecContext(westHTTP)
			if err != nil {
				t.Fatal(err)
			}

			// WEST's server opens the ticket with its own key, and finds EAST's principal in it.
			var sent spnego.KRB5Token
			if err := sent.Unmarshal(token); err != nil {
				t.Fatal(err)
			}
			req := sent.APReq
			settings := service.NewSettings(serverKeytab(t, westHTTP, west), service.DecodePAC(false))
			ok, creds, err := service.VerifyAPREQ(&req, settings)
			if !ok || err != nil {
				t.Fatalf("the server refused the ticket: %v", err)
			}
			if client := creds.CName().PrincipalNameString() + "@" + creds.Domain(); req.Ticket.Realm != west || client != eastUser {
				t.Errorf("a ticket of %s for %s", req.Ticket.Realm, client)
			}

			if err := accept(bareReply(t, req.Ticket.DecryptedEncPart.Key, req.Authenticator.CTime, req.Authenticator.Cusec)); err != nil {
				t.Errorf("the server's reply: %v", err)
			}
			if err := accept(bareReply(t, testKey(3), req.Authenticator.CTime, req.Authenticator.Cusec)); err == nil {
				t.Error("a reply under another key was taken")
			}
		})
	}

	refusals := map[string]struct {
		params Params
		spn    string
	}{
		"WEST's principal to EAST's server, whose realm trusts no one": {
			params: Params{Principal: "dbselect@" + west, Credentials: Password, Config: conf}, spn: eastHTTP,
		},
		"a KDC named alone, which keeps the server in the principal's realm": {
			params: Params{Principal: eastUser, Credentials: Password, KDC: eastKDC}, spn: westHTTP,
		},
	}
	for name, tt := range refusals {
		t.Run(name, func(t *testing.T) {
			i, err := New(tt.params, "dbselect")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(i.Close)
			_, _, err = i.InitSecContext(tt.spn)
			var k *Error
			if want := "kerberos: no ticket for " + tt.spn; !errors.As(err, &k) || !strings.HasPrefix(err.Error(), want) {
				t.Fatalf("error %v, want a kerberos.Error beginning %q", err, want)
			}
		})
	}
}
