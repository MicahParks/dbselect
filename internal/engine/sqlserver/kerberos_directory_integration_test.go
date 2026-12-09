package sqlserver

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jcmturner/gokrb5/v8/crypto/rfc4757"
	"github.com/jcmturner/gokrb5/v8/iana/etypeID"
	"github.com/jcmturner/gokrb5/v8/keytab"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/kerberos"
)

// The directory's facts: its DNS on the compose network dbselect-ad, the derived SPN of SQL Server in the domain,
// and the password of an account a test makes with RC4 keys alone.
const (
	adDNS       = "10.249.49.10:53"
	adSPN       = "MSSQLSvc/localhost:1435"
	rc4Password = "dbselect-rc4"
)

// dcResolver points Go's own resolver at the directory's DNS alone for one test, as a machine in the domain resolves
// names: gokrb5 asks it for the realm's _kerberos records and the KDC's address. The host's resolv.conf names none.
func dcResolver(t *testing.T) {
	t.Helper()
	before := net.DefaultResolver
	var d net.Dialer
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return d.DialContext(ctx, network, adDNS)
	}}
	t.Cleanup(func() { net.DefaultResolver = before })
}

func krb5Conf(t *testing.T, text string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "krb5.conf")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// adSignIn opens SQL Server in the domain by Kerberos and checks the session is login's.
func adSignIn(t *testing.T, k kerberos.Params, password, login string) {
	t.Helper()
	p := adParams("localhost", k)
	p.Password = password
	opened, err := Driver{}.Open(t.Context(), p)
	if err != nil {
		t.Fatalf("%v: %v", err, describe(err))
	}
	db := opened.(*DB)
	t.Cleanup(db.Close)
	if !strings.EqualFold(db.Info().Username, login) {
		t.Errorf("signed in as %s", db.Info().Username)
	}
	var scheme string
	if err := db.db.QueryRowContext(t.Context(), "SELECT CAST(CONNECTIONPROPERTY('auth_scheme') AS NVARCHAR(40))").Scan(&scheme); err != nil || scheme != "KERBEROS" {
		t.Errorf("auth_scheme = %q, %v", scheme, err)
	}
}

func adRefused(t *testing.T, k kerberos.Params, password, want string) {
	t.Helper()
	p := adParams("localhost", k)
	p.Password = password
	_, err := Driver{}.Open(t.Context(), p)
	if qe := describe(err); qe == nil || !strings.HasPrefix(qe.GetMessage(), want) {
		t.Errorf("err = %v, described as %v", err, qe)
	}
}

func TestKerberosDNS(t *testing.T) {
	adDir(t)
	dcResolver(t)
	conf := func(lookup string) string {
		return krb5Conf(t, "[libdefaults]\n default_realm = AD.DBSELECT.TEST\n dns_lookup_realm = false\n dns_lookup_kdc = "+lookup+
			"\n[realms]\n AD.DBSELECT.TEST = {\n }\n[domain_realm]\n .ad.dbselect.test = AD.DBSELECT.TEST\n")
	}
	t.Run("the KDC from the realm's _kerberos records", func(t *testing.T) {
		adSignIn(t, kerberos.Params{Principal: alice, Credentials: kerberos.Password, Config: conf("true")}, "dbselect", aliceUser)
	})
	t.Run("dns_lookup_kdc = false, with no KDC named, is refused", func(t *testing.T) {
		adRefused(t, kerberos.Params{Principal: alice, Credentials: kerberos.Password, Config: conf("false")}, "dbselect",
			"kerberos: "+alice+" could not log in")
	})
}

// adExec runs script in the DC's container, from the repository's root, where compose finds the project.
func adExec(ctx context.Context, script string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "docker", "compose", "exec", "-T", "ad-dc", "sh", "-c", script)
	cmd.Dir = filepath.Join("..", "..", "..")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("%w: %s", err, stderr.String())
	}
	return out, nil
}

// rc4Account makes a directory account whose password is set by its NT hash alone, as one last set before the domain
// kept AES keys is, so the directory holds its RC4 key and no AES one; and the account's Windows login. It returns
// the account's name and its keytab as the directory exports it, and removes both when the test ends.
func rc4Account(t *testing.T) (string, string) {
	t.Helper()
	name := "rc4-" + strings.ToLower(rand.Text()[:8])
	hash, err := rfc4757.StringToKey(rc4Password)
	if err != nil {
		t.Fatal(err)
	}
	b, err := adExec(t.Context(), fmt.Sprintf(`set -e
samba-tool user create %[1]s --random-password > /dev/null
pdbedit -u %[1]s --set-nt-hash=%[2]x > /dev/null
samba-tool domain exportkeytab /tmp/%[1]s.keytab --principal=%[1]s > /dev/null
cat /tmp/%[1]s.keytab
rm /tmp/%[1]s.keytab`, name, hash))
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if _, err := adExec(ctx, "samba-tool user delete "+name+" > /dev/null"); err != nil {
			t.Errorf("the account %s stays: %v", name, err)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	var kt keytab.Keytab
	if err := kt.Unmarshal(b); err != nil {
		t.Fatal(err)
	}
	for _, e := range kt.Entries {
		if e.Key.KeyType != etypeID.RC4_HMAC {
			t.Fatalf("the directory holds a key of type %d for %s", e.Key.KeyType, name)
		}
	}
	path := filepath.Join(t.TempDir(), name+".keytab")
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}

	opened, err := Driver{}.Open(t.Context(), engine.Params{Host: "localhost", Port: adPort, Username: "sa",
		Password: "Dbselect-sa-1", PoolSize: 1, ConnectTimeout: 10 * time.Second, ApplicationName: "dbselect/test"})
	if err != nil {
		t.Fatal(err)
	}
	sa := opened.(*DB)
	t.Cleanup(sa.Close)
	login := `[DBSELECT\` + name + `]`
	if _, err := sa.db.ExecContext(t.Context(), "CREATE LOGIN "+login+" FROM WINDOWS"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if _, err := sa.db.ExecContext(ctx, "DROP LOGIN "+login); err != nil {
			t.Errorf("the login %s stays: %v", login, err)
		}
	})
	return name, path
}

func TestKerberosRC4(t *testing.T) {
	adDir(t)
	name, kt := rc4Account(t)
	principal := name + "@AD.DBSELECT.TEST"
	conf := func(enctypes string) string {
		return krb5Conf(t, "[libdefaults]\n default_realm = AD.DBSELECT.TEST\n udp_preference_limit = 1\n default_tkt_enctypes = "+enctypes+
			"\n default_tgs_enctypes = "+enctypes+"\n permitted_enctypes = "+enctypes+"\n[realms]\n AD.DBSELECT.TEST = {\n  kdc = "+adKDC+"\n }\n")
	}
	tests := map[string]struct {
		params kerberos.Params
		// session is the type of the service ticket's session key, the key of the AP exchange with the server.
		session int32
	}{
		"a password": {params: kerberos.Params{Principal: principal, KDC: adKDC, Credentials: kerberos.Password},
			session: etypeID.AES256_CTS_HMAC_SHA1_96},
		"its keytab": {params: kerberos.Params{Principal: principal, KDC: adKDC, Credentials: kerberos.Keytab, Keytab: kt},
			session: etypeID.AES256_CTS_HMAC_SHA1_96},
		"RC4 alone asked for": {params: kerberos.Params{Principal: principal, Credentials: kerberos.Password, Config: conf("rc4-hmac")},
			session: etypeID.RC4_HMAC},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			i, err := kerberos.New(tt.params, rc4Password)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(i.Close)
			cl, err := i.Client(adSPN)
			if err != nil {
				t.Fatal(err)
			}
			if _, key, err := cl.GetServiceTicket(adSPN); err != nil || key.KeyType != tt.session {
				t.Errorf("a session key of type %d, %v", key.KeyType, err)
			}
			adSignIn(t, tt.params, rc4Password, `DBSELECT\`+strings.TrimSuffix(principal, "@AD.DBSELECT.TEST"))
		})
	}
	t.Run("AES alone asked for, which the account lacks, is refused", func(t *testing.T) {
		adRefused(t, kerberos.Params{Principal: principal, Credentials: kerberos.Password, Config: conf("aes256-cts-hmac-sha1-96 aes128-cts-hmac-sha1-96")},
			rc4Password, "kerberos: "+principal+" could not log in")
	})
}
