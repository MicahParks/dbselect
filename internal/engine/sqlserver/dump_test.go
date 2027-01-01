package sqlserver

import (
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
	"github.com/MicahParks/dbselect/internal/kerberos"
	"github.com/MicahParks/dbselect/internal/sshtunnel"
)

const dumpSecret = "s3cret pass;'x"

func dumpParams(mode string) engine.Params {
	return engine.Params{Host: "db.example.com", Port: 1433, Database: "shop", Username: "app", Password: dumpSecret, TLSMode: mode}
}

func TestPlanDump(t *testing.T) {
	path := "/home/me/shop.part.bacpac"
	tests := map[string]struct {
		target  engine.ToolTarget
		dump    *dbselectv1.DumpDatabaseRequest
		args    []string
		refused string
	}{
		"optional encryption, trusting the certificate": {
			target: engine.ToolTarget{Params: dumpParams(""), Addr: "db.example.com:1433"},
			dump:   &dbselectv1.DumpDatabaseRequest{},
			args:   []string{"/Action:Export", "/SourceServerName:tcp:db.example.com,1433", "/SourceDatabaseName:shop", "/SourceUser:app", "/SourceEncryptConnection:Optional", "/SourceTrustServerCertificate:true", "/TargetFile:" + path, "@{password.rsp}"},
		},
		"mandatory, checking the certificate": {
			target: engine.ToolTarget{Params: dumpParams("mandatory")},
			dump:   &dbselectv1.DumpDatabaseRequest{},
			args:   []string{"/SourceEncryptConnection:Mandatory", "/SourceTrustServerCertificate:false"},
		},
		"strict": {
			target: engine.ToolTarget{Params: dumpParams("strict")},
			dump:   &dbselectv1.DumpDatabaseRequest{},
			args:   []string{"/SourceEncryptConnection:Strict"},
		},
		"through an SSH tunnel, the certificate checked for the server's name": {
			target: engine.ToolTarget{Params: func() engine.Params {
				p := dumpParams("mandatory")
				p.SSH = &sshtunnel.Params{Host: "bastion"}
				return p
			}(), Addr: "127.0.0.1:40123"},
			dump: &dbselectv1.DumpDatabaseRequest{},
			args: []string{"/SourceServerName:tcp:127.0.0.1,40123", "/SourceHostNameInCertificate:db.example.com"},
		},
		"a URL in the driver's terms": {
			target: engine.ToolTarget{Params: engine.Params{URL: "sqlserver://app:" + url.PathEscape(dumpSecret) + "@db.example.com:1500?database=shop&encrypt=true&trustservercertificate=true"}},
			dump:   &dbselectv1.DumpDatabaseRequest{},
			args:   []string{"/SourceServerName:tcp:db.example.com,1500", "/SourceEncryptConnection:Mandatory", "/SourceTrustServerCertificate:true"},
		},
		"schema only is refused": {
			target:  engine.ToolTarget{Params: dumpParams("")},
			dump:    dbselectv1.DumpDatabaseRequest_builder{Content: dbselectv1.DumpContent_DUMP_CONTENT_SCHEMA_ONLY.Enum()}.Build(),
			refused: "schema and the data together",
		},
		"a password with a double quote is refused": {
			target:  engine.ToolTarget{Params: func() engine.Params { p := dumpParams(""); p.Password = `pa"ss`; return p }()},
			dump:    &dbselectv1.DumpDatabaseRequest{},
			refused: "double quote",
		},
		"a Windows login is refused": {
			target:  engine.ToolTarget{Params: func() engine.Params { p := dumpParams(""); p.Username = `CORP\app`; return p }()},
			dump:    &dbselectv1.DumpDatabaseRequest{},
			refused: "Windows login",
		},
		"Kerberos is refused": {
			target: engine.ToolTarget{Params: func() engine.Params {
				p := dumpParams("")
				p.Kerberos = &kerberos.Params{Credentials: kerberos.TicketCache}
				return p
			}()},
			dump:    &dbselectv1.DumpDatabaseRequest{},
			refused: "not by Kerberos",
		},
		"no database is refused": {
			target:  engine.ToolTarget{Params: func() engine.Params { p := dumpParams(""); p.Database = ""; return p }()},
			dump:    &dbselectv1.DumpDatabaseRequest{},
			refused: "needs the database by name",
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			d := tc.dump
			d.SetPath(path)
			inv, err := (*DB)(nil).PlanDump(tc.target, d)
			if tc.refused != "" {
				if err == nil || !strings.Contains(err.Error(), tc.refused) {
					t.Fatalf("PlanDump = %v, want a refusal of %q.", err, tc.refused)
				}
				return
			}
			if err != nil {
				t.Fatalf("Failed to plan: %v", err)
			}
			for _, w := range tc.args {
				if !slices.Contains(inv.Args, w) {
					t.Errorf("%q lacks %q.", inv.Args, w)
				}
			}
			if inv.Stdout || inv.Stdin {
				t.Error("sqlpackage writes the file itself.")
			}
			if got, want := inv.Files["password.rsp"], `/SourcePassword:"`+dumpSecret+"\"\n"; got != want {
				t.Errorf("The response file is %q, want %q.", got, want)
			}
			enginetest.SecretsHeld(t, inv, dumpSecret)
		})
	}
}

func TestPlanRestore(t *testing.T) {
	inv, err := (*DB)(nil).PlanRestore(engine.ToolTarget{Params: dumpParams("")}, dbselectv1.RestoreDatabaseRequest_builder{Path: new("/home/me/shop.bacpac")}.Build())
	if err != nil {
		t.Fatalf("Failed to plan: %v", err)
	}
	for _, w := range []string{"/Action:Import", "/TargetServerName:tcp:db.example.com,1433", "/TargetDatabaseName:shop", "/TargetUser:app", "/SourceFile:/home/me/shop.bacpac"} {
		if !slices.Contains(inv.Args, w) {
			t.Errorf("%q lacks %q.", inv.Args, w)
		}
	}
	if !strings.HasPrefix(inv.Files["password.rsp"], "/TargetPassword:") {
		t.Errorf("The response file is %q.", inv.Files["password.rsp"])
	}
	enginetest.SecretsHeld(t, inv, dumpSecret)
}

// TestDumpRestore exports a fixture database of its own to a .bacpac and imports it into another, empty: a .bacpac
// refuses a database whose user maps a login, as the suite's does.
func TestDumpRestore(t *testing.T) {
	t.Parallel()
	raw := os.Getenv("DBSELECT_TEST_SQLSERVER_URL")
	if raw == "" {
		t.Skip("DBSELECT_TEST_SQLSERVER_URL is not set")
	}
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	u.User = url.UserPassword("sa", "Dbselect-sa-1")
	as := func(database string) string {
		v := *u
		query := v.Query()
		query.Set("database", database)
		v.RawQuery = query.Encode()
		return v.String()
	}
	admin := enginetest.OpenURL(t, Driver{}, as("master"))
	for _, db := range []string{"dbselect_dump_source", "dbselect_dump_target"} {
		drop := []string{
			"IF DB_ID('" + db + "') IS NOT NULL ALTER DATABASE " + db + " SET SINGLE_USER WITH ROLLBACK IMMEDIATE",
			"IF DB_ID('" + db + "') IS NOT NULL DROP DATABASE " + db,
		}
		enginetest.Exec(t, admin, append(drop, "CREATE DATABASE "+db)...)
		t.Cleanup(func() { enginetest.Try(t, admin, drop...) })
	}
	enginetest.DumpRestore(t, enginetest.Dumps{
		Driver:       Driver{},
		Source:       as("dbselect_dump_source"),
		Target:       as("dbselect_dump_target"),
		SourceSchema: "dbo",
		TargetSchema: "dbo",
		Fixture: []string{
			"CREATE TABLE owners (id INT PRIMARY KEY, name NVARCHAR(40) NOT NULL UNIQUE, joined DATE)",
			"CREATE TABLE pets (id INT IDENTITY PRIMARY KEY, owner_id INT REFERENCES owners (id), name NVARCHAR(40) CHECK (name <> ''), photo VARBINARY(16))",
			"CREATE INDEX pets_by_name ON pets (name)",
			"INSERT INTO owners VALUES (1, N'Ada', '2026-01-02'), (2, N'Grace', NULL), (3, N'Linus', '2025-12-31')",
			"INSERT INTO pets (owner_id, name, photo) VALUES (1, N'Rex', 0x00FF), (1, N'Tom', NULL), (2, N'Kit''s', NULL), (NULL, N'Stray', NULL)",
		},
		Tables:  map[string]uint64{"owners": 3, "pets": 4},
		Dump:    &dbselectv1.DumpDatabaseRequest{},
		Restore: &dbselectv1.RestoreDatabaseRequest{},
	})
}
