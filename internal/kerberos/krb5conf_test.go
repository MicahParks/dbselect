package kerberos

import (
	"cmp"
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// rhel9 is the krb5.conf RHEL 9 and Fedora install, but for its realm: an includedir, a canonicalization fallback,
// an empty qualify_shortname, and a kernel keyring as the default cache.
func rhel9(realm, kdc string) string {
	return `# To opt out of the system crypto-policies configuration of krb5, remove the
# symlink at /etc/krb5.conf.d/crypto-policies which will not be recreated.
includedir /etc/krb5.conf.d/

[logging]
    default = FILE:/var/log/krb5libs.log
    kdc = FILE:/var/log/krb5kdc.log
    admin_server = FILE:/var/log/kadmind.log

[libdefaults]
    dns_lookup_realm = false
    ticket_lifetime = 24h
    renew_lifetime = 7d
    forwardable = true
    rdns = false
    pkinit_anchors = FILE:/etc/pki/tls/certs/ca-bundle.crt
    spake_preauth_groups = edwards25519
    dns_canonicalize_hostname = fallback
    qualify_shortname = ""
    default_realm = ` + realm + `
    default_ccache_name = KEYRING:persistent:%{uid}

[realms]
 ` + realm + ` = {
     kdc = ` + kdc + `
 }

[domain_realm]
# .example.com = EXAMPLE.COM
`
}

func writeConfig(t *testing.T, name, text string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// useConfigs points KRB5_CONFIG and the system's krb5.conf at the files given, empty for none.
func useConfigs(t *testing.T, env, system string) {
	t.Helper()
	t.Setenv("KRB5_CONFIG", env)
	before := systemConfig
	systemConfig = cmp.Or(system, filepath.Join(t.TempDir(), "absent.conf"))
	t.Cleanup(func() { systemConfig = before })
}

// TestFileConfig reads a krb5.conf where no KDC is named: the settings', else KRB5_CONFIG's, else the system's, each
// seen by the default realm it gives the principal.
func TestFileConfig(t *testing.T) {
	form := writeConfig(t, "form.conf", "[libdefaults]\n default_realm = FORM.TEST\n")
	env := writeConfig(t, "env.conf", "[libdefaults]\n default_realm = ENV.TEST\n")
	system := writeConfig(t, "system.conf", "[libdefaults]\n default_realm = SYSTEM.TEST\n")
	tests := map[string]struct {
		config, env, system string
		want                string
		wantErr             string
	}{
		"named in the settings, over KRB5_CONFIG's":   {config: form, env: env, system: system, want: "dbselect@FORM.TEST"},
		"KRB5_CONFIG's, over the system's":            {env: env, system: system, want: "dbselect@ENV.TEST"},
		"the system's":                                {system: system, want: "dbselect@SYSTEM.TEST"},
		"RHEL 9's own, its canonicalization fallback": {system: writeConfig(t, "rhel9.conf", rhel9("RHEL.TEST", "kdc.rhel.test")), want: "dbselect@RHEL.TEST"},
		"a realm's v4_ settings, skipped": {system: writeConfig(t, "v4.conf",
			"[libdefaults]\n default_realm = V4.TEST\n[realms]\n V4.TEST = {\n  kdc = kdc.v4.test\n  v4_realm = OLD.TEST\n }\n"), want: "dbselect@V4.TEST"},
		"none":            {wantErr: "the configuration at "},
		"a broken one":    {system: writeConfig(t, "broken.conf", "[libdefaults]\n forwardable = maybe\n"), wantErr: "forwardable = maybe"},
		"a missing named": {config: filepath.Join(t.TempDir(), "missing.conf"), system: system, wantErr: "missing.conf"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			useConfigs(t, tt.env, tt.system)
			i, err := New(Params{Principal: "dbselect", Credentials: Password, Config: tt.config}, "dbselect")
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer i.Close()
			if got := i.Principal(); got != tt.want {
				t.Errorf("principal = %s, want %s", got, tt.want)
			}
		})
	}
}

// TestConfigKDC logs in to the compose realm by the KDC a krb5.conf names, read from each place, and gets a service
// ticket. Its last case reads /etc/krb5.conf itself where that names the realm, as in a container the file is mounted
// into.
func TestConfigKDC(t *testing.T) {
	if os.Getenv("DBSELECT_TEST_KERBEROS") == "" {
		t.Skip("DBSELECT_TEST_KERBEROS is not set")
	}
	file := writeConfig(t, "krb5.conf", rhel9("DBSELECT.TEST", "localhost:1088"))
	tests := map[string]struct {
		config, env, system string
		// own reads /etc/krb5.conf as it is.
		own bool
	}{
		"named in the settings":   {config: file},
		"KRB5_CONFIG's":           {env: file},
		"the system's":            {system: file},
		"the system's own, as is": {own: true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if tt.own {
				t.Setenv("KRB5_CONFIG", "")
				if cfg, err := fileConfig(""); err != nil || cfg.LibDefaults.DefaultRealm != "DBSELECT.TEST" {
					t.Skipf("%s does not name the realm DBSELECT.TEST", systemConfig)
				}
			} else {
				useConfigs(t, tt.env, tt.system)
			}
			i, err := New(Params{Principal: "dbselect", Credentials: Password, Config: tt.config}, "dbselect")
			if err != nil {
				t.Fatal(err)
			}
			defer i.Close()
			if _, err := i.Client("postgres/localhost"); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// TestLookupKDC reads dns_lookup_kdc as MIT does: true where the file leaves it unset, as RHEL's and realmd's do,
// and as the file says otherwise.
func TestLookupKDC(t *testing.T) {
	tests := map[string]struct {
		libdefaults string
		want        bool
	}{
		"unset":                  {want: true},
		"true":                   {libdefaults: " dns_lookup_kdc = true\n", want: true},
		"false":                  {libdefaults: " dns_lookup_kdc = false\n", want: false},
		"false, in any case":     {libdefaults: "  DNS_LOOKUP_KDC=no\n", want: false},
		"false, commented out":   {libdefaults: "# dns_lookup_kdc = false\n", want: true},
		"dns_lookup_realm alone": {libdefaults: " dns_lookup_realm = false\n", want: true},
		"RHEL 9's own":           {want: true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			text := "[libdefaults]\n default_realm = EXAMPLE.COM\n" + tt.libdefaults + "[realms]\n EXAMPLE.COM = {\n }\n"
			if strings.HasPrefix(name, "RHEL") {
				text = rhel9("EXAMPLE.COM", "kdc.example.com")
			}
			cfg, err := fileConfig(writeConfig(t, "krb5.conf", text))
			if err != nil {
				t.Fatal(err)
			}
			if cfg.LibDefaults.DNSLookupKDC != tt.want {
				t.Errorf("dns_lookup_kdc = %t, want %t", cfg.LibDefaults.DNSLookupKDC, tt.want)
			}
		})
	}
}

// TestLookupKDCInDNS logs in to the AD realm, whose DC's DNS publishes its _kerberos records, by a krb5.conf that
// names no KDC: found in DNS where dns_lookup_kdc is unset, and not where it is false. Go's resolver asks the DC's
// DNS for the test, as a machine in the domain asks it.
func TestLookupKDCInDNS(t *testing.T) {
	if os.Getenv("DBSELECT_TEST_AD") == "" {
		t.Skip("DBSELECT_TEST_AD is not set")
	}
	before := net.DefaultResolver
	var d net.Dialer
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return d.DialContext(ctx, network, "10.249.49.10:53")
	}}
	t.Cleanup(func() { net.DefaultResolver = before })
	conf := func(libdefaults string) string {
		return writeConfig(t, "krb5.conf", "[libdefaults]\n default_realm = AD.DBSELECT.TEST\n dns_lookup_realm = false\n"+libdefaults+
			"[realms]\n AD.DBSELECT.TEST = {\n }\n")
	}
	tests := map[string]struct {
		config  string
		wantErr string
	}{
		"dns_lookup_kdc unset": {config: conf("")},
		"dns_lookup_kdc false": {config: conf(" dns_lookup_kdc = false\n"), wantErr: "could not log in"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			i, err := New(Params{Principal: "alice@AD.DBSELECT.TEST", Credentials: Password, Config: tt.config}, "dbselect")
			if err != nil {
				t.Fatal(err)
			}
			defer i.Close()
			_, err = i.Client("MSSQLSvc/localhost:1435")
			switch {
			case tt.wantErr == "" && err != nil:
				t.Fatal(err)
			case tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)):
				t.Fatalf("err = %v, want %q", err, tt.wantErr)
			}
		})
	}
}
