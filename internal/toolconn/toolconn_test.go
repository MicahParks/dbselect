package toolconn

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/config"
)

// secretText is the password every fixture holds where a tool would: no test's output repeats it.
const secretText = "inline-hunter2"

func fixture(t *testing.T, path ...string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(append([]string{"testdata"}, path...)...))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// line is a connection as the tables below state it.
func line(c Connection) string {
	if c.Problem != "" {
		return "blocked: " + c.Problem
	}
	e := c.Entry
	out := e.Engine
	switch {
	case e.URL != "":
		out = e.URL
	case e.File != "":
		out += " " + e.File
	case e.Oracle != nil:
		out += fmt.Sprintf(" %s@%s in %s", e.Username, e.Oracle.TNSAlias, e.Oracle.TNSAdmin)
	default:
		out += fmt.Sprintf(" %s@%s:%d/%s", e.Username, e.Host, e.Port, e.Database)
	}
	for _, word := range []string{e.TLSMode, e.Protocol} {
		if word != "" {
			out += " " + word
		}
	}
	if e.Kerberos != nil {
		out += " kerberos"
	}
	if e.ReadOnly {
		out += " read-only"
	}
	if e.ConfirmWrites {
		out += " confirm"
	}
	if s := e.SSH; s != nil {
		out += fmt.Sprintf(" ssh=%s@%s:%d", s.User, s.Host, s.Port)
		if len(s.Jump) > 0 {
			out += " jump=" + strings.Join(s.Jump, ",")
		}
		if s.KeyFile != nil {
			out += " key=" + s.KeyFile.Path
		}
		if s.Password != nil {
			out += " by password"
		}
	}
	if len(c.LeftOut) > 0 {
		out += " left out: " + strings.Join(c.LeftOut, ",")
	}
	if len(c.Notes) > 0 {
		out += fmt.Sprintf(" notes=%d", len(c.Notes))
	}
	return out
}

func check(t *testing.T, got Result, want map[string]string) {
	t.Helper()
	seen := map[string]bool{}
	ids := map[string]bool{}
	for _, c := range got.Connections {
		seen[c.Entry.Name] = true
		if ids[c.ID] || c.ID == "" {
			t.Errorf("%s: its ID %q is another's", c.Entry.Name, c.ID)
		}
		ids[c.ID] = true
		wanted, ok := want[c.Entry.Name]
		if !ok {
			t.Errorf("%s was not expected: %s", c.Entry.Name, line(c))
		} else if text := line(c); text != wanted {
			t.Errorf("%s\n got %s\nwant %s", c.Entry.Name, text, wanted)
		}
	}
	for name := range want {
		if !seen[name] {
			t.Errorf("%s is missing", name)
		}
	}
}

func named(t *testing.T, r Result, name string) Connection {
	t.Helper()
	i := slices.IndexFunc(r.Connections, func(c Connection) bool { return c.Entry.Name == name })
	if i < 0 {
		t.Fatalf("%s is missing", name)
	}
	return r.Connections[i]
}

const (
	entraWant  = "blocked: It signs in with Microsoft Entra, which dbSelect does not do."
	socketWant = "blocked: It reaches its server by a Unix socket, which dbSelect does not."
)

func unsupported(database string) string {
	return "blocked: dbSelect does not connect to " + database + ", so this one stays behind."
}

func TestRead(t *testing.T) {
	dataGrip := Files{
		Main:    fixture(t, "datagrip", "dataSources.xml"),
		Local:   fixture(t, "datagrip", "dataSources.local.xml"),
		SSH:     [][]byte{fixture(t, "datagrip", "sshConfigs.xml")},
		Project: "/home/ada/reports",
	}
	tablePlus := map[string]string{
		"app":       "postgresql reader@pg.example.com:5432/app verify-full confirm ssh=ops@bastion.example.com:22 key=/Users/ada/.ssh/id_ed25519",
		"app-off":   "postgresql reader@127.0.0.1:5432/postgres disable notes=1",
		"shop":      "mysql reader@my.example.com:3306/shop verify-identity ssh=ops@bastion.example.com:0 left out: ServerPrivateKeyName notes=2",
		"maria":     "mariadb reader@maria.example.com:3306/ required",
		"orders":    "sqlserver sa@sql.example.com:1433/orders notes=1",
		"notes":     "sqlite /Users/ada/notes.db",
		"cache":     "redis @cache.example.com:6379/2 require",
		"socket":    socketWant,
		"lakehouse": unsupported("Snowflake"),
		"odd":       "postgresql reader@pg.example.com:5432/app verify-full notes=1",
	}
	tests := map[string]struct {
		files Files
		tool  string
		want  map[string]string
	}{
		"Azure Data Studio": {
			files: Files{Main: fixture(t, "azuredatastudio", "settings.json")},
			tool:  config.ImportAzureDataStudio,
			want: map[string]string{
				"orders":                 "sqlserver reader@sql.example.com:14330/orders mandatory left out: applicationIntent,connectRetryCount",
				"self-signed":            "sqlserver sa@10.0.0.5:1433/ mandatory-unverified",
				"plain":                  "sqlserver sa@localhost:1433/ optional",
				"strict":                 "sqlserver sa@sql.example.com:1433/ strict",
				"windows":                "sqlserver @sql.example.com:1433/ mandatory kerberos notes=1",
				"entra":                  entraWant,
				"instance":               "blocked: It names the instance REPORTS and no port. Add it by hand with the instance's port.",
				"localdb":                "blocked: It reaches SQL Server by a named pipe or LocalDB, which dbSelect does not: it connects over TCP.",
				"pg":                     "postgresql reader@pg.example.com:5433/app verify-ca left out: sslrootcert",
				"pg-root":                "postgresql reader@pg.example.com:5432/postgres verify-ca left out: sslrootcert notes=1",
				"my":                     "mysql reader@my.example.com:3306/app required",
				"kusto.example.com logs": unsupported("KUSTO"),
			},
		},
		"DBeaver": {
			files: Files{Main: fixture(t, "dbeaver", "data-sources.json")},
			tool:  config.ImportDBeaver,
			want: map[string]string{
				"app":           "postgresql @pg.example.com:5432/app verify-ca confirm ssh=ops@bastion.example.com:22 jump=hop@jump.example.com:2222 key=/home/ada/.ssh/id_ed25519 left out: events,ssl.ca.cert",
				"timescale":     "postgresql reader@pg.example.com:5432/metrics verify-full",
				"cockroach":     "cockroachdb reader@crdb.example.com:26257/bank",
				"warehouse":     unsupported("Greenplum"),
				"by-profile":    "postgresql reader@pg.example.com:5432/app ssh=ops@office.example.com:22 by password",
				"shop":          "mysql reader@my.example.com:3306/shop required read-only left out: useCompression",
				"shop-verified": "mysql reader@my.example.com:3306/shop verify-identity notes=1",
				"maria":         "mariadb reader@maria.example.com:3306/shop",
				"notes":         "sqlite /home/ada/notes.db",
				"sample":        "blocked: Its file is named by a variable of the tool's. Add it by hand with the file's whole path.",
				"orders":        "sqlserver sa@sql.example.com:1433/orders mandatory-unverified",
				"windows":       "sqlserver @sql.example.com:1433/orders kerberos notes=1",
				"entra":         entraWant,
				"billing":       "oracle reader@ora.example.com:1521/BILLING",
				"billing-sid":   "oracle reader@ora.example.com:1521/ORCL notes=1",
				"billing-tns":   "oracle reader@BILLING_HIGH in /opt/oracle/network/admin",
				"events":        "clickhouse reader@ch.example.com:8443/events verify http",
				"lake":          "trino reader@trino.example.com:8443/hive verify",
				"ledger":        "firebird sysdba@fb.example.com:3050//data/ledger.fdb",
				"search":        "elasticsearch elastic@es.example.com:9200/ verify",
				"logs":          "opensearch reader@os.example.com:9200/ verify",
				"documents":     "mongodb+srv://reader@cluster.example.com/app?retryWrites=true",
				"cache":         "redis @cache.example.com:6380/2",
				"lakehouse":     unsupported("Snowflake"),
			},
		},
		"DataGrip": {
			files: dataGrip,
			tool:  config.ImportDataGrip,
			want: map[string]string{
				"app":            "postgresql reader@pg.example.com:5432/app require ssh=ops@bastion.example.com:22 key=~/.ssh/id_ed25519 left out: ca-cert,prepareThreshold",
				"inline":         "postgresql reader@pg.example.com:5432/app verify-full",
				"cockroach":      "cockroachdb reader@crdb.example.com:26257/bank require",
				"greenplum":      unsupported("Greenplum"),
				"shop":           "mysql reader@my.example.com:3306/shop verify-identity ssh=ops@old.example.com:2222 by password notes=1",
				"cluster":        "blocked: It balances over several servers, or tries each in turn. dbSelect connects to one: add it by hand.",
				"maria":          "blocked: It goes through an SSH tunnel that DataGrip keeps in another file, sshConfigs.xml, which was not read.",
				"notes":          "sqlite /home/ada/reports/notes.db",
				"home-notes":     "sqlite ~/notes.db",
				"memory":         "blocked: Its database is in memory, not a file.",
				"orders":         "sqlserver reader@sql.example.com:1433/orders mandatory left out: applicationIntent",
				"orders-plain":   "sqlserver reader@sql.example.com:1444/orders optional notes=1",
				"orders-jtds":    `sqlserver CORP\reader@sql.example.com:1433/orders left out: useNTLMv2`,
				"orders-windows": "sqlserver @sql.example.com:1433/ mandatory kerberos notes=1",
				"billing":        "oracle reader@ora.example.com:1521/BILLING",
				"billing-sid":    "oracle reader@ora.example.com:1521/ORCL notes=1",
				"billing-tls":    "oracle reader@ora.example.com:2484/billing verify",
				"events":         "clickhouse reader@ch.example.com:8443/events verify http",
				"lake":           "trino reader@trino.example.com:8443/hive verify-ca",
				"documents":      "mongodb @doc.example.com:27017/app",
				"replicas":       "mongodb://reader@a.example.com:27017,b.example.com:27017/app?replicaSet=rs0",
				"cache":          "redis @cache.example.com:6379/2",
				"lakehouse":      unsupported("Snowflake"),
				"empty":          "blocked: It has no connection URL.",
			},
		},
		"TablePlus": {
			files: Files{Main: fixture(t, "tableplus", "Connections.plist"), Groups: fixture(t, "tableplus", "ConnectionGroups.plist")},
			tool:  config.ImportTablePlus,
			want:  tablePlus,
		},
		"TablePlus, binary": {
			files: Files{Main: fixture(t, "tableplus", "Connections.binary.plist")},
			tool:  config.ImportTablePlus,
			want:  tablePlus,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := Read(tt.files)
			if err != nil {
				t.Fatal(err)
			}
			if got.Tool != tt.tool {
				t.Errorf("the tool is %q, want %q", got.Tool, tt.tool)
			}
			check(t, got, tt.want)
			for _, c := range got.Connections {
				if strings.Contains(fmt.Sprintf("%+v %+v", c, c.Entry.SSH), secretText) {
					t.Errorf("%s carries a password nobody asked for", c.Entry.Name)
				}
				if c.Problem == "" && c.Entry.File == "" && c.Entry.Kerberos == nil && c.Entry.ImportedFrom != tt.tool {
					t.Errorf("%s does not ask for its password", c.Entry.Name)
				}
			}
		})
	}
}

// The files DBeaver 26.3.1 and Azure Data Studio 1.52.0 themselves wrote of connections made in their forms, and a few
// by DBeaver's command line.
func TestReadWhatTheToolsWrote(t *testing.T) {
	tests := map[string]struct {
		files Files
		want  map[string]string
		// passwords are a connection's own and its tunnel's.
		passwords map[string][2]string
	}{
		"Azure Data Studio": {
			files: Files{Main: fixture(t, "azuredatastudio", "written", "settings.json")},
			want: map[string]string{
				`Shöp "one" / prod`:           "sqlserver dbselect@sqlserver-2022:1433/ mandatory-unverified",
				"tcp:sqlserver-2019 dbselect": "sqlserver dbselect@sqlserver-2019:1433/dbselect optional",
			},
		},
		"DBeaver": {
			files: Files{Main: fixture(t, "dbeaver", "written", "data-sources.json"), Credentials: fixture(t, "dbeaver", "written", "credentials-config.json"), Passwords: true},
			want: map[string]string{
				"PostgreSQL@db.example.com":   "postgresql anna@db.example.com:5433/größe shop verify-ca ssh=ops@bastion.example.com:2222 by password left out: ssl.ca.cert",
				"PostgreSQL@role.example.com": "postgresql postgres@role.example.com:5432/postgres notes=1",
				"MySQL@mysql.internal":        "mysql app@mysql.internal:3307/ verify-identity ssh=ops@10.1.2.3:22 jump=jumper@jump.example.com:2200 key=/home/anna/.ssh/id ed25519 notes=2",
				"Maria":                       "mariadb root@::1:3306/shop required",
				"By URL":                      "postgresql anna@pg.example.com:6432/app require",
				`Büro "1" <live> / é`:         `sqlserver CORP\anna@mssql.corp.example:1433/Bestell DB read-only confirm notes=1`,
				"Azure SQL Server@.database.windows.netsql2.corp.example": "sqlserver @.database.windows.netsql2.corp.example:1433/master mandatory left out: ssl.keystore,sslKeyStoreHostname",
				"Oracle SID":              "oracle scott@ora.example.com:1521/ORCL left out: oracle.net.encryption_client",
				"Oracle@ora2.example.com": "oracle sys@ora2.example.com:1521/ORCL notes=2",
				"Oracle@ora3.example.com": "oracle system@ora3.example.com:1521/ORCL",
			},
			passwords: map[string][2]string{
				"PostgreSQL@db.example.com": {`p;ä'"\ w0rd%`, "t;unnel ö"},
				"MySQL@mysql.internal":      {"m€ pw", "phräse;1"},
				`Büro "1" <live> / é`:       {"pw{1};=x", ""},
				"Oracle SID":                {"tïger", ""},
				"Oracle@ora2.example.com":   {"topsecret", ""},
			},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := Read(tt.files)
			if err != nil {
				t.Fatal(err)
			}
			check(t, got, tt.want)
			for _, c := range got.Connections {
				have := [2]string{c.Entry.Password}
				if s := c.Entry.SSH; s != nil && s.KeyFile != nil {
					have[1] = s.KeyFile.Passphrase
				} else if s != nil && s.Password != nil {
					have[1] = s.Password.Password
				}
				if have != tt.passwords[c.Entry.Name] {
					t.Errorf("%s: its passwords are %q, want %q", c.Entry.Name, have, tt.passwords[c.Entry.Name])
				}
			}
		})
	}
}

func TestFolders(t *testing.T) {
	tests := map[string]struct {
		files      Files
		name, want string
	}{
		"Azure Data Studio": {files: Files{Main: fixture(t, "azuredatastudio", "settings.json")}, name: "orders", want: "Servers/Reports"},
		"DBeaver":           {files: Files{Main: fixture(t, "dbeaver", "data-sources.json")}, name: "app", want: "Work/Live"},
		"DataGrip":          {files: Files{Main: fixture(t, "datagrip", "dataSources.xml")}, name: "app", want: "Work/Live"},
		"TablePlus": {
			files: Files{Main: fixture(t, "tableplus", "Connections.plist"), Groups: fixture(t, "tableplus", "ConnectionGroups.plist")},
			name:  "app", want: "Work/Live",
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := Read(tt.files)
			if err != nil {
				t.Fatal(err)
			}
			if folder := named(t, got, tt.name).Folder; folder != tt.want {
				t.Errorf("folder %q, want %q", folder, tt.want)
			}
		})
	}
}

// TestInlinePasswords reads the passwords the files themselves hold, once asked for.
func TestInlinePasswords(t *testing.T) {
	tests := map[string]struct {
		files Files
		want  []string
	}{
		"Azure Data Studio": {files: Files{Main: fixture(t, "azuredatastudio", "settings.json")}, want: []string{"self-signed"}},
		"DBeaver":           {files: Files{Main: fixture(t, "dbeaver", "data-sources.json")}, want: []string{"documents", "timescale"}},
		"DataGrip":          {files: Files{Main: fixture(t, "datagrip", "dataSources.xml"), Local: fixture(t, "datagrip", "dataSources.local.xml"), SSH: [][]byte{fixture(t, "datagrip", "sshConfigs.xml")}}, want: []string{"app", "billing-sid", "inline", "replicas"}},
		"TablePlus":         {files: Files{Main: fixture(t, "tableplus", "Connections.plist")}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			tt.files.Passwords = true
			got, err := Read(tt.files)
			if err != nil {
				t.Fatal(err)
			}
			var with []string
			for _, c := range got.Connections {
				if !c.HasPassword() {
					continue
				}
				with = append(with, c.Entry.Name)
				if !strings.Contains(c.Entry.Password+c.Entry.URL, secretText) {
					t.Errorf("%s has another password than the file's", c.Entry.Name)
				}
				if c.Entry.ImportedFrom != "" {
					t.Errorf("%s asks for a password it has", c.Entry.Name)
				}
				if bare := c.Bare(); strings.Contains(bare.Password+bare.URL, secretText) {
					t.Errorf("%s: Bare keeps its password", c.Entry.Name)
				}
			}
			slices.Sort(with)
			if !slices.Equal(with, tt.want) {
				t.Errorf("passwords with %v, want %v", with, tt.want)
			}
		})
	}
}

func TestHostile(t *testing.T) {
	deep := strings.Repeat("<a>", 200) + strings.Repeat("</a>", 200)
	source := func(url string) string {
		return `<project><component name="DataSourceManagerImpl"><data-source name="x" uuid="1"><jdbc-url>` + url + `</jdbc-url><user-name>u</user-name></data-source></component></project>`
	}
	plist := string(fixture(t, "tableplus", "Connections.binary.plist"))
	// An array that holds itself, and one whose table of objects is said to be longer than the file.
	loop := "bplist00\xa1\x00\x08" + strings.Repeat("\x00", 6) + "\x01\x01" + "\x00\x00\x00\x00\x00\x00\x00\x01" + "\x00\x00\x00\x00\x00\x00\x00\x00" + "\x00\x00\x00\x00\x00\x00\x00\x0a"
	long := "bplist00\xa1\x00\x08" + strings.Repeat("\x00", 6) + "\x08\x01" + "\x7f\xff\xff\xff\xff\xff\xff\xff" + "\x00\x00\x00\x00\x00\x00\x00\x00" + "\x00\x00\x00\x00\x00\x00\x00\x0a"
	refused := map[string]string{
		"empty":              "",
		"text":               "hello",
		"another JSON":       `{"connections":[],"version":1}`,
		"a list":             `[1,2]`,
		"cut JSON":           `{"datasource.connections":[{"options":`,
		"odd JSON":           `{"datasource.connections":{"a":1}}`,
		"cut XML":            `<project><component name="DataSourceManagerImpl"><data-source`,
		"an entity":          `<!DOCTYPE p [<!ENTITY a "aaaa"><!ENTITY b "&a;&a;">]>` + source("jdbc:postgresql://&b;/db"),
		"an unused entity":   `<!DOCTYPE p [<!ENTITY a "aaaa">]>` + source("jdbc:postgresql://db.example.com/db"),
		"an outside entity":  `<!DOCTYPE p [<!ENTITY x SYSTEM "file:///etc/passwd">]>` + source("jdbc:postgresql://&x;/db"),
		"deep XML":           strings.Replace(source("jdbc:postgresql://db.example.com/db"), "<project>", "<project>"+deep, 1),
		"usernames alone":    string(fixture(t, "datagrip", "dataSources.local.xml")),
		"groups alone":       string(fixture(t, "tableplus", "ConnectionGroups.plist")),
		"a cut binary plist": plist[:len(plist)-40],
		"a looping plist":    loop,
		"a long plist":       long,
	}
	for name, data := range refused {
		t.Run(name, func(t *testing.T) {
			got, err := Read(Files{Main: []byte(data)})
			if err == nil {
				t.Fatalf("read %d connections", len(got.Connections))
			}
			if strings.Contains(err.Error(), secretText) {
				t.Error("the error repeats a password")
			}
		})
	}
	if _, err := Read(Files{Main: make([]byte, maxFile+1)}); err == nil {
		t.Error("a file over the limit was read")
	}
	blocked := map[string]string{
		"a host that is an option": "jdbc:postgresql://-oProxyCommand=touch/db",
		"a host with a dash":       "jdbc:postgresql://-v/db",
		"a host with a command":    "jdbc:postgresql://$(touch%20ran)/db",
		"a host with a quote":      "jdbc:mysql://a'b/db",
		"a port that is none":      "jdbc:postgresql://db.example.com:99999/db",
		"no server":                "jdbc:postgresql://:5432/db",
		"a relative file":          "jdbc:sqlite:../../etc/passwd",
	}
	for name, url := range blocked {
		t.Run(name, func(t *testing.T) {
			got, err := Read(Files{Main: []byte(source(url))})
			if err != nil {
				t.Fatal(err)
			}
			if c := got.Connections[0]; c.Problem == "" {
				t.Errorf("taken as %s", line(c))
			}
		})
	}
	for at := range plist {
		broken := []byte(plist)
		broken[at] ^= 0xff
		_, _ = Read(Files{Main: broken})
	}
	for at := range len(plist) {
		_, _ = Read(Files{Main: []byte(plist[:at])})
	}
}

// TestPlistOnce reads one long text that an array names many times.
func TestPlistOnce(t *testing.T) {
	const size, refs = 1 << 20, 2000
	b := append([]byte(binaryPlist), 0xAF, 0x11, refs>>8, refs&0xFF)
	for range refs {
		b = append(b, 1)
	}
	text := len(b)
	b = append(append(b, 0x5F, 0x12), 0, size>>16, 0, 0)
	b = append(b, make([]byte, size)...)
	table := len(b)
	b = binary.BigEndian.AppendUint32(b, uint32(len(binaryPlist)))
	b = binary.BigEndian.AppendUint32(b, uint32(text))
	b = append(b, 0, 0, 0, 0, 0, 0, 4, 1)
	b = binary.BigEndian.AppendUint64(b, 2)
	b = binary.BigEndian.AppendUint64(b, 0)
	b = binary.BigEndian.AppendUint64(b, uint64(table))
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	got, err := parsePlist(b)
	runtime.ReadMemStats(&after)
	if list, ok := got.([]any); err != nil || !ok || len(list) != refs || len(list[refs-1].(string)) != size {
		t.Fatalf("read as %T, %v", got, err)
	}
	if took := (after.TotalAlloc - before.TotalAlloc) >> 20; took > 50 {
		t.Errorf("a file of 1 MB took %d MB", took)
	}
}

func TestHostileTunnel(t *testing.T) {
	tests := map[string]string{
		"host": `"properties":{"host":"-oProxyCommand=x","port":22}`,
		"user": `"user":"a b","properties":{"host":"bastion.example.com"}`,
		"port": `"properties":{"host":"bastion.example.com","port":"22;id"}`,
		"jump": `"properties":{"host":"bastion.example.com","jumpServer0.enabled":true,"jumpServer0.host":"a,b -x"}`,
		"none": `"properties":{}`,
	}
	for name, handler := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := Read(Files{Main: []byte(`{"connections":{"a":{"provider":"postgresql","driver":"postgres-jdbc","name":"a","configuration":{"host":"db","database":"d","user":"u","handlers":{"ssh_tunnel":{"enabled":true,` + handler + `}}}}}}`)})
			if err != nil {
				t.Fatal(err)
			}
			if c := got.Connections[0]; c.Problem == "" || c.Entry.SSH != nil {
				t.Errorf("taken as %s", line(c))
			}
		})
	}
}
