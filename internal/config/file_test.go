package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/kerberos"
)

func TestParse(t *testing.T) {
	cases := map[string]struct {
		json    string
		wantErr string
		check   func(t *testing.T, cfg Config)
	}{
		"empty object keeps defaults": {
			json: `{}`,
			check: func(t *testing.T, cfg Config) {
				if cfg.MCPListenAddr != "localhost:7432" || cfg.PoolSize != 4 || len(cfg.Connections) != 0 {
					t.Fatalf("defaults not kept: %+v", cfg)
				}
			},
		},
		"scalars override and durations parse": {
			json: `{"mcpListenAddr":"127.0.0.1:9000","queryTimeout":"90s","poolSize":2,"exactCountThreshold":5}`,
			check: func(t *testing.T, cfg Config) {
				if cfg.MCPListenAddr != "127.0.0.1:9000" || cfg.QueryTimeout.Std() != 90*time.Second || cfg.PoolSize != 2 || cfg.ExactCountThreshold != 5 {
					t.Fatalf("overrides not applied: %+v", cfg)
				}
			},
		},
		"unknown key is rejected":            {json: `{"listenAddress":"x"}`, wantErr: "unknown field"},
		"bad duration names the value":       {json: `{"queryTimeout":"soon"}`, wantErr: `"soon" is not a valid duration`},
		"trailing content is rejected":       {json: `{} {}`, wantErr: "trailing content"},
		"a listen address beyond loopback":   {json: `{"mcpListenAddr":"0.0.0.0:7432"}`, wantErr: "is not this machine's own"},
		"every interface is beyond loopback": {json: `{"mcpListenAddr":":7432"}`, wantErr: "is not this machine's own"},
		"serving other hosts is gone":        {json: `{"allowRemote":true}`, wantErr: "unknown field"},
		"TLS files are gone":                 {json: `{"tls":{"certFile":"a.pem","keyFile":"a.key"}}`, wantErr: "unknown field"},
		"a login password is gone":           {json: `{"auth":{"passwordHash":"x"}}`, wantErr: "unknown field"},
		"an MCP token is gone":               {json: `{"mcp":{"tokenHash":"x"}}`, wantErr: "unknown field"},
		"ipv6 loopback is local":             {json: `{"mcpListenAddr":"[::1]:7432"}`},
		"page sizes are checked":             {json: `{"defaultPageSize":5000}`, wantErr: "defaultPageSize"},
		"a listen address needs a port":      {json: `{"mcpListenAddr":"localhost"}`, wantErr: "not a host and a port"},
		"a duration is more than zero":       {json: `{"sessionSweepInterval":"0s"}`, wantErr: "sessionSweepInterval must be more than zero"},
		"a negative duration is refused":     {json: `{"queryTimeout":"-5s"}`, wantErr: "queryTimeout must be more than zero"},
		"the cookie name is no longer a key": {json: `{"sessionCookieName":"a"}`, wantErr: "unknown field"},
		"a license key is carried, not read": {
			json: `{"license":{"key":"not checked here"}}`,
			check: func(t *testing.T, cfg Config) {
				if cfg.License.Key != "not checked here" {
					t.Fatalf("license.key = %q", cfg.License.Key)
				}
			},
		},
		"the Free Trial and its first day": {
			json: `{"license":{"free":"free-trial","trialStart":"2026-11-19"}}`,
			check: func(t *testing.T, cfg Config) {
				if cfg.License.Free != FreeTrial || cfg.License.TrialStart.String() != "2026-11-19" || cfg.License.TrialStart.Time().Location() != time.UTC {
					t.Fatalf("license = %+v", cfg.License)
				}
			},
		},
		"the Free Trial needs its first day": {json: `{"license":{"free":"free-trial"}}`, wantErr: `license.trialStart is required when license.free is "free-trial"`},
		"a free license that is not one":     {json: `{"license":{"free":"commercial"}}`, wantErr: `license.free "commercial" is not "noncommercial" or "free-trial"`},
		"a first day that is not a day":      {json: `{"license":{"free":"free-trial","trialStart":"Nov 19"}}`, wantErr: "is not a day written as 2026-11-19"},
		"licenseKey moved into license":      {json: `{"licenseKey":"DBSELECT-1.a.b"}`, wantErr: "unknown field"},
		"a connection turned on for an AI client": {
			json: `{"connections":[{"name":"a","engine":"sqlite","file":"/data/app.db","mcp":"readWrite"},{"name":"b","engine":"sqlite","file":"/data/app.db","readOnly":true,"mcp":"readOnly"},{"name":"c","engine":"sqlite","file":"/data/app.db","mcp":"approveWrites"}]}`,
			check: func(t *testing.T, cfg Config) {
				if cfg.Connections[0].MCP != MCPReadWrite || cfg.Connections[1].MCP != MCPReadOnly || cfg.Connections[2].MCP != MCPApproveWrites {
					t.Fatalf("connections = %+v", cfg.Connections)
				}
			},
		},
		"an access level that is not one": {
			json:    `{"connections":[{"name":"a","engine":"sqlite","file":"/data/app.db","mcp":"admin"}]}`,
			wantErr: `mcp "admin" is not one of [readOnly approveWrites readWrite]`,
		},
		"an AI client may not write where no session may": {
			json:    `{"connections":[{"name":"a","engine":"sqlite","file":"/data/app.db","readOnly":true,"mcp":"readWrite"}]}`,
			wantErr: `mcp "readWrite" cannot be combined with readOnly`,
		},
		"nor ask to write there": {
			json:    `{"connections":[{"name":"a","engine":"sqlite","file":"/data/app.db","readOnly":true,"mcp":"approveWrites"}]}`,
			wantErr: `mcp "approveWrites" cannot be combined with readOnly`,
		},
		"a saved chart": {
			json: `{"connections":[{"name":"a","engine":"sqlite","file":"/data/app.db"}],"charts":[{"id":"c1","title":"Scores","connection":"a","sql":"SELECT name, score FROM people","type":"bar","x":"name","y":["score"],"created":"2026-11-14T12:00:00Z"}]}`,
			check: func(t *testing.T, cfg Config) {
				if c := cfg.Charts[0]; c.ID != "c1" || c.Type != ChartBar || c.Y[0] != "score" || c.Created.Year() != 2026 {
					t.Fatalf("chart = %+v", c)
				}
			},
		},
		"a chart needs an id": {
			json:    `{"connections":[{"name":"a","engine":"sqlite","file":"/data/app.db"}],"charts":[{"title":"Scores","connection":"a","sql":"SELECT 1","type":"bar","x":"name","y":["score"]}]}`,
			wantErr: "charts[0]: id is required",
		},
		"chart ids are unique": {
			json:    `{"connections":[{"name":"a","engine":"sqlite","file":"/data/app.db"}],"charts":[{"id":"c1","title":"One","connection":"a","sql":"SELECT 1","type":"bar","x":"name","y":["score"]},{"id":"c1","title":"Two","connection":"a","sql":"SELECT 1","type":"bar","x":"name","y":["score"]}]}`,
			wantErr: `charts[1]: id "c1" is already used by charts[0]`,
		},
		"a chart names a saved connection": {
			json:    `{"charts":[{"id":"c1","title":"Scores","connection":"gone","sql":"SELECT 1","type":"bar","x":"name","y":["score"]}]}`,
			wantErr: `chart "Scores": connection "gone" is not a saved connection`,
		},
		"a chart's own rules name the chart": {
			json:    `{"connections":[{"name":"a","engine":"sqlite","file":"/data/app.db"}],"charts":[{"id":"c1","title":"Scores","connection":"a","sql":"SELECT 1","type":"pie","x":"name","y":["a","b"]}]}`,
			wantErr: `chart "Scores": a pie takes one y column and no series`,
		},
		"a saved dashboard": {
			json: `{"connections":[{"name":"a","engine":"sqlite","file":"/data/app.db"}],"charts":[{"id":"c1","title":"Scores","connection":"a","sql":"SELECT 1","type":"bar","x":"name","y":["score"]}],"dashboards":[{"id":"d1","title":"Board","connection":"a","refresh":"15m","tiles":[{"chart":"c1","size":"wide"}],"created":"2026-11-23T12:00:00Z"}]}`,
			check: func(t *testing.T, cfg Config) {
				if d := cfg.Dashboards[0]; d.ID != "d1" || d.Refresh != "15m" || len(d.Tiles) != 1 || d.Tiles[0].Size != TileWide || d.Created.Day() != 23 {
					t.Fatalf("dashboard = %+v", d)
				}
			},
		},
		"a dashboard needs an id": {
			json:    `{"connections":[{"name":"a","engine":"sqlite","file":"/data/app.db"}],"dashboards":[{"title":"Board","connection":"a","tiles":[]}]}`,
			wantErr: "dashboards[0]: id is required",
		},
		"dashboard ids are unique": {
			json:    `{"connections":[{"name":"a","engine":"sqlite","file":"/data/app.db"}],"dashboards":[{"id":"d1","title":"One","connection":"a","tiles":[]},{"id":"d1","title":"Two","connection":"a","tiles":[]}]}`,
			wantErr: `dashboards[1]: id "d1" is already used by dashboards[0]`,
		},
		"a saved dashboard holds saved charts alone": {
			json:    `{"connections":[{"name":"a","engine":"sqlite","file":"/data/app.db"}],"dashboards":[{"id":"d1","title":"Board","connection":"a","tiles":[{"chart":"unsaved"}]}]}`,
			wantErr: `dashboard "Board": tiles[0]: chart "unsaved" is not a chart here`,
		},
		"a tile names its chart": {
			json:    `{"connections":[{"name":"a","engine":"sqlite","file":"/data/app.db"}],"dashboards":[{"id":"d1","title":"Board","connection":"a","tiles":[{"id":"c1"}]}]}`,
			wantErr: "unknown field",
		},
		"a saved query": {
			json: `{"connections":[{"name":"a","engine":"sqlite","file":"/data/app.db"}],"savedQueries":[{"id":"q1","name":"Scores","connection":"a","sql":"SELECT 1"},{"id":"q2","name":"Anywhere","sql":"SELECT 2"}]}`,
			check: func(t *testing.T, cfg Config) {
				if q := cfg.SavedQueries; len(q) != 2 || q[0].Connection != "a" || q[1].Connection != "" || q[1].SQL != "SELECT 2" {
					t.Fatalf("saved queries = %+v", q)
				}
			},
		},
		"a saved query needs an id": {
			json:    `{"savedQueries":[{"name":"Scores","sql":"SELECT 1"}]}`,
			wantErr: "savedQueries[0]: id is required",
		},
		"saved query ids are unique": {
			json:    `{"savedQueries":[{"id":"q1","name":"One","sql":"SELECT 1"},{"id":"q1","name":"Two","sql":"SELECT 2"}]}`,
			wantErr: `savedQueries[1]: id "q1" is already used by savedQueries[0]`,
		},
		"a saved query needs a name": {
			json:    `{"savedQueries":[{"id":"q1","name":" ","sql":"SELECT 1"}]}`,
			wantErr: `savedQueries[0] " ": name is required`,
		},
		"a saved query's name holds no control character": {
			json:    `{"savedQueries":[{"id":"q1","name":"a\tb","sql":"SELECT 1"}]}`,
			wantErr: "name cannot hold a control character",
		},
		"a saved query needs its sql": {
			json:    `{"savedQueries":[{"id":"q1","name":"Scores","sql":"\n"}]}`,
			wantErr: `savedQueries[0] "Scores": sql is required`,
		},
		"a saved query's connection is saved": {
			json:    `{"savedQueries":[{"id":"q1","name":"Scores","connection":"gone","sql":"SELECT 1"}]}`,
			wantErr: `savedQueries[0] "Scores": connection "gone" is not a saved connection`,
		},
		"a saved query across connections and of one": {
			json:    `{"connections":[{"name":"a","engine":"sqlite","file":"/a.db"}],"savedQueries":[{"id":"q1","name":"Scores","connection":"a","across":true,"sql":"SELECT 1"}]}`,
			wantErr: `savedQueries[0] "Scores": a query across connections belongs to none`,
		},
		"lists of databases, one of a connection no longer saved": {
			json: `{"databaseLists":[{"id":"l1","name":"Tenants","databases":[{"connection":"gone"},{"connection":"gone","database":"b"}]}]}`,
			check: func(t *testing.T, cfg Config) {
				if l := cfg.DatabaseLists; len(l) != 1 || l[0].Name != "Tenants" || !slices.Equal(l[0].Databases, []ListedDatabase{{Connection: "gone"}, {Connection: "gone", Database: "b"}}) {
					t.Fatalf("lists = %+v", l)
				}
			},
		},
		"a list of databases without an id": {
			json:    `{"databaseLists":[{"name":"Tenants","databases":[{"connection":"a"}]}]}`,
			wantErr: "databaseLists[0]: id is required",
		},
		"two lists of databases with one id": {
			json:    `{"databaseLists":[{"id":"l1","name":"A","databases":[{"connection":"a"}]},{"id":"l1","name":"B","databases":[{"connection":"a"}]}]}`,
			wantErr: `databaseLists[1]: id "l1" is already used by databaseLists[0]`,
		},
		"a list of databases without a name": {
			json:    `{"databaseLists":[{"id":"l1","name":" ","databases":[{"connection":"a"}]}]}`,
			wantErr: `databaseLists[0] " ": name is required`,
		},
		"a list of databases whose name breaks a line": {
			json:    `{"databaseLists":[{"id":"l1","name":"a\nb","databases":[{"connection":"a"}]}]}`,
			wantErr: "name cannot hold a control character",
		},
		"a list of no database": {
			json:    `{"databaseLists":[{"id":"l1","name":"Tenants","databases":[]}]}`,
			wantErr: `databaseLists[0] "Tenants": databases is required`,
		},
		"a list with a database of no connection": {
			json:    `{"databaseLists":[{"id":"l1","name":"Tenants","databases":[{"connection":"","database":"b"}]}]}`,
			wantErr: "databases[0]: connection is required",
		},
		"a list with a database twice": {
			json:    `{"databaseLists":[{"id":"l1","name":"Tenants","databases":[{"connection":"a"},{"connection":"a"}]}]}`,
			wantErr: "databases[1] is already databases[0]",
		},
		"a snippet": {
			json: `{"snippets":[{"id":"s1","letters":"big","name":"Big orders","engines":["postgresql","mysql"],"sql":"SELECT 1"},{"id":"s2","letters":"b_2","sql":"SELECT 2"}],"snippetsOff":["upd","later_built_in"]}`,
			check: func(t *testing.T, cfg Config) {
				if s := cfg.Snippets; len(s) != 2 || s[0].Name != "Big orders" || !slices.Equal(s[0].Engines, []string{"postgresql", "mysql"}) || s[1].Letters != "b_2" || len(cfg.SnippetsOff) != 2 {
					t.Fatalf("snippets = %+v, off = %v", s, cfg.SnippetsOff)
				}
			},
		},
		"a snippet needs an id": {
			json:    `{"snippets":[{"letters":"big","sql":"SELECT 1"}]}`,
			wantErr: "snippets[0]: id is required",
		},
		"snippet ids are unique": {
			json:    `{"snippets":[{"id":"s1","letters":"a","sql":"SELECT 1"},{"id":"s1","letters":"b","sql":"SELECT 1"}]}`,
			wantErr: `snippets[1]: id "s1" is already used by snippets[0]`,
		},
		"a snippet's letters are its own, in any case": {
			json:    `{"snippets":[{"id":"s1","letters":"big","sql":"SELECT 1"},{"id":"s2","letters":"BIG","sql":"SELECT 1"}]}`,
			wantErr: "snippets[1]: letters are already those of snippets[0]",
		},
		"a snippet needs letters": {
			json:    `{"snippets":[{"id":"s1","sql":"SELECT 1"}]}`,
			wantErr: "snippets[0]: letters is required",
		},
		"a snippet's letters hold no space": {
			json:    `{"snippets":[{"id":"s1","letters":"big one","sql":"SELECT 1"}]}`,
			wantErr: "snippets[0]: letters must be letters, digits, and _ alone",
		},
		"a snippet's letters are few": {
			json:    `{"snippets":[{"id":"s1","letters":"` + strings.Repeat("a", 33) + `","sql":"SELECT 1"}]}`,
			wantErr: "snippets[0]: letters must be at most 32 characters",
		},
		"a snippet's name holds no control character": {
			json:    `{"snippets":[{"id":"s1","letters":"big","name":"a\tb","sql":"SELECT 1"}]}`,
			wantErr: "snippets[0]: name cannot hold a control character",
		},
		"a snippet's engine is one": {
			json:    `{"snippets":[{"id":"s1","letters":"big","engines":["postgres9"],"sql":"SELECT 1"}]}`,
			wantErr: `snippets[0]: engines names "postgres9", which is no engine`,
		},
		"a snippet names an engine once": {
			json:    `{"snippets":[{"id":"s1","letters":"big","engines":["mysql","mysql"],"sql":"SELECT 1"}]}`,
			wantErr: `snippets[0]: engines names "mysql" twice`,
		},
		"a snippet needs its sql": {
			json:    `{"snippets":[{"id":"s1","letters":"big","sql":" \n"}]}`,
			wantErr: "snippets[0]: sql is required",
		},
		"a built-in snippet turned off is named by its letters": {
			json:    `{"snippetsOff":["upd","a b"]}`,
			wantErr: "snippetsOff[1]: letters must be letters, digits, and _ alone",
		},
		"connection needs a name": {
			json:    `{"connections":[{"url":"postgres://x/y"}]}`,
			wantErr: "connections[0]: name is required",
		},
		"connection names are unique": {
			json:    `{"connections":[{"name":"a","url":"postgres://x/y"},{"name":"a","url":"postgres://x/z"}]}`,
			wantErr: `name "a" is already used by connections[0]`,
		},
		"DynamoDB by an access key at AWS's endpoint": {
			json: `{"connections":[{"name":"a","engine":"dynamodb","username":"AKIA","password":"s","aws":{"region":"eu-west-1"}}]}`,
			check: func(t *testing.T, cfg Config) {
				c := cfg.Connections[0]
				if c.Port != 0 || c.AWS.Region != "eu-west-1" || c.Params(cfg).AWS.Region != "eu-west-1" {
					t.Fatalf("connection = %+v", c)
				}
			},
		},
		"DynamoDB Local by its endpoint": {
			json: `{"connections":[{"name":"a","engine":"dynamodb","host":"localhost","tlsMode":"disable","username":"k","password":"s","aws":{"region":"us-east-1"}}]}`,
			check: func(t *testing.T, cfg Config) {
				if cfg.Connections[0].Port != 443 {
					t.Fatalf("port = %d, want the default", cfg.Connections[0].Port)
				}
			},
		},
		"DynamoDB by a profile, its AI login by a key": {
			json: `{"connections":[{"name":"a","engine":"dynamodb","aws":{"profile":"work"},"mcpLogin":{"username":"AKIA","password":"s"}}]}`,
			check: func(t *testing.T, cfg Config) {
				if ai := cfg.Connections[0].ForAI(); ai.AWS.Profile != "" || ai.Username != "AKIA" {
					t.Fatalf("an AI client signs in as %+v", ai)
				}
			},
		},
		"DynamoDB by a URL":                {json: `{"connections":[{"name":"a","url":"dynamodb://k:s@localhost:8002?region=us-east-1&tls=disable"}]}`},
		"aws on another engine":            {json: `{"connections":[{"name":"a","host":"h","database":"d","username":"u","aws":{"region":"x"}}]}`, wantErr: "aws does not apply to postgresql"},
		"aws beside a URL":                 {json: `{"connections":[{"name":"a","url":"dynamodb://?region=x","aws":{"region":"x"}}]}`, wantErr: "aws takes the fields, not a url"},
		"DynamoDB's database":              {json: `{"connections":[{"name":"a","engine":"dynamodb","database":"d","aws":{"region":"x"}}]}`, wantErr: "database does not apply to DynamoDB"},
		"DynamoDB's key and profile":       {json: `{"connections":[{"name":"a","engine":"dynamodb","username":"k","aws":{"profile":"p"}}]}`, wantErr: "not both"},
		"DynamoDB's secret without its ID": {json: `{"connections":[{"name":"a","engine":"dynamodb","password":"s"}]}`, wantErr: "the password is an access key's secret"},
		"DynamoDB's port without a host":   {json: `{"connections":[{"name":"a","engine":"dynamodb","port":8000}]}`, wantErr: "port goes with host"},
		"http to AWS's endpoint":           {json: `{"connections":[{"name":"a","engine":"dynamodb","tlsMode":"disable"}]}`, wantErr: `tlsMode "disable" goes with host`},
		"a tunnel to AWS's endpoint":       {json: `{"connections":[{"name":"a","engine":"dynamodb","ssh":{"host":"bastion"}}]}`, wantErr: "ssh goes with host"},
		"url and host conflict": {
			json:    `{"connections":[{"name":"a","url":"postgres://x/y","host":"h"}]}`,
			wantErr: "set either url or host, not both",
		},
		"a password the keyring keeps": {
			json: `{"connections":[{"name":"a","host":"h","database":"d","username":"u","passwordStore":"keyring"},{"name":"b","url":"postgres://u@x/y","passwordStore":"keyring"}]}`,
			check: func(t *testing.T, cfg Config) {
				if cfg.Connections[0].PasswordStore != PasswordStoreKeyring || cfg.FilePasswords() != 0 {
					t.Fatalf("connections = %+v", cfg.Connections)
				}
			},
		},
		"passwordStore names a store": {
			json:    `{"connections":[{"name":"a","url":"postgres://x/y","passwordStore":"vault"}]}`,
			wantErr: `passwordStore "vault" is not "keyring"`,
		},
		"passwordStore and password conflict": {
			json:    `{"connections":[{"name":"a","host":"h","database":"d","username":"u","password":"p","passwordStore":"keyring"}]}`,
			wantErr: "password cannot be combined with passwordStore",
		},
		"passwordStore and a url's password conflict": {
			json:    `{"connections":[{"name":"a","url":"postgres://u:p@x/y","passwordStore":"keyring"}]}`,
			wantErr: "url cannot hold a password with passwordStore",
		},
		"passwordStore on a file": {
			json:    `{"connections":[{"name":"a","engine":"sqlite","file":"/data/app.db","passwordStore":"keyring"}]}`,
			wantErr: "passwordStore does not apply to a database that is a file",
		},
		"a password a command prints": {
			json: `{"connections":[{"name":"a","host":"h","database":"d","username":"u","passwordCommand":["op","read","op://Prod/db/password"]},{"name":"b","url":"postgres://u@x/y","passwordCommand":["pass","show","db"]},{"name":"c","url":"postgres://u@x/z","passwordCommand":[]}]}`,
			check: func(t *testing.T, cfg Config) {
				if got := cfg.Connections[0].PasswordCommand; !slices.Equal(got, []string{"op", "read", "op://Prod/db/password"}) {
					t.Fatalf("passwordCommand = %q", got)
				}
				if cfg.Connections[2].PasswordCommand != nil || cfg.FilePasswords() != 0 {
					t.Fatalf("connections = %+v", cfg.Connections)
				}
			},
		},
		"an AI login of its own": {
			json: `{"connections":[{"name":"a","host":"h","database":"d","username":"u","mcp":"readOnly","mcpLogin":{"username":"ai","passwordStore":"keyring"}},{"name":"t","host":"h","database":"d","username":"u","password":"t1","mcpLogin":{"username":"ai","password":"t2"}}]}`,
			check: func(t *testing.T, cfg Config) {
				if got := cfg.Connections[0].MCPLogin; got == nil || got.Username != "ai" || got.PasswordStore != PasswordStoreKeyring {
					t.Fatalf("mcpLogin = %+v", got)
				}
				if cfg.FilePasswords() != 2 {
					t.Fatalf("FilePasswords = %d, want 2", cfg.FilePasswords())
				}
			},
		},
		"an AI login needs a username":         {json: `{"connections":[{"name":"a","host":"h","database":"d","username":"u","mcpLogin":{"password":"p"}}]}`, wantErr: "mcpLogin: username is required"},
		"an AI login takes fields, not a url":  {json: `{"connections":[{"name":"a","url":"postgres://u@x/y","mcpLogin":{"username":"ai"}}]}`, wantErr: "mcpLogin takes an entry of fields, not a url"},
		"an AI login does not apply to a file": {json: `{"connections":[{"name":"a","engine":"sqlite","file":"/x.db","mcpLogin":{"username":"ai"}}]}`, wantErr: "mcpLogin does not apply to a database that is a file"},
		"an AI login's password and its keyring conflict": {
			json:    `{"connections":[{"name":"a","host":"h","database":"d","username":"u","mcpLogin":{"username":"ai","password":"p","passwordStore":"keyring"}}]}`,
			wantErr: "mcpLogin: password cannot be combined with passwordStore",
		},
		"an AI login's command and its keyring conflict": {
			json:    `{"connections":[{"name":"a","host":"h","database":"d","username":"u","mcpLogin":{"username":"ai","passwordStore":"keyring","passwordCommand":["op"]}}]}`,
			wantErr: "mcpLogin: passwordCommand cannot be combined with passwordStore",
		},
		"a name holds no control character": {json: `{"connections":[{"name":"a\u0000b","host":"h","database":"d","username":"u"}]}`, wantErr: "cannot hold a control character"},
		"passwordCommand and passwordStore conflict": {
			json:    `{"connections":[{"name":"a","host":"h","database":"d","username":"u","passwordStore":"keyring","passwordCommand":["op"]}]}`,
			wantErr: "passwordCommand cannot be combined with passwordStore",
		},
		"passwordCommand and password conflict": {
			json:    `{"connections":[{"name":"a","host":"h","database":"d","username":"u","password":"p","passwordCommand":["op"]}]}`,
			wantErr: "password cannot be combined with passwordCommand: the command prints the password",
		},
		"passwordCommand and a url's password conflict": {
			json:    `{"connections":[{"name":"a","url":"postgres://u:p@x/y","passwordCommand":["op"]}]}`,
			wantErr: "url cannot hold a password with passwordCommand: the command prints the whole URL",
		},
		"passwordCommand names a program": {
			json:    `{"connections":[{"name":"a","url":"postgres://u@x/y","passwordCommand":["","read"]}]}`,
			wantErr: "passwordCommand names no program",
		},
		"passwordCommand is a list, not a line": {
			json:    `{"connections":[{"name":"a","url":"postgres://u@x/y","passwordCommand":"op read op://Prod/db/password"}]}`,
			wantErr: "cannot unmarshal string",
		},
		"passwordCommand on a file": {
			json:    `{"connections":[{"name":"a","engine":"sqlite","file":"/data/app.db","passwordCommand":["op"]}]}`,
			wantErr: "passwordCommand does not apply to a database that is a file",
		},
		"url and database conflict": {
			json:    `{"connections":[{"name":"a","url":"postgres://x/y","database":"d"}]}`,
			wantErr: "database cannot be combined with url",
		},
		"host needs database and username": {
			json:    `{"connections":[{"name":"a","host":"h","database":"d"}]}`,
			wantErr: "username is required",
		},
		"Redis and Valkey sign in as their default user": {
			json: `{"connections":[{"name":"a","engine":"redis","host":"h","password":"p"},{"name":"b","engine":"valkey","host":"h"}]}`,
			check: func(t *testing.T, cfg Config) {
				if len(cfg.Connections) != 2 || cfg.Connections[0].Username != "" {
					t.Fatalf("connections = %+v", cfg.Connections)
				}
			},
		},
		"CockroachDB needs a database": {
			json:    `{"connections":[{"name":"a","engine":"cockroachdb","host":"h","username":"u"}]}`,
			wantErr: "database is required",
		},
		"MongoDB's entry needs no login or database": {
			json: `{"connections":[{"name":"a","engine":"mongodb","host":"h"}]}`,
			check: func(t *testing.T, cfg Config) {
				if c := cfg.Connections[0]; c.EngineOf() != dbselectv1.Engine_ENGINE_MONGODB || c.Port != 27017 {
					t.Fatalf("engine = %v, port = %d", c.EngineOf(), c.Port)
				}
			},
		},
		"Trino's Kerberos names no user": {
			json:    `{"connections":[{"name":"a","engine":"trino","host":"h","username":"u","kerberos":{"credentials":"ticketCache"}}]}`,
			wantErr: "username does not apply to a Kerberos sign-in",
		},
		"Trino's Kerberos under verify defaults the TLS port": {
			json: `{"connections":[{"name":"a","engine":"trino","host":"h","tlsMode":"verify","kerberos":{"credentials":"ticketCache"}}]}`,
			check: func(t *testing.T, cfg Config) {
				if c := cfg.Connections[0]; c.Port != 8443 {
					t.Fatalf("connection = %+v", c)
				}
			},
		},
		"a Kerberos sign-in by keytab": {
			json: `{"connections":[{"name":"a","engine":"oracle","host":"h","kerberos":{"credentials":"keytab","principal":"u@R","keytab":"/k"}}]}`,
			check: func(t *testing.T, cfg Config) {
				p := cfg.Connections[0].Params(cfg)
				if p.Kerberos == nil || p.Kerberos.Credentials != kerberos.Keytab || p.Kerberos.Keytab != "/k" || cfg.Connections[0].Port != 1521 {
					t.Fatalf("params = %+v, %+v", p, p.Kerberos)
				}
			},
		},
		"a Kerberos sign-in by password keeps it as any": {
			json: `{"connections":[{"name":"a","engine":"oracle","host":"h","password":"p","kerberos":{"credentials":"password","principal":"u@R"}}]}`,
		},
		"a Kerberos sign-in by ticket cache takes no password": {
			json:    `{"connections":[{"name":"a","engine":"oracle","host":"h","password":"p","kerberos":{"credentials":"ticketCache"}}]}`,
			wantErr: "takes no password",
		},
		"a Kerberos sign-in takes no username": {
			json:    `{"connections":[{"name":"a","engine":"oracle","host":"h","username":"u","kerberos":{"credentials":"ticketCache"}}]}`,
			wantErr: "username does not apply to a Kerberos sign-in",
		},
		"a Kerberos sign-in names a user where the engine's does": {
			json: `{"connections":[{"name":"a","engine":"postgresql","host":"h","database":"d","username":"reader","kerberos":{"credentials":"ticketCache"}}]}`,
			check: func(t *testing.T, cfg Config) {
				p := cfg.Connections[0].Params(cfg)
				if p.Kerberos == nil || p.Username != "reader" {
					t.Fatalf("params = %+v", p)
				}
			},
		},
		"Kerberos is the engine's to take": {
			json:    `{"connections":[{"name":"a","engine":"mysql","host":"h","kerberos":{"credentials":"ticketCache"}}]}`,
			wantErr: "kerberos does not apply to MySQL",
		},
		"Kerberos is the protocol's to take": {
			json:    `{"connections":[{"name":"a","engine":"clickhouse","host":"h","kerberos":{"credentials":"ticketCache"}}]}`,
			wantErr: "kerberos does not apply to ClickHouse's native protocol: set protocol to one of [http]",
		},
		"Kerberos over ClickHouse's HTTP interface": {
			json: `{"connections":[{"name":"a","engine":"clickhouse","host":"h","protocol":"http","kerberos":{"credentials":"ticketCache","servicePrincipal":"HTTP/h.example"}}]}`,
			check: func(t *testing.T, cfg Config) {
				if p := cfg.Connections[0].Params(cfg); p.Kerberos == nil || p.Kerberos.ServicePrincipal != "HTTP/h.example" || cfg.Connections[0].Port != 8123 {
					t.Errorf("params = %+v", p)
				}
			},
		},
		"a service principal is the engine's to take": {
			json:    `{"connections":[{"name":"a","engine":"oracle","host":"h","kerberos":{"credentials":"ticketCache","servicePrincipal":"oracle/h@R"}}]}`,
			wantErr: "servicePrincipal does not apply to Oracle, whose server names its own",
		},
		"Kerberos needs credentials it knows": {
			json:    `{"connections":[{"name":"a","engine":"oracle","host":"h","kerberos":{"credentials":"magic"}}]}`,
			wantErr: `credentials "magic"`,
		},
		"a keytab needs its path": {
			json:    `{"connections":[{"name":"a","engine":"oracle","host":"h","kerberos":{"credentials":"keytab","principal":"u"}}]}`,
			wantErr: "keytab's path",
		},
		"Kerberos takes the fields": {
			json:    `{"connections":[{"name":"a","url":"oracle://h:1521/s","kerberos":{"credentials":"ticketCache"}}]}`,
			wantErr: "kerberos takes the fields",
		},
		"an Oracle TNS alias in place of the host": {
			json: `{"connections":[{"name":"a","engine":"oracle","username":"u","tlsMode":"verify","oracle":{"tnsAlias":"prod","wallet":"/w"}}]}`,
			check: func(t *testing.T, cfg Config) {
				c := cfg.Connections[0]
				p := c.Params(cfg)
				if p.Oracle == nil || p.Oracle.TNSAlias != "prod" || p.Oracle.Wallet != "/w" || c.Port != 0 || p.Host != "" {
					t.Fatalf("params = %+v, %+v", p, p.Oracle)
				}
			},
		},
		"an Oracle wallet beside the host": {
			json: `{"connections":[{"name":"a","engine":"oracle","host":"h","database":"FREEPDB1","username":"u","tlsMode":"require","oracle":{"wallet":"/w"}}]}`,
		},
		"an empty oracle is none": {
			json: `{"connections":[{"name":"a","engine":"oracle","host":"h","database":"FREEPDB1","username":"u","oracle":{"tnsAlias":" "}}]}`,
			check: func(t *testing.T, cfg Config) {
				if cfg.Connections[0].Oracle != nil {
					t.Fatalf("oracle = %+v", cfg.Connections[0].Oracle)
				}
			},
		},
		"an Oracle TNS alias names the server": {
			json:    `{"connections":[{"name":"a","engine":"oracle","host":"h","username":"u","oracle":{"tnsAlias":"prod"}}]}`,
			wantErr: "oracle.tnsAlias names the server",
		},
		"an Oracle wallet is for TLS": {
			json:    `{"connections":[{"name":"a","engine":"oracle","host":"h","username":"u","oracle":{"wallet":"/w"}}]}`,
			wantErr: "oracle.wallet holds the certificates of TCPS",
		},
		"an Oracle tnsAdmin is for an alias": {
			json:    `{"connections":[{"name":"a","engine":"oracle","host":"h","username":"u","oracle":{"tnsAdmin":"/t"}}]}`,
			wantErr: "oracle.tnsAdmin applies to oracle.tnsAlias alone",
		},
		"oracle is Oracle's": {
			json:    `{"connections":[{"name":"a","engine":"mysql","host":"h","username":"u","oracle":{"tnsAlias":"prod"}}]}`,
			wantErr: "oracle does not apply to MySQL",
		},
		"oracle takes the fields": {
			json:    `{"connections":[{"name":"a","url":"oracle://u@h/s","oracle":{"wallet":"/w"}}]}`,
			wantErr: "oracle takes the fields",
		},
		"a Trino JWT kept in the keyring, with no username": {
			json: `{"connections":[{"name":"a","engine":"trino","host":"h","tlsMode":"verify","jwt":true,"passwordStore":"keyring"}]}`,
			check: func(t *testing.T, cfg Config) {
				if p := cfg.Connections[0].Params(cfg); !p.JWT || p.Username != "" {
					t.Fatalf("params = %+v", p)
				}
			},
		},
		"a Trino client certificate alone, with no username": {
			json: `{"connections":[{"name":"a","engine":"trino","host":"h","tlsMode":"verify","clientCertificate":{"certificate":" ~/c.pem ","key":"~/c.key"}}]}`,
			check: func(t *testing.T, cfg Config) {
				p := cfg.Connections[0].Params(cfg)
				if c := p.ClientCertificate; c == nil || c.Certificate != "~/c.pem" || c.Key != "~/c.key" {
					t.Fatalf("params = %+v, %+v", p, c)
				}
			},
		},
		"a client certificate beside a JWT": {
			json: `{"connections":[{"name":"a","engine":"trino","host":"h","tlsMode":"verify","jwt":true,"password":"t","clientCertificate":{"certificate":"/c.pem","key":"/c.key"}}]}`,
		},
		"an empty client certificate is none": {
			json: `{"connections":[{"name":"a","engine":"trino","host":"h","username":"u","clientCertificate":{"certificate":" ","key":""}}]}`,
			check: func(t *testing.T, cfg Config) {
				if cfg.Connections[0].ClientCertificate != nil {
					t.Fatalf("clientCertificate = %+v", cfg.Connections[0].ClientCertificate)
				}
			},
		},
		"a client certificate needs its key": {
			json:    `{"connections":[{"name":"a","engine":"trino","host":"h","clientCertificate":{"certificate":"/c.pem"}}]}`,
			wantErr: "clientCertificate needs both",
		},
		"a client certificate is an engine's that takes one": {
			json:    `{"connections":[{"name":"a","engine":"mysql","host":"h","username":"u","clientCertificate":{"certificate":"/c.pem","key":"/c.key"}}]}`,
			wantErr: "clientCertificate does not apply to MySQL",
		},
		"a client certificate takes the fields": {
			json:    `{"connections":[{"name":"a","url":"trino://u@h/memory","clientCertificate":{"certificate":"/c.pem","key":"/c.key"}}]}`,
			wantErr: "clientCertificate takes the fields",
		},
		"a JWT is an engine's that takes one": {
			json:    `{"connections":[{"name":"a","engine":"oracle","host":"h","username":"u","jwt":true,"password":"t"}]}`,
			wantErr: "jwt does not apply to Oracle",
		},
		"a JWT needs its token": {
			json:    `{"connections":[{"name":"a","engine":"trino","host":"h","tlsMode":"verify","jwt":true}]}`,
			wantErr: "jwt needs the token",
		},
		"a JWT is not Kerberos": {
			json:    `{"connections":[{"name":"a","engine":"trino","host":"h","tlsMode":"verify","jwt":true,"password":"t","kerberos":{"credentials":"ticketCache"}}]}`,
			wantErr: "jwt cannot be combined with kerberos",
		},
		"a JWT takes the fields": {
			json:    `{"connections":[{"name":"a","url":"trino://u@h/memory","jwt":true}]}`,
			wantErr: "jwt takes the fields",
		},
		"a JWT entry's AI login is a token of its own, with no username": {
			json: `{"connections":[{"name":"a","engine":"trino","host":"h","tlsMode":"verify","jwt":true,"password":"t","clientCertificate":{"certificate":"/c.pem","key":"/c.key"},"mcpLogin":{"password":"ai"}}]}`,
			check: func(t *testing.T, cfg Config) {
				p := cfg.Connections[0].ForAI().Params(cfg)
				if !p.JWT || p.Password != "ai" || p.Username != "" || p.ClientCertificate == nil {
					t.Fatalf("params = %+v", p)
				}
			},
		},
		"an Elasticsearch API key kept in the keyring, with no username": {
			json: `{"connections":[{"name":"a","engine":"elasticsearch","host":"h","tlsMode":"verify","apiKey":true,"passwordStore":"keyring"}]}`,
			check: func(t *testing.T, cfg Config) {
				if p := cfg.Connections[0].Params(cfg); !p.APIKey || p.Username != "" || p.Port != 9200 {
					t.Fatalf("params = %+v", p)
				}
			},
		},
		"an OpenSearch entry signs in as no one": {
			json: `{"connections":[{"name":"a","engine":"opensearch","host":"h"}]}`,
		},
		"an API key's entry's AI login is a key of its own, with no username": {
			json: `{"connections":[{"name":"a","engine":"elasticsearch","host":"h","apiKey":true,"password":"k","mcpLogin":{"password":"ai"}}]}`,
			check: func(t *testing.T, cfg Config) {
				if p := cfg.Connections[0].ForAI().Params(cfg); !p.APIKey || p.Password != "ai" || p.Username != "" {
					t.Fatalf("params = %+v", p)
				}
			},
		},
		"an API key is an engine's that takes one": {
			json:    `{"connections":[{"name":"a","engine":"trino","host":"h","username":"u","apiKey":true,"password":"k"}]}`,
			wantErr: "apiKey does not apply to Trino",
		},
		"an API key needs its key": {
			json:    `{"connections":[{"name":"a","engine":"elasticsearch","host":"h","apiKey":true}]}`,
			wantErr: "apiKey needs the key",
		},
		"an API key names its own user": {
			json:    `{"connections":[{"name":"a","engine":"elasticsearch","host":"h","username":"u","apiKey":true,"password":"k"}]}`,
			wantErr: "username does not apply to an API key",
		},
		"an API key takes the fields": {
			json:    `{"connections":[{"name":"a","engine":"elasticsearch","url":"https://h:9200","apiKey":true}]}`,
			wantErr: "apiKey takes the fields",
		},
		"an Oracle entry names a target": {
			json:    `{"connections":[{"name":"a","engine":"oracle","username":"u"}]}`,
			wantErr: "either url, host, or oracle.tnsAlias is required",
		},
		"host defaults the port": {
			json: `{"connections":[{"name":"a","host":"h","database":"d","username":"u"}]}`,
			check: func(t *testing.T, cfg Config) {
				if cfg.Connections[0].Port != 5432 {
					t.Fatalf("port = %d", cfg.Connections[0].Port)
				}
			},
		},
		"an unknown engine is refused": {
			json:    `{"connections":[{"name":"a","engine":"db2","host":"h","database":"d","username":"u"}]}`,
			wantErr: `engine "db2" is not one of`,
		},
		"a saved connection is none across others": {
			json:    `{"connections":[{"name":"a","engine":"across"}]}`,
			wantErr: `engine "across" is not one of`,
		},
		"a named engine is accepted": {
			json: `{"connections":[{"name":"a","engine":"postgresql","host":"h","database":"d","username":"u"}]}`,
			check: func(t *testing.T, cfg Config) {
				if got := cfg.Connections[0].EngineOf(); got != dbselectv1.Engine_ENGINE_POSTGRESQL {
					t.Fatalf("engine = %v", got)
				}
			},
		},
		"a MySQL host defaults its own port and takes its own TLS modes": {
			json: `{"connections":[{"name":"a","engine":"mysql","host":"h","database":"d","username":"u","tlsMode":"verify-identity"}]}`,
			check: func(t *testing.T, cfg Config) {
				if cfg.Connections[0].Port != 3306 || cfg.Connections[0].EngineOf() != dbselectv1.Engine_ENGINE_MYSQL {
					t.Fatalf("connection = %+v", cfg.Connections[0])
				}
			},
		},
		"a SQL Server host defaults its own port and takes its own TLS modes": {
			json: `{"connections":[{"name":"a","engine":"sqlserver","host":"h","username":"u","tlsMode":"strict"}]}`,
			check: func(t *testing.T, cfg Config) {
				if cfg.Connections[0].Port != 1433 {
					t.Fatalf("connection = %+v", cfg.Connections[0])
				}
			},
		},
		"an Oracle host defaults its own port": {
			json: `{"connections":[{"name":"a","engine":"oracle","host":"h","database":"FREEPDB1","username":"u"}]}`,
			check: func(t *testing.T, cfg Config) {
				if cfg.Connections[0].Port != 1521 {
					t.Fatalf("connection = %+v", cfg.Connections[0])
				}
			},
		},
		"a ClickHouse host over HTTPS defaults its protocol's TLS port": {
			json: `{"connections":[{"name":"a","engine":"clickhouse","host":"h","username":"u","protocol":"http","tlsMode":"verify"}]}`,
			check: func(t *testing.T, cfg Config) {
				if c := cfg.Connections[0]; c.Port != 8443 || c.Params(cfg).Protocol != "http" {
					t.Fatalf("connection = %+v", c)
				}
			},
		},
		"a ClickHouse host with TLS defaults the native protocol's TLS port": {
			json: `{"connections":[{"name":"a","engine":"clickhouse","host":"h","username":"u","tlsMode":"require"}]}`,
			check: func(t *testing.T, cfg Config) {
				if c := cfg.Connections[0]; c.Port != 9440 {
					t.Fatalf("connection = %+v", c)
				}
			},
		},
		"a Trino host defaults HTTP's port": {
			json: `{"connections":[{"name":"a","engine":"trino","host":"h","username":"u"}]}`,
			check: func(t *testing.T, cfg Config) {
				if c := cfg.Connections[0]; c.Port != 8080 {
					t.Fatalf("connection = %+v", c)
				}
			},
		},
		"a Trino host under disable defaults HTTP's port": {
			json: `{"connections":[{"name":"a","engine":"trino","host":"h","username":"u","tlsMode":"disable"}]}`,
			check: func(t *testing.T, cfg Config) {
				if c := cfg.Connections[0]; c.Port != 8080 {
					t.Fatalf("connection = %+v", c)
				}
			},
		},
		"a Trino host under require defaults the TLS port": {
			json: `{"connections":[{"name":"a","engine":"trino","host":"h","username":"u","tlsMode":"require"}]}`,
			check: func(t *testing.T, cfg Config) {
				if c := cfg.Connections[0]; c.Port != 8443 {
					t.Fatalf("connection = %+v", c)
				}
			},
		},
		"a Trino port given under TLS is kept": {
			json: `{"connections":[{"name":"a","engine":"trino","host":"h","port":8099,"username":"u","tlsMode":"verify"}]}`,
			check: func(t *testing.T, cfg Config) {
				if c := cfg.Connections[0]; c.Port != 8099 {
					t.Fatalf("connection = %+v", c)
				}
			},
		},
		"a TLS mode leaves the port of an engine without a TLS port": {
			json: `{"connections":[{"name":"a","engine":"mongodb","host":"h","tlsMode":"verify"}]}`,
			check: func(t *testing.T, cfg Config) {
				if c := cfg.Connections[0]; c.Port != 27017 {
					t.Fatalf("connection = %+v", c)
				}
			},
		},
		"a protocol the engine lacks is refused": {
			json:    `{"connections":[{"name":"a","engine":"clickhouse","host":"h","username":"u","protocol":"grpc"}]}`,
			wantErr: `protocol "grpc" is not one of [native http]`,
		},
		"a protocol on an engine with one is refused": {
			json:    `{"connections":[{"name":"a","engine":"mysql","host":"h","username":"u","protocol":"http"}]}`,
			wantErr: `protocol "http" is not one of []`,
		},
		"a protocol beside a URL is refused": {
			json:    `{"connections":[{"name":"a","url":"clickhouse://u@h/d","protocol":"http"}]}`,
			wantErr: "protocol cannot be combined with url",
		},
		"a TLS mode of another engine is refused": {
			json:    `{"connections":[{"name":"a","engine":"oracle","host":"h","username":"u","tlsMode":"verify-full"}]}`,
			wantErr: `tlsMode "verify-full" is not one of`,
		},
		"a MySQL host needs no database": {
			json: `{"connections":[{"name":"a","engine":"mysql","host":"h","username":"u"}]}`,
		},
		"a file": {
			json: `{"connections":[{"name":"a","engine":"sqlite","file":"/data/app.db","readOnly":true}]}`,
			check: func(t *testing.T, cfg Config) {
				if c := cfg.Connections[0]; c.File != "/data/app.db" || c.Port != 0 || c.EngineOf() != dbselectv1.Engine_ENGINE_SQLITE {
					t.Fatalf("connection = %+v", c)
				}
			},
		},
		"data files": {
			json: `{"connections":[{"name":"a","engine":"files","files":[{"path":"~/orders.csv","csv":{"delimiter":";","quote":"","header":false}},{"path":"/data/b.tsv"}]}]}`,
			check: func(t *testing.T, cfg Config) {
				c := cfg.Connections[0]
				if c.EngineOf() != dbselectv1.Engine_ENGINE_FILES || len(c.Files) != 2 || c.Files[0].Path != "~/orders.csv" || c.Files[1].CSV != nil {
					t.Fatalf("connection = %+v", c)
				}
				if back := DataFilesOf(DataFilesProto(c.Files)); !reflect.DeepEqual(back, c.Files) {
					t.Fatalf("read back %+v, want %+v", back, c.Files)
				}
			},
		},
		"data files of every kind": {
			json: `{"connections":[{"name":"a","engine":"files","files":[{"path":"a.json","json":{"rows":"inside","path":"data.items","levels":0}},` +
				`{"path":"b.xlsx","workbook":{"sheets":[{"name":"Q1","range":"B3:H40","headerRow":0,"headerRows":2,"fillMerged":true},{"name":"Q2","headerRow":4,"shown":true}]},"added":[{"name":"rates","sheet":{"name":"Q1","range":"K1:L9"}}]},` +
				`{"path":"c.dbf","dbf":{"encoding":"cp850","deleted":"show"}}]}]}`,
			check: func(t *testing.T, cfg Config) {
				c := cfg.Connections[0]
				if c.Files[0].JSON == nil || len(c.Files[1].Workbook.Sheets) != 2 || c.Files[2].DBF.Deleted != "show" {
					t.Fatalf("connection = %+v", c)
				}
				if back := DataFilesOf(DataFilesProto(c.Files)); !reflect.DeepEqual(back, c.Files) {
					t.Fatalf("read back %+v, want %+v", back, c.Files)
				}
			},
		},
		"a table added to a file has a name": {
			json:    `{"connections":[{"name":"a","engine":"files","files":[{"path":"a","added":[{"name":"x","json":{"path":"b"}},{"name":"X","json":{"path":"c"}}]}]}]}`,
			wantErr: "each table added to a has a name, and no other's",
		},
		"a table added to a file is read one way": {
			json:    `{"connections":[{"name":"a","engine":"files","files":[{"path":"a","added":[{"name":"x"}]}]}]}`,
			wantErr: "the table x added to a is read by sheet or by json",
		},
		"a data file is read one way": {
			json:    `{"connections":[{"name":"a","engine":"files","files":[{"path":"a","csv":{"header":true},"json":{"rows":"lines"}}]}]}`,
			wantErr: "a is read one way, as csv, json, workbook, dbf, or backup",
		},
		"a backup's certificate has a password": {
			json: `{"connections":[{"name":"a","engine":"files","password":"p","files":[{"path":"a.bak","backup":{"set":2,"certificate":"c.cer","privateKey":"c.pvk"}}]}]}`,
		},
		"a backup's certificate needs its key's password": {
			json:    `{"connections":[{"name":"a","engine":"files","files":[{"path":"a.bak","backup":{"certificate":"c.cer","privateKey":"c.pvk"}}]}]}`,
			wantErr: "the private key's password is missing",
		},
		"a backup's certificate needs its key": {
			json:    `{"connections":[{"name":"a","engine":"files","files":[{"path":"a.bak","backup":{"certificate":"c.cer"}}]}]}`,
			wantErr: "backup of a.bak needs both its certificate's path and its privateKey's",
		},
		"a backup's password has one place": {
			json:    `{"connections":[{"name":"a","engine":"files","password":"p","passwordStore":"keyring","files":[{"path":"a.bak","backup":{"certificate":"c.cer","privateKey":"c.pvk"}}]}]}`,
			wantErr: "password cannot be combined with passwordStore",
		},
		"a password is a certificate's alone": {
			json:    `{"connections":[{"name":"a","engine":"files","password":"p","files":[{"path":"a.bak"}]}]}`,
			wantErr: "password does not apply to a database that is a file",
		},
		"rows of JSON are of a kind": {
			json:    `{"connections":[{"name":"a","engine":"files","files":[{"path":"a","json":{"rows":"row"}}]}]}`,
			wantErr: "json.rows of a is array, lines, values, inside, or object",
		},
		"deleted rows are left out or shown": {
			json:    `{"connections":[{"name":"a","engine":"files","files":[{"path":"a","dbf":{"deleted":"yes"}}]}]}`,
			wantErr: "dbf.deleted of a is leave-out, show, or only",
		},
		"data files need one": {
			json:    `{"connections":[{"name":"a","engine":"files"}]}`,
			wantErr: "files is required",
		},
		"each data file needs its path": {
			json:    `{"connections":[{"name":"a","engine":"files","files":[{"csv":{"delimiter":","}}]}]}`,
			wantErr: "each of files needs its path",
		},
		"data files are not a file": {
			json:    `{"connections":[{"name":"a","engine":"files","file":"/data/a.csv"}]}`,
			wantErr: "data files are named by files",
		},
		"another engine has no data files": {
			json:    `{"connections":[{"name":"a","engine":"sqlite","file":"/data/a.db","files":[{"path":"/data/a.csv"}]}]}`,
			wantErr: `files needs "engine": "files"`,
		},
		"a server has no data files": {
			json:    `{"connections":[{"name":"a","engine":"postgresql","host":"h","database":"d","username":"u","files":[{"path":"/data/a.csv"}]}]}`,
			wantErr: `files needs "engine": "files"`,
		},
		"a file by URL": {
			json: `{"connections":[{"name":"a","url":"sqlite:/data/app.db"}]}`,
			check: func(t *testing.T, cfg Config) {
				if got := cfg.Connections[0].EngineOf(); got != dbselectv1.Engine_ENGINE_SQLITE {
					t.Fatalf("engine = %v", got)
				}
			},
		},
		"a file engine needs a file": {
			json:    `{"connections":[{"name":"a","engine":"sqlite"}]}`,
			wantErr: "either url or file is required",
		},
		"a file has no server": {
			json:    `{"connections":[{"name":"a","engine":"sqlite","file":"/data/app.db","username":"u"}]}`,
			wantErr: "username does not apply to a database that is a file",
		},
		"an Access file has a password": {
			json: `{"connections":[{"name":"a","engine":"access","file":"/data/shop.accdb","password":"p"}]}`,
			check: func(t *testing.T, cfg Config) {
				p := cfg.Connections[0].Params(cfg)
				if p.File != "/data/shop.accdb" || p.Password != "p" || p.Engine != dbselectv1.Engine_ENGINE_ACCESS {
					t.Fatalf("params = %+v", p)
				}
			},
		},
		"an Access file's password may be a command's": {
			json: `{"connections":[{"name":"a","engine":"access","file":"/data/shop.accdb","passwordCommand":["pass","shop"]}]}`,
			check: func(t *testing.T, cfg Config) {
				if got := cfg.Connections[0].PasswordCommand; len(got) != 2 {
					t.Fatalf("command = %q", got)
				}
			},
		},
		"an Access file has no server": {
			json:    `{"connections":[{"name":"a","engine":"access","file":"/data/shop.accdb","username":"u"}]}`,
			wantErr: "username does not apply to a database that is a file",
		},
		"an Access file is this machine's": {
			json:    `{"connections":[{"name":"a","engine":"access","file":"/data/shop.accdb","ssh":{"host":"app"}}]}`,
			wantErr: "ssh does not apply to Microsoft Access",
		},
		"an Access file has no URL": {
			json:    `{"connections":[{"name":"a","engine":"access","url":"access:/data/shop.accdb"}]}`,
			wantErr: "is opened by its file, not by a url",
		},
		"a SQLite file has no password": {
			json:    `{"connections":[{"name":"a","engine":"sqlite","file":"/data/app.db","password":"p"}]}`,
			wantErr: "password does not apply to a database that is a file",
		},
		"a file over SSH needs the host": {
			json:    `{"connections":[{"name":"a","engine":"sqlite","file":"/data/app.db","ssh":{}}]}`,
			wantErr: "ssh.host is required",
		},
		"a file on a server is where the server's user has it": {
			json: `{"connections":[{"name":"a","engine":"sqlite","file":"~/app.db","ssh":{"host":"app","user":"www-data"}}]}`,
			check: func(t *testing.T, cfg Config) {
				p := cfg.Connections[0].Params(cfg)
				if p.File != "~/app.db" || p.SSH == nil || p.SSH.Host != "app" || p.SSH.User != "www-data" {
					t.Fatalf("file = %q, ssh = %+v", p.File, p.SSH)
				}
			},
		},
		"a server engine takes no file": {
			json:    `{"connections":[{"name":"a","host":"h","database":"d","username":"u","file":"/data/app.db"}]}`,
			wantErr: `file needs "engine": "sqlite"`,
		},
		"a URL's scheme names the engine": {
			json: `{"connections":[{"name":"a","url":"mariadb://u@h/d"}]}`,
			check: func(t *testing.T, cfg Config) {
				if got := cfg.Connections[0].EngineOf(); got != dbselectv1.Engine_ENGINE_MARIADB {
					t.Fatalf("engine = %v", got)
				}
			},
		},
		"PostgreSQL's TLS mode is not MySQL's": {
			json:    `{"connections":[{"name":"a","engine":"mysql","host":"h","database":"d","username":"u","tlsMode":"verify-full"}]}`,
			wantErr: `tlsMode "verify-full"`,
		},
		"the TLS mode is validated": {
			json:    `{"connections":[{"name":"a","host":"h","database":"d","username":"u","tlsMode":"maybe"}]}`,
			wantErr: `tlsMode "maybe"`,
		},
		"ssh needs a host": {
			json:    `{"connections":[{"name":"a","url":"postgres://x/y","ssh":{}}]}`,
			wantErr: "ssh.host is required",
		},
		"a color and a confirm before writes": {
			json: `{"connections":[{"name":"a","engine":"sqlite","file":"/data/app.db","color":"#D92d20","confirmWrites":true},{"name":"b","engine":"sqlite","file":"/data/b.db"}]}`,
			check: func(t *testing.T, cfg Config) {
				if a, b := cfg.Connections[0], cfg.Connections[1]; a.Color != "#D92d20" || !a.ConfirmWrites || b.Color != "" || b.ConfirmWrites {
					t.Fatalf("connections = %+v", cfg.Connections)
				}
				written, err := json.Marshal(cfg.Connections)
				if err != nil {
					t.Fatal(err)
				}
				if got := string(written); !strings.Contains(got, `"color":"#D92d20","confirmWrites":true`) || strings.Count(got, "color") != 1 || strings.Count(got, "confirmWrites") != 1 {
					t.Fatalf("written = %s", got)
				}
			},
		},
		"a color by name is refused": {
			json:    `{"connections":[{"name":"a","engine":"sqlite","file":"/data/app.db","color":"red"}]}`,
			wantErr: `connection "a": color "red" is not a color as #rrggbb, such as #d92d20`,
		},
		"a short color is refused": {
			json:    `{"connections":[{"name":"a","engine":"sqlite","file":"/data/app.db","color":"#f00"}]}`,
			wantErr: `color "#f00" is not a color as #rrggbb`,
		},
		"a color of other digits is refused": {
			json:    `{"connections":[{"name":"a","engine":"sqlite","file":"/data/app.db","color":"#d92g20"}]}`,
			wantErr: `color "#d92g20" is not a color as #rrggbb`,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			cfg, err := parse([]byte(tc.json))
			if tc.wantErr != "" {
				if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error = %v, want ErrInvalid containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if tc.check != nil {
				tc.check(t, cfg)
			}
		})
	}
}

func TestOpen(t *testing.T) {
	t.Run("an explicit path that is missing is an error", func(t *testing.T) {
		if _, err := Open(filepath.Join(t.TempDir(), "missing.json"), ""); err == nil {
			t.Fatal("expected an error")
		}
	})
	t.Run("the environment's path that is missing is an error", func(t *testing.T) {
		t.Setenv(EnvPath, filepath.Join(t.TempDir(), "missing.json"))
		if _, err := Open("", ""); err == nil {
			t.Fatal("expected an error")
		}
	})
	t.Run("a missing default path is the defaults, written there later", func(t *testing.T) {
		dir := t.TempDir()
		for _, env := range []string{"XDG_CONFIG_HOME", "HOME", "AppData"} {
			t.Setenv(env, dir)
		}
		t.Setenv(EnvPath, "")
		base, err := os.UserConfigDir()
		if err != nil || !strings.HasPrefix(base, dir) {
			t.Fatalf("config dir = %q, %v", base, err)
		}
		store, err := Open("", "")
		if err != nil {
			t.Fatal(err)
		}
		want := filepath.Join(base, "dbselect", "config.json")
		if store.Path() != want || store.Config().MCPListenAddr != Default().MCPListenAddr {
			t.Fatalf("path = %q, config = %+v", store.Path(), store.Config())
		}
		if _, err := store.Update(func(c *Config) error {
			c.PoolSize = 2
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if data, err := os.ReadFile(want); err != nil || string(data) != "{\n  \"poolSize\": 2\n}\n" {
			t.Fatalf("file = %q, %v", data, err)
		}
	})
	t.Run("a file is read", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "config.json")
		if err := os.WriteFile(path, []byte(`{"poolSize":7}`), 0o600); err != nil {
			t.Fatal(err)
		}
		store, err := Open(path, "")
		if err != nil {
			t.Fatal(err)
		}
		if store.Config().PoolSize != 7 || store.Started().PoolSize != 7 || store.GroupOrWorldReadable() {
			t.Fatalf("config = %+v", store.Config())
		}
	})
	t.Run("an invalid file names itself", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "config.json")
		if err := os.WriteFile(path, []byte(`{"poolSize":0}`), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := Open(path, ""); err == nil || !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), "poolSize") {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestDuration(t *testing.T) {
	tests := map[string]struct {
		d    time.Duration
		want string
	}{
		"seconds":           {30 * time.Second, `"30s"`},
		"whole minutes":     {2 * time.Minute, `"2m"`},
		"whole hours":       {time.Hour, `"1h"`},
		"hours and minutes": {90 * time.Minute, `"1h30m"`},
		"minutes and more":  {150 * time.Second, `"2m30s"`},
		"a fraction":        {1500 * time.Millisecond, `"1.5s"`},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			data, err := json.Marshal(Duration(tt.d))
			if err != nil || string(data) != tt.want {
				t.Fatalf("marshal = %s, %v, want %s", data, err, tt.want)
			}
			var back Duration
			if err := json.Unmarshal(data, &back); err != nil || back.Std() != tt.d {
				t.Fatalf("unmarshal = %v, %v", back, err)
			}
		})
	}
}

func TestIsLoopback(t *testing.T) {
	tests := map[string]bool{
		"localhost":           true,
		"localhost:7432":      true,
		"LOCALHOST:7432":      true,
		"127.0.0.1:7432":      true,
		"127.0.0.1":           true,
		"[::1]:7432":          true,
		"[::1]":               true,
		"":                    false,
		":7432":               false,
		"0.0.0.0:7432":        false,
		"192.168.1.5:7432":    false,
		"example.com":         false,
		"evil.example:7432":   false,
		"localhost.evil.test": false,
	}
	for host, want := range tests {
		t.Run(host, func(t *testing.T) {
			if got := IsLoopback(host); got != want {
				t.Errorf("IsLoopback(%q) = %t, want %t", host, got, want)
			}
		})
	}
}

// exported is a config with one of everything an export chooses between.
func exported(t *testing.T) Config {
	t.Helper()
	cfg := Default()
	cfg.PoolSize = 9
	cfg.MCPEnabled, cfg.MCPToken = true, "mcp-token-mcp-token-mcp-token-mcp-token"
	cfg.License = License{Key: "DBSELECT-1.payload.signature", Free: Noncommercial, TrialStart: DayOf(time.Date(2026, 11, 19, 0, 0, 0, 0, time.UTC))}
	cfg.Connections = []Connection{
		{Name: "fields", Engine: "postgresql", Host: "db.internal", Port: 5432, Database: "app", Username: "reader", Password: "hunter2", SSH: &SSH{Host: "bastion"}, MCP: MCPReadOnly, Color: "#d92d20", ConfirmWrites: true},
		{Name: "url", URL: "postgres://admin:hunter3@db.example.com/prod?sslmode=require&password=hunter4"},
		{Name: "file", Engine: "sqlite", File: "/data/notes.db", ReadOnly: true},
	}
	cfg.Charts = []Chart{
		{ID: "c1", Title: "Signups", Connection: "fields", SQL: "SELECT day, n FROM signups", Type: ChartLine, X: "day", Y: []string{"n"}},
		{ID: "c2", Title: "Notes by tag", Connection: "file", SQL: "SELECT tag, count(*) AS n FROM notes GROUP BY tag", Type: ChartPie, X: "tag", Y: []string{"n"}},
	}
	cfg.Dashboards = []Dashboard{
		{ID: "d1", Title: "Growth board", Connection: "fields", Tiles: []Tile{{Chart: "c1", Size: TileWide}}},
		{ID: "d2", Title: "Tag board", Connection: "file", Refresh: "5m", Tiles: []Tile{{Chart: "c2"}}},
	}
	cfg.DatabaseLists = []DatabaseList{
		{ID: "l1", Name: "Tenants", Databases: []ListedDatabase{{Connection: "url"}, {Connection: "file"}, {Connection: "url", Database: "tenant_2"}, {Connection: "deleted"}}},
		{ID: "l2", Name: "Regions", Databases: []ListedDatabase{{Connection: "fields"}}},
	}
	cfg.SnippetsOff = []string{"upd"}
	cfg.Snippets = []Snippet{
		{ID: "s1", Letters: "big", Name: "Big orders", Engines: []string{"postgresql"}, SQL: "SELECT * FROM orders WHERE total > ${1000}"},
		{ID: "s2", Letters: "late", SQL: "SELECT ${}"},
	}
	cfg.SavedQueries = []SavedQuery{
		{ID: "q1", Name: "Recent signups", Connection: "fields", SQL: "SELECT * FROM signups"},
		{ID: "q2", Name: "Tagged notes", Connection: "file", SQL: "SELECT * FROM notes"},
		{ID: "q3", Name: "The time", SQL: "SELECT CURRENT_TIMESTAMP"},
	}
	return cfg
}

func TestExport(t *testing.T) {
	cfg := exported(t)
	all := []string{"fields", "url", "file"}
	tests := map[string]struct {
		choice  Export
		want    []string
		wantNot []string
		wantErr string
	}{
		"connections without secrets": {
			choice:  Export{Connections: all},
			want:    []string{`"name": "fields"`, `"username": "reader"`, `"host": "bastion"`, `"url": "postgres://admin@db.example.com/prod?sslmode=require"`, `"file": "/data/notes.db"`, `"readOnly": true`, `"mcp": "readOnly"`, `"color": "#d92d20"`, `"confirmWrites": true`},
			wantNot: []string{"hunter", "password", `"license"`, "poolSize", "mcpListenAddr", "charts", "dashboards", "board", "savedQueries", "snippets", "databaseLists", "Big orders"},
		},
		"the charts and dashboards of the connections carried": {
			choice:  Export{Connections: []string{"file", "url"}, Charts: true},
			want:    []string{`"title": "Notes by tag"`, `"connection": "file"`, `"type": "pie"`, `"title": "Tag board"`, `"refresh": "5m"`, `"chart": "c2"`},
			wantNot: []string{"Signups", "created", "Growth board", `"chart": "c1"`},
		},
		"the saved queries of the connections carried, and every connection's": {
			choice:  Export{Connections: []string{"file"}, SavedQueries: true},
			want:    []string{`"savedQueries"`, `"name": "Tagged notes"`, `"name": "The time"`},
			wantNot: []string{"Recent signups", "charts"},
		},
		"the lists of databases, each with those of the connections carried alone": {
			choice:  Export{Connections: []string{"url"}, DatabaseLists: true},
			want:    []string{`"databaseLists"`, `"name": "Tenants"`, `"connection": "url"`, `"database": "tenant_2"`},
			wantNot: []string{"Regions", `"connection": "file"`, "deleted", "savedQueries"},
		},
		"the snippets, and not which built-in ones are off": {
			choice:  Export{Snippets: true},
			want:    []string{`"snippets"`, `"letters": "big"`, `"postgresql"`, `"sql": "SELECT ${}"`},
			wantNot: []string{"connections", "snippetsOff", "upd"},
		},
		"charts with no connection carried": {
			choice:  Export{Charts: true, Settings: true},
			wantNot: []string{"charts", "Signups", "dashboards", "board"},
		},
		"connections with secrets": {
			choice:  Export{Connections: all, Secrets: true},
			want:    []string{`"password": "hunter2"`, `"url": "postgres://admin:hunter3@db.example.com/prod?sslmode=require&password=hunter4"`},
			wantNot: []string{`"license"`, "poolSize"},
		},
		"some connections": {
			choice:  Export{Connections: []string{"file", "file"}},
			want:    []string{`"name": "file"`},
			wantNot: []string{`"name": "fields"`, `"name": "url"`},
		},
		"the license key alone": {
			choice:  Export{LicenseKey: true},
			want:    []string{`"key": "DBSELECT-1.payload.signature"`},
			wantNot: []string{"connections", "poolSize", "noncommercial", "trialStart"},
		},
		"settings name every setting": {
			choice:  Export{Settings: true},
			want:    []string{`"poolSize": 9`, `"mcpEnabled": true`, `"mcpListenAddr": "localhost:7432"`, `"queryTimeout": "2m"`, `"completeSnippets": true`, `"confirmNoWhere": true`, `"snippetsOff"`, `"upd"`},
			wantNot: []string{`"license"`, "connections", "mcpToken", "mcp-token", `"snippets"`, "Big orders"},
		},
		"a connection that is not saved": {
			choice:  Export{Connections: []string{"gone"}},
			wantErr: `no saved connection named "gone"`,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			data, err := cfg.Export(t.Context(), tt.choice, keyring(t))
			if tt.wantErr != "" {
				if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range tt.want {
				if !strings.Contains(string(data), want) {
					t.Errorf("export lacks %s:\n%s", want, data)
				}
			}
			for _, not := range tt.wantNot {
				if strings.Contains(string(data), not) {
					t.Errorf("export holds %s:\n%s", not, data)
				}
			}
			if _, err := ParseImport(data, ""); err != nil {
				t.Errorf("the export does not import: %v", err)
			}
		})
	}
}

// The folder is this machine's own path, so no export carries it and no import sets it. A connection's kind is a word,
// and goes with the connection.
func TestSavedFolderStays(t *testing.T) {
	cfg := exported(t)
	cfg.SavedFolder = filepath.Join(t.TempDir(), "work")
	cfg.Connections[0].Kind = "billing"
	data, err := cfg.Export(t.Context(), Export{Connections: []string{"fields"}, Settings: true}, keyring(t))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "savedFolder") || !strings.Contains(string(data), `"kind": "billing"`) {
		t.Errorf("exported\n%s", data)
	}
	imported, err := ParseImport([]byte(`{"savedFolder": "/theirs", "poolSize": 4}`), "")
	if err != nil {
		t.Fatal(err)
	}
	if err := imported.ApplySettings(&cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.SavedFolder == "/theirs" || cfg.PoolSize != 4 {
		t.Errorf("the import set the folder %q and the pool size %d", cfg.SavedFolder, cfg.PoolSize)
	}
}

func TestKind(t *testing.T) {
	for kind, want := range map[string]bool{
		"billing":               true,
		"web shop_2":            true,
		"Köln-Süd":              true,
		"db.example.com":        false,
		"me@db":                 false,
		"localhost:5432":        false,
		"a/b":                   false,
		" padded":               false,
		"two\nlines":            false,
		strings.Repeat("a", 41): false,
	} {
		if got := ValidKind(kind); got != want {
			t.Errorf("ValidKind(%q) = %v", kind, got)
		}
	}
	cfg := exported(t)
	cfg.Connections[0].Kind = "db.example.com"
	if err := cfg.validate(); err == nil || !strings.Contains(err.Error(), "kind") {
		t.Errorf("a config with a host for a kind: %v", err)
	}
	cfg.Connections[0].Kind, cfg.SavedFolder = "", "work"
	if err := cfg.validate(); err == nil || !strings.HasPrefix(err.Error(), "savedFolder ") {
		t.Errorf("a config with half a path: %v", err)
	}
}

func TestImport(t *testing.T) {
	source := exported(t)
	t.Run("a whole export lands on another config", func(t *testing.T) {
		data, err := source.Export(t.Context(), Export{Connections: []string{"fields", "url", "file"}, Secrets: true, LicenseKey: true, Settings: true}, keyring(t))
		if err != nil {
			t.Fatal(err)
		}
		imported, err := ParseImport(data, "")
		if err != nil {
			t.Fatal(err)
		}
		if len(imported.Connections) != 3 || imported.Connections[0].Password != "hunter2" || imported.LicenseKey != source.License.Key || !imported.HasSettings() {
			t.Fatalf("imported = %+v", imported)
		}
		if marked, plain := imported.Connections[0], imported.Connections[2]; marked.Color != "#d92d20" || !marked.ConfirmWrites || plain.Color != "" || plain.ConfirmWrites {
			t.Errorf("the color and the confirm before writes: %+v, %+v", marked, plain)
		}
		target := Default()
		target.MaxQueryRows = 5
		target.Connections = []Connection{{Name: "kept", Engine: "sqlite", File: "/kept.db"}}
		target.License = License{Key: "kept"}
		if err := imported.ApplySettings(&target); err != nil {
			t.Fatal(err)
		}
		if target.PoolSize != 9 || target.MaxQueryRows != Default().MaxQueryRows {
			t.Errorf("settings = %+v", target)
		}
		if len(target.Connections) != 1 || target.License.Key != "kept" {
			t.Errorf("settings changed the connections or the license key: %+v", target)
		}
	})
	t.Run("charts land where their connection is saved", func(t *testing.T) {
		data, err := source.Export(t.Context(), Export{Connections: []string{"fields", "file"}, Charts: true}, keyring(t))
		if err != nil {
			t.Fatal(err)
		}
		imported, err := ParseImport(data, "")
		if err != nil {
			t.Fatal(err)
		}
		if len(imported.Charts) != 2 || len(imported.Dashboards) != 2 || imported.HasSettings() {
			t.Fatalf("imported = %+v", imported)
		}
		target := Default()
		target.Connections = []Connection{{Name: "file", Engine: "sqlite", File: "/mine.db"}}
		target.Charts = []Chart{
			{ID: "c2", Title: "An older chart of the same id", Connection: "file", SQL: "SELECT 1", Type: ChartBar, X: "a", Y: []string{"b"}},
			{ID: "mine", Title: "Mine", Connection: "file", SQL: "SELECT 1", Type: ChartBar, X: "a", Y: []string{"b"}},
		}
		target.Dashboards = []Dashboard{
			{ID: "d2", Title: "An older dashboard of the same id", Connection: "file", Tiles: []Tile{{Chart: "mine"}}},
			{ID: "kept", Title: "Kept", Connection: "file", Tiles: []Tile{{Chart: "c2"}}},
		}
		imported.AddCharts(&target)
		if len(target.Charts) != 2 || target.Charts[0].Title != "Notes by tag" || target.Charts[1].ID != "mine" {
			t.Errorf("charts = %+v", target.Charts)
		}
		if len(target.Dashboards) != 2 || target.Dashboards[0].Title != "Tag board" || target.Dashboards[0].Tiles[0].Chart != "c2" || target.Dashboards[1].ID != "kept" {
			t.Errorf("dashboards = %+v", target.Dashboards)
		}
		if err := target.validate(); err != nil {
			t.Errorf("the config after the import: %v", err)
		}
	})
	t.Run("a dashboard's tile of a chart not then saved is dropped", func(t *testing.T) {
		imported, err := ParseImport([]byte(`{
			"connections": [{"name": "a", "engine": "sqlite", "file": "/a.db"}],
			"charts": [
				{"id": "c1", "title": "Scores", "connection": "a", "sql": "SELECT 1", "type": "bar", "x": "a", "y": ["b"]},
				{"id": "c4", "title": "Of b", "connection": "b", "sql": "SELECT 1", "type": "bar", "x": "a", "y": ["b"]}
			],
			"dashboards": [
				{"id": "d1", "title": "Board", "connection": "a", "tiles": [
					{"chart": "c1", "size": "wide"}, {"chart": "gone"}, {"chart": "theirs"}, {"chart": "c4"}, {"chart": "mine", "size": "large"}
				]},
				{"id": "d2", "title": "Elsewhere", "connection": "c", "tiles": []}
			]
		}`), "")
		if err != nil {
			t.Fatal(err)
		}
		target := Default()
		target.Connections = []Connection{{Name: "a", Engine: "sqlite", File: "/mine.db"}, {Name: "b", Engine: "sqlite", File: "/b.db"}}
		target.Charts = []Chart{
			{ID: "mine", Title: "Mine", Connection: "a", SQL: "SELECT 1", Type: ChartBar, X: "a", Y: []string{"b"}},
			{ID: "theirs", Title: "Theirs", Connection: "b", SQL: "SELECT 1", Type: ChartBar, X: "a", Y: []string{"b"}},
		}
		imported.AddCharts(&target)
		if len(target.Dashboards) != 1 {
			t.Fatalf("dashboards = %+v", target.Dashboards)
		}
		if got := target.Dashboards[0].Tiles; !slices.Equal(got, []Tile{{Chart: "c1", Size: TileWide}, {Chart: "mine", Size: TileLarge}}) {
			t.Errorf("tiles = %+v", got)
		}
		if err := target.validate(); err != nil {
			t.Errorf("the config after the import: %v", err)
		}
	})
	t.Run("saved queries land where their connection is saved", func(t *testing.T) {
		data, err := source.Export(t.Context(), Export{Connections: []string{"fields", "file"}, SavedQueries: true}, keyring(t))
		if err != nil {
			t.Fatal(err)
		}
		imported, err := ParseImport(data, "")
		if err != nil {
			t.Fatal(err)
		}
		if len(imported.SavedQueries) != 3 || imported.HasSettings() {
			t.Fatalf("imported = %+v", imported)
		}
		target := Default()
		target.Connections = []Connection{{Name: "file", Engine: "sqlite", File: "/mine.db"}}
		target.SavedQueries = []SavedQuery{
			{ID: "q2", Name: "An older query of the same id", Connection: "file", SQL: "SELECT 1"},
			{ID: "mine", Name: "Mine", SQL: "SELECT 2"},
		}
		imported.AddSavedQueries(&target)
		var got []string
		for _, q := range target.SavedQueries {
			got = append(got, q.ID+"/"+q.Name)
		}
		if strings.Join(got, " ") != "q2/Tagged notes mine/Mine q3/The time" {
			t.Errorf("saved queries = %v", got)
		}
		if err := target.validate(); err != nil {
			t.Errorf("the config after the import: %v", err)
		}
	})
	t.Run("a snippet takes the place of those with its id or its letters", func(t *testing.T) {
		data, err := source.Export(t.Context(), Export{Snippets: true}, keyring(t))
		if err != nil {
			t.Fatal(err)
		}
		imported, err := ParseImport(data, "")
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(imported.Snippets, source.Snippets) || imported.HasSettings() {
			t.Fatalf("imported = %+v", imported)
		}
		tests := map[string]struct {
			saved []Snippet
			want  string
		}{
			"none saved": {
				want: "s1/big s2/late",
			},
			"one of the same id": {
				saved: []Snippet{{ID: "mine", Letters: "mine", SQL: "SELECT 1"}, {ID: "s2", Letters: "old", SQL: "SELECT 1"}},
				want:  "mine/mine s2/late s1/big",
			},
			"one of the same letters, in another case": {
				saved: []Snippet{{ID: "a", Letters: "BIG", SQL: "SELECT 1"}, {ID: "mine", Letters: "mine", SQL: "SELECT 1"}},
				want:  "s1/big mine/mine s2/late",
			},
			"one of its letters and another of its id": {
				saved: []Snippet{{ID: "mine", Letters: "mine", SQL: "SELECT 1"}, {ID: "a", Letters: "Big", SQL: "SELECT 1"}, {ID: "b", Letters: "between", SQL: "SELECT 1"}, {ID: "s1", Letters: "old", SQL: "SELECT 1"}},
				want:  "mine/mine s1/big b/between s2/late",
			},
		}
		for name, tt := range tests {
			t.Run(name, func(t *testing.T) {
				target := Default()
				target.Snippets = slices.Clone(tt.saved)
				for range 2 {
					imported.AddSnippets(&target)
				}
				var got []string
				for _, s := range target.Snippets {
					got = append(got, s.ID+"/"+s.Letters)
				}
				if strings.Join(got, " ") != tt.want {
					t.Errorf("snippets = %v, want %s", got, tt.want)
				}
				if err := target.validate(); err != nil {
					t.Errorf("the config after the import: %v", err)
				}
				if !reflect.DeepEqual(imported.Snippets, source.Snippets) {
					t.Errorf("the import changed what it read: %+v", imported.Snippets)
				}
			})
		}
	})
	t.Run("the built-in snippets turned off are the file's, and the held list is left alone", func(t *testing.T) {
		imported, err := ParseImport([]byte(`{"snippetsOff":["cte"],"completeStar":false}`), "")
		if err != nil {
			t.Fatal(err)
		}
		held := Default()
		held.SnippetsOff = []string{"sel", "upd"}
		cfg := held
		if err := imported.ApplySettings(&cfg); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(cfg.SnippetsOff, []string{"cte"}) || cfg.CompleteStar || !cfg.CompleteJoins {
			t.Errorf("cfg = %+v", cfg)
		}
		if !slices.Equal(held.SnippetsOff, []string{"sel", "upd"}) {
			t.Errorf("the held list became %v", held.SnippetsOff)
		}
	})
	t.Run("a machine's MCP token is not taken", func(t *testing.T) {
		imported, err := ParseImport([]byte(`{"mcpToken":"mcp-token-mcp-token-mcp-token-mcp-token","poolSize":3}`), "")
		if err != nil {
			t.Fatal(err)
		}
		cfg := Default()
		cfg.MCPToken = "kept-kept-kept-kept-kept-kept-kept-kept"
		if err := imported.ApplySettings(&cfg); err != nil {
			t.Fatal(err)
		}
		if cfg.MCPToken != "kept-kept-kept-kept-kept-kept-kept-kept" || cfg.PoolSize != 3 {
			t.Errorf("cfg = %+v", cfg)
		}
	})
	t.Run("a setting that runs a program or lets an AI client in is not among the settings", func(t *testing.T) {
		for name, keys := range map[string]string{
			"as written":      `"toolPaths":{"pg_dump":"/tmp/x"},"mcpEnabled":true,"mcpListenAddr":"127.0.0.1:9","mcpAuth":false,"mcpDumpFolder":"/tmp/y","confirmNoWhere":false`,
			"in another case": `"TOOLPATHS":{"pg_dump":"/tmp/x"},"McpEnabled":true,"MCPLISTENADDR":"127.0.0.1:9","mcpauth":false,"mcpdumpfolder":"/tmp/y","CONFIRMNOWHERE":false`,
		} {
			imported, err := ParseImport([]byte(`{"poolSize":3,"MCPTOKEN":"mcp-token-mcp-token-mcp-token-mcp-token","SavedFolder":"/theirs",`+keys+`}`), "")
			if err != nil {
				t.Fatal(err)
			}
			cfg := Default()
			if err := imported.ApplySettings(&cfg); err != nil {
				t.Fatal(err)
			}
			want := Default()
			want.PoolSize = 3
			if !reflect.DeepEqual(cfg, want) {
				t.Errorf("%s: the settings alone set %+v", name, cfg)
			}
			if err := imported.ApplyGuarded(&cfg); err != nil {
				t.Fatal(err)
			}
			want.ToolPaths = map[string]string{"pg_dump": "/tmp/x"}
			want.MCPEnabled, want.MCPListenAddr, want.MCPAuth, want.MCPDumpFolder, want.ConfirmNoWhere = true, "127.0.0.1:9", false, "/tmp/y", false
			if !reflect.DeepEqual(cfg, want) {
				t.Errorf("%s: with the guarded ones, %+v", name, cfg)
			}
		}
	})
	t.Run("connections alone carry no settings", func(t *testing.T) {
		imported, err := ParseImport([]byte(`{"connections":[{"name":"a","host":"h","database":"d","username":"u"}]}`), "")
		if err != nil {
			t.Fatal(err)
		}
		if imported.HasSettings() || imported.Connections[0].Port != 5432 {
			t.Errorf("imported = %+v", imported)
		}
	})
	refused := map[string]struct {
		json    string
		wantErr string
	}{
		"not JSON":               {json: `connections:`, wantErr: "invalid character"},
		"not an object":          {json: `[]`, wantErr: "cannot unmarshal"},
		"an unknown key":         {json: `{"listenAddress":"x"}`, wantErr: "unknown field"},
		"a connection's rules":   {json: `{"connections":[{"name":"a","host":"h","database":"d"}]}`, wantErr: "username is required"},
		"a setting's type":       {json: `{"poolSize":"many"}`, wantErr: "poolSize"},
		"two of the same name":   {json: `{"connections":[{"name":"a","url":"postgres://x/y"},{"name":"a","url":"postgres://x/z"}]}`, wantErr: "already used"},
		"a duration that is not": {json: `{"queryTimeout":"soon"}`, wantErr: `"soon" is not a valid duration`},
	}
	for name, tt := range refused {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseImport([]byte(tt.json), ""); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("err = %v, want ErrInvalid containing %q", err, tt.wantErr)
			}
		})
	}
}

func TestValidColor(t *testing.T) {
	tests := map[string]struct {
		color string
		want  bool
	}{
		"lower case":       {"#d92d20", true},
		"upper case":       {"#D92D20", true},
		"black":            {"#000000", true},
		"none":             {"", false},
		"no hash":          {"d92d20", false},
		"three digits":     {"#d92", false},
		"with an alpha":    {"#d92d20ff", false},
		"another digit":    {"#d92d2g", false},
		"a name":           {"crimson", false},
		"a function":       {"rgb(1,2,3)", false},
		"a wider digit":    {"#d92d2０", false},
		"space around one": {" #d92d20", false},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if got := ValidColor(tc.color); got != tc.want {
				t.Errorf("ValidColor(%q) = %v, want %v", tc.color, got, tc.want)
			}
		})
	}
}
