package oracle

import (
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/sijms/go-ora/v3/configurations"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/kerberos"
)

func TestConfigKerberos(t *testing.T) {
	krb := &kerberos.Params{Principal: "dbselect@DBSELECT.TEST", Credentials: kerberos.TicketCache}
	tests := map[string]struct {
		params   engine.Params
		wantUser string
		wantAuth string
		wantErr  error
	}{
		"a password": {
			params:   engine.Params{Host: "db", Database: "FREEPDB1", Username: "scott", Password: "tiger"},
			wantUser: "scott",
		},
		"Kerberos in the fields": {
			params:   engine.Params{Host: "db", Database: "FREEPDB1", Username: "scott", Password: "tiger", Kerberos: krb},
			wantAuth: "KERBEROS",
		},
		"Kerberos with a URL": {
			params:   engine.Params{URL: "oracle://scott:tiger@db:1521/FREEPDB1?auth+type=os", Kerberos: krb},
			wantAuth: "KERBEROS",
		},
		"a URL's Kerberos without its settings": {
			params:  engine.Params{URL: "oracle://db:1521/FREEPDB1?AUTH%20TYPE=kerberos"},
			wantErr: errSettings,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			dsn, _, _, err := config(tc.params, "")
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("err = %v, want %v", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			u, err := url.Parse(dsn)
			if err != nil {
				t.Fatal(err)
			}
			if got := u.User.Username(); got != tc.wantUser {
				t.Errorf("user %q, want %q", got, tc.wantUser)
			}
			var auth []string
			for key, values := range u.Query() {
				if asksKerberos(url.Values{key: values}) {
					auth = append(auth, values...)
				}
			}
			if tc.wantAuth == "" && len(auth) > 0 || tc.wantAuth != "" && (len(auth) != 1 || auth[0] != tc.wantAuth) {
				t.Errorf("AUTH TYPE %v in %s, want %q", auth, dsn, tc.wantAuth)
			}
		})
	}
}

func TestConfigTNS(t *testing.T) {
	dir := t.TempDir()
	const tns = `plain = (DESCRIPTION=(ADDRESS=(PROTOCOL=TCP)(HOST=db)(PORT=1522))(CONNECT_DATA=(SERVICE_NAME=FREEPDB1)))
secure = (DESCRIPTION=(ADDRESS=(PROTOCOL=TCPS)(HOST=localhost)(PORT=2485))(CONNECT_DATA=(SERVICE_NAME=FREEPDB1)))
`
	if err := os.WriteFile(filepath.Join(dir, "tnsnames.ora"), []byte(tns), 0o600); err != nil {
		t.Fatal(err)
	}
	user := engine.Params{Username: "scott", Password: "tiger"}
	with := func(p engine.Params, o engine.Oracle, tlsMode string) engine.Params {
		p.Oracle = &o
		p.TLSMode = tlsMode
		return p
	}
	tests := map[string]struct {
		params   engine.Params
		service  string
		want     url.Values
		wantHost string
		wantPort uint16
		wantErr  error
	}{
		"an alias over TCP": {
			params:   with(user, engine.Oracle{TNSAlias: "PLAIN", TNSAdmin: dir}, ""),
			want:     url.Values{"connStr": {"(DESCRIPTION=(ADDRESS=(PROTOCOL=TCP)(HOST=db)(PORT=1522))(CONNECT_DATA=(SERVICE_NAME=FREEPDB1)))"}},
			wantHost: "db",
			wantPort: 1522,
		},
		"an alias over TCPS, its tnsnames.ora the wallet's": {
			params: with(user, engine.Oracle{TNSAlias: "secure", Wallet: dir}, "verify"),
			want: url.Values{
				"connStr":    {"(DESCRIPTION=(ADDRESS=(PROTOCOL=TCPS)(HOST=localhost)(PORT=2485))(CONNECT_DATA=(SERVICE_NAME=FREEPDB1)))"},
				"SSL":        {"true"},
				"SSL VERIFY": {"true"},
				"WALLET":     {dir},
			},
			wantHost: "localhost",
			wantPort: 2485,
		},
		"another database by an alias": {
			params:   with(user, engine.Oracle{TNSAlias: "plain", TNSAdmin: dir}, "disable"),
			service:  "OTHERPDB",
			want:     url.Values{"connStr": {"(DESCRIPTION=(ADDRESS=(PROTOCOL=TCP)(HOST=db)(PORT=1522))(CONNECT_DATA=(SERVICE_NAME=OTHERPDB)))"}},
			wantHost: "db",
			wantPort: 1522,
		},
		"a wallet beside a host": {
			params:   with(engine.Params{Host: "db", Port: 2484, Database: "FREEPDB1", Username: "scott"}, engine.Oracle{Wallet: dir}, "require"),
			want:     url.Values{"SSL": {"true"}, "SSL VERIFY": {"false"}, "WALLET": {dir}},
			wantHost: "db",
			wantPort: 2484,
		},
		"a URL's descriptor": {
			params:   engine.Params{URL: "oracle://scott:tiger@:0/?CONNSTR=" + url.QueryEscape("(DESCRIPTION=(ADDRESS=(HOST=db)(PORT=1530))(CONNECT_DATA=(SID=ORCL)))")},
			want:     url.Values{"connStr": {"(DESCRIPTION=(ADDRESS=(HOST=db)(PORT=1530))(CONNECT_DATA=(SID=ORCL)))"}},
			wantHost: "db",
			wantPort: 1530,
		},
		"a TCPS alias without TLS": {
			params:  with(user, engine.Oracle{TNSAlias: "secure", TNSAdmin: dir}, ""),
			wantErr: errSettings,
		},
		"a TCP alias under TLS": {
			params:  with(user, engine.Oracle{TNSAlias: "plain", TNSAdmin: dir}, "verify"),
			wantErr: errSettings,
		},
		"a wallet without TLS": {
			params:  with(engine.Params{Host: "db", Username: "scott"}, engine.Oracle{Wallet: dir}, "disable"),
			wantErr: errSettings,
		},
		"an alias the file lacks": {
			params:  with(user, engine.Oracle{TNSAlias: "missing", TNSAdmin: dir}, ""),
			wantErr: errSettings,
		},
		"an alias with no directory": {
			params:  with(user, engine.Oracle{TNSAlias: "plain"}, ""),
			wantErr: errSettings,
		},
	}
	t.Setenv("TNS_ADMIN", "")
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			dsn, host, port, err := config(tc.params, tc.service)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("err = %v, want %v", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			u, err := url.Parse(dsn)
			if err != nil {
				t.Fatal(err)
			}
			got := u.Query()
			for key, want := range tc.want {
				if !slices.Equal(got[key], want) {
					t.Errorf("%s = %v, want %v", key, got[key], want)
				}
			}
			if host != tc.wantHost || port != tc.wantPort {
				t.Errorf("host %s:%d, want %s:%d", host, port, tc.wantHost, tc.wantPort)
			}
			if _, wallet := tc.want["WALLET"]; wallet {
				return
			}
			parsed, err := configurations.ParseConfig(dsn)
			if err != nil {
				t.Fatalf("go-ora refuses %s: %v", dsn, err)
			}
			if server := parsed.GetActiveServer(false); server == nil || server.Addr != tc.wantHost || server.Port != int(tc.wantPort) {
				t.Errorf("go-ora dials %+v, want %s:%d", server, tc.wantHost, tc.wantPort)
			}
		})
	}
}
