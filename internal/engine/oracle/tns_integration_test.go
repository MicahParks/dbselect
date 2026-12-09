package oracle

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/tnsnames"
)

// tnsEnv is the directory `just db` copies the compose Oracle's client wallet and tnsnames.ora to: the alias
// dbselect_tcp over TCP and dbselect_tcps over TCPS, whose listener asks for the wallet's certificate.
const tnsEnv = "DBSELECT_TEST_ORACLE_TNS"

func TestTNS(t *testing.T) {
	dir := os.Getenv(tnsEnv)
	if dir == "" {
		t.Skipf("%s is not set", tnsEnv)
	}
	tcps, err := tnsnames.Lookup(dir, "dbselect_tcps")
	if err != nil {
		t.Fatal(err)
	}
	login := engine.Params{Username: "dbselect", Password: "dbselect", ConnectTimeout: 10 * time.Second}
	with := func(p engine.Params, tlsMode string, o engine.Oracle) engine.Params {
		p.TLSMode = tlsMode
		p.Oracle = &o
		return p
	}
	tests := map[string]struct {
		params   engine.Params
		wantPort uint16
	}{
		"an alias over TCP": {
			params: with(login, "", engine.Oracle{TNSAlias: "dbselect_tcp", TNSAdmin: dir}),
		},
		"an alias and the wallet over TCPS, verified": {
			params:   with(login, "verify", engine.Oracle{TNSAlias: "DBSELECT_TCPS", Wallet: dir}),
			wantPort: tcps.Port,
		},
		"the host and the wallet over TCPS": {
			params:   with(engine.Params{Host: "localhost", Port: uint32(tcps.Port), Database: "FREEPDB1", Username: "dbselect", Password: "dbselect"}, "verify", engine.Oracle{Wallet: dir}),
			wantPort: tcps.Port,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			db, err := Driver{}.Open(t.Context(), tc.params)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			info := db.Info()
			if info.Database != "FREEPDB1" || info.Username != "DBSELECT" || info.Host != "localhost" || tc.wantPort != 0 && info.Port != tc.wantPort {
				t.Errorf("info = %+v", info)
			}
		})
	}

	t.Run("TCPS without the wallet is refused", func(t *testing.T) {
		db, err := Driver{}.Open(t.Context(), with(login, "require", engine.Oracle{TNSAlias: "dbselect_tcps", TNSAdmin: dir}))
		if err == nil {
			db.Close()
			t.Fatal("the listener took a client without a certificate")
		}
		if !strings.Contains(err.Error(), "certificate required") {
			t.Errorf("err = %v, want the listener asking for the wallet's certificate", err)
		}
	})

	t.Run("another service by an alias", func(t *testing.T) {
		system := with(engine.Params{Username: "system", Password: "dbselect-sys"}, "verify", engine.Oracle{TNSAlias: "dbselect_tcps", Wallet: dir})
		db, err := Driver{}.open(t.Context(), system, "FREE")
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if got := db.Info().Database; got != root {
			t.Errorf("the root's service opened %s", got)
		}
	})

	if _, err := os.Stat(filepath.Join(dir, "cwallet.sso")); err != nil {
		t.Errorf("the wallet's directory holds no cwallet.sso: %v", err)
	}
}
