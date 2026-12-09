package tnsnames

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// adb is an Autonomous Database wallet's tnsnames.ora, as its download has it.
const adb = `mydb_high = (description= (retry_count=20)(retry_delay=3)(address=(protocol=tcps)(port=1522)(host=adb.us-ashburn-1.oraclecloud.com))(connect_data=(service_name=abc_mydb_high.adb.oraclecloud.com))(security=(ssl_server_dn_match=yes)))

mydb_low = (description= (retry_count=20)(retry_delay=3)(address=(protocol=tcps)(port=1522)(host=adb.us-ashburn-1.oraclecloud.com))(connect_data=(service_name=abc_mydb_low.adb.oraclecloud.com))(security=(ssl_server_dn_match=yes)))
`

func TestRead(t *testing.T) {
	tests := map[string]struct {
		files   map[string]string
		want    []Alias
		wantErr string
	}{
		"an Autonomous Database's": {
			files: map[string]string{File: adb},
			want: []Alias{
				{
					Name:       "mydb_high",
					Descriptor: "(description= (retry_count=20)(retry_delay=3)(address=(protocol=tcps)(port=1522)(host=adb.us-ashburn-1.oraclecloud.com))(connect_data=(service_name=abc_mydb_high.adb.oraclecloud.com))(security=(ssl_server_dn_match=yes)))",
					Host:       "adb.us-ashburn-1.oraclecloud.com",
					Port:       1522,
					Service:    "abc_mydb_high.adb.oraclecloud.com",
					TLS:        true,
				},
				{
					Name:       "mydb_low",
					Descriptor: "(description= (retry_count=20)(retry_delay=3)(address=(protocol=tcps)(port=1522)(host=adb.us-ashburn-1.oraclecloud.com))(connect_data=(service_name=abc_mydb_low.adb.oraclecloud.com))(security=(ssl_server_dn_match=yes)))",
					Host:       "adb.us-ashburn-1.oraclecloud.com",
					Port:       1522,
					Service:    "abc_mydb_low.adb.oraclecloud.com",
					TLS:        true,
				},
			},
		},
		"over lines, with comments, two names, and a SID": {
			files: map[string]string{File: `# the test databases
ORCL, ORCL.WORLD =
  (DESCRIPTION =
    (ADDRESS_LIST =
      # the primary first
      (ADDRESS = (PROTOCOL = TCP)(HOST = db1.example.com)(PORT = 1521))
      (ADDRESS = (PROTOCOL = TCP)(HOST = db2.example.com)(PORT = 1531))
    )
    (CONNECT_DATA = (SID = ORCL))
  )
`},
			want: []Alias{
				{
					Name:       "ORCL",
					Descriptor: "(DESCRIPTION = (ADDRESS_LIST = (ADDRESS = (PROTOCOL = TCP)(HOST = db1.example.com)(PORT = 1521)) (ADDRESS = (PROTOCOL = TCP)(HOST = db2.example.com)(PORT = 1531)) ) (CONNECT_DATA = (SID = ORCL)) )",
					Host:       "db1.example.com",
					Port:       1521,
					Service:    "ORCL",
				},
				{
					Name:       "ORCL.WORLD",
					Descriptor: "(DESCRIPTION = (ADDRESS_LIST = (ADDRESS = (PROTOCOL = TCP)(HOST = db1.example.com)(PORT = 1521)) (ADDRESS = (PROTOCOL = TCP)(HOST = db2.example.com)(PORT = 1531)) ) (CONNECT_DATA = (SID = ORCL)) )",
					Host:       "db1.example.com",
					Port:       1521,
					Service:    "ORCL",
				},
			},
		},
		"a quoted DN holding a parenthesis": {
			files: map[string]string{File: `secure = (DESCRIPTION=(ADDRESS=(PROTOCOL=TCPS)(HOST=db)(PORT=2484))(CONNECT_DATA=(SERVICE_NAME=svc))(SECURITY=(SSL_SERVER_CERT_DN="CN=db (prod),O=Example")))`},
			want: []Alias{{
				Name:       "secure",
				Descriptor: `(DESCRIPTION=(ADDRESS=(PROTOCOL=TCPS)(HOST=db)(PORT=2484))(CONNECT_DATA=(SERVICE_NAME=svc))(SECURITY=(SSL_SERVER_CERT_DN="CN=db (prod),O=Example")))`,
				Host:       "db",
				Port:       2484,
				Service:    "svc",
				TLS:        true,
			}},
		},
		"an IFILE, relative, and an alias named twice": {
			files: map[string]string{
				File:       "IFILE = more.ora\nfirst = (DESCRIPTION=(ADDRESS=(PROTOCOL=TCP)(HOST=a)(PORT=1))(CONNECT_DATA=(SERVICE_NAME=x)))\n",
				"more.ora": "FIRST = (DESCRIPTION=(ADDRESS=(PROTOCOL=TCP)(HOST=b)(PORT=2))(CONNECT_DATA=(SERVICE_NAME=y)))\n",
			},
			want: []Alias{{
				Name:       "FIRST",
				Descriptor: "(DESCRIPTION=(ADDRESS=(PROTOCOL=TCP)(HOST=b)(PORT=2))(CONNECT_DATA=(SERVICE_NAME=y)))",
				Host:       "b",
				Port:       2,
				Service:    "y",
			}},
		},
		"an IFILE naming itself": {
			files:   map[string]string{File: "IFILE = tnsnames.ora\n"},
			wantErr: "IFILE nests more than",
		},
		"a parenthesis left open": {
			files:   map[string]string{File: "broken = (DESCRIPTION=(ADDRESS=(HOST=a)\n"},
			wantErr: "broken: a parenthesis is not closed",
		},
		"no file": {
			files:   map[string]string{},
			wantErr: "no such file",
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			for file, text := range tc.files {
				if err := os.WriteFile(filepath.Join(dir, file), []byte(text), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			path, got, err := Read(dir)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want one containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if path != filepath.Join(dir, File) {
				t.Errorf("path %q", path)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("aliases\n%+v\nwant\n%+v", got, tc.want)
			}
		})
	}
}

func TestDir(t *testing.T) {
	tests := map[string]struct {
		tnsAdmin, wallet, env string
		want                  string
		wantErr               error
	}{
		"its own":        {tnsAdmin: "/tns", wallet: "/wallet", env: "/env", want: "/tns"},
		"the wallet's":   {wallet: "/wallet", env: "/env", want: "/wallet"},
		"TNS_ADMIN's":    {env: "/env", want: "/env"},
		"none":           {wantErr: ErrNoDir},
		"blank is empty": {tnsAdmin: " ", env: "/env", want: "/env"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Setenv("TNS_ADMIN", tc.env)
			got, err := Dir(tc.tnsAdmin, tc.wallet)
			if err != tc.wantErr || got != tc.want {
				t.Errorf("Dir = %q, %v; want %q, %v", got, err, tc.want, tc.wantErr)
			}
		})
	}
}

func TestWithService(t *testing.T) {
	tests := map[string]struct {
		descriptor, want string
	}{
		"a service":   {"(DESCRIPTION=(ADDRESS=(HOST=a))(CONNECT_DATA=(SERVICE_NAME = cdb1)))", "(DESCRIPTION=(ADDRESS=(HOST=a))(CONNECT_DATA=(SERVICE_NAME=pdb2)))"},
		"a SID":       {"(DESCRIPTION=(ADDRESS=(HOST=a))(CONNECT_DATA=(sid=ORCL)))", "(DESCRIPTION=(ADDRESS=(HOST=a))(CONNECT_DATA=(SERVICE_NAME=pdb2)))"},
		"a SID's key": {"(DESCRIPTION=(CONNECT_DATA=(SERVICE_NAME=x)(INSTANCE_NAME=sid)))", "(DESCRIPTION=(CONNECT_DATA=(SERVICE_NAME=pdb2)(INSTANCE_NAME=sid)))"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if got := WithService(tc.descriptor, "pdb2"); got != tc.want {
				t.Errorf("WithService = %s, want %s", got, tc.want)
			}
		})
	}
}
