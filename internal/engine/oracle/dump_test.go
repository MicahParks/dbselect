package oracle

import (
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
	"github.com/MicahParks/dbselect/internal/kerberos"
	"github.com/MicahParks/dbselect/internal/sshtunnel"
)

const dumpSecret = "s3cret p@ss/word!"

func dumpParams() engine.Params {
	return engine.Params{Host: "db.example.com", Port: 1521, Database: "FREEPDB1", Username: "app", Password: dumpSecret}
}

func tableName(schema, name string) *dbselectv1.TableName {
	return dbselectv1.TableName_builder{Schema: &schema, Name: &name}.Build()
}

func TestPlanDump(t *testing.T) {
	dir := t.TempDir()
	tns := `shop = (DESCRIPTION=(ADDRESS=(PROTOCOL=TCP)(HOST=db.example.com)(PORT=1530))(CONNECT_DATA=(SERVICE_NAME=SHOP)))` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "tnsnames.ora"), []byte(tns), 0o600); err != nil {
		t.Fatal(err)
	}
	with := func(change func(*engine.Params)) engine.Params {
		p := dumpParams()
		change(&p)
		return p
	}
	tests := map[string]struct {
		target  engine.ToolTarget
		dump    *dbselectv1.DumpDatabaseRequest
		lines   []string
		env     []string
		refused string
	}{
		"the login's schema by Easy Connect, never overwriting": {
			target: engine.ToolTarget{Params: dumpParams()},
			dump:   dbselectv1.DumpDatabaseRequest_builder{Path: proto.String("shop.dmp")}.Build(),
			lines:  []string{`USERID='app/"` + dumpSecret + `"@//db.example.com:1521/FREEPDB1'`, "DIRECTORY=DATA_PUMP_DIR", "DUMPFILE=shop.dmp", "LOGFILE=shop.log", "REUSE_DUMPFILES=NO"},
		},
		"chosen tables, metadata only, overwriting": {
			target: engine.ToolTarget{Params: dumpParams()},
			dump: dbselectv1.DumpDatabaseRequest_builder{
				Path:      proto.String("shop.dmp"),
				Overwrite: proto.Bool(true),
				Content:   dbselectv1.DumpContent_DUMP_CONTENT_SCHEMA_ONLY.Enum(),
				Tables:    []*dbselectv1.TableName{tableName("APP", "Orders"), tableName("APP", "LINES")},
			}.Build(),
			lines: []string{"CONTENT=METADATA_ONLY", "REUSE_DUMPFILES=YES", `TABLES='"APP"."Orders"','"APP"."LINES"'`},
		},
		"chosen schemas, data only": {
			target: engine.ToolTarget{Params: dumpParams()},
			dump: dbselectv1.DumpDatabaseRequest_builder{
				Path:    proto.String("shop.dmp"),
				Content: dbselectv1.DumpContent_DUMP_CONTENT_DATA_ONLY.Enum(),
				Schemas: []string{"APP", "Audit"},
			}.Build(),
			lines: []string{"CONTENT=DATA_ONLY", `SCHEMAS='"APP"','"Audit"'`},
		},
		"a TNS alias, found by TNS_ADMIN": {
			target: engine.ToolTarget{Params: with(func(p *engine.Params) { p.Oracle = &engine.Oracle{TNSAlias: "shop", TNSAdmin: dir} })},
			dump:   dbselectv1.DumpDatabaseRequest_builder{Path: proto.String("shop.dmp")}.Build(),
			lines:  []string{`USERID='app/"` + dumpSecret + `"@shop'`},
			env:    []string{"TNS_ADMIN=" + dir},
		},
		"a TNS alias through an SSH tunnel names the forwarded port and its service": {
			target: engine.ToolTarget{
				Params: with(func(p *engine.Params) {
					p.Oracle = &engine.Oracle{TNSAlias: "shop", TNSAdmin: dir}
					p.SSH = &sshtunnel.Params{Host: "bastion"}
				}),
				Addr: "127.0.0.1:40123",
			},
			dump:  dbselectv1.DumpDatabaseRequest_builder{Path: proto.String("shop.dmp")}.Build(),
			lines: []string{`USERID='app/"` + dumpSecret + `"@//127.0.0.1:40123/SHOP'`},
		},
		"a wallet is refused": {
			target:  engine.ToolTarget{Params: with(func(p *engine.Params) { p.Oracle = &engine.Oracle{Wallet: dir}; p.TLSMode = "verify" })},
			dump:    dbselectv1.DumpDatabaseRequest_builder{Path: proto.String("shop.dmp")}.Build(),
			refused: "wallet",
		},
		"TCPS is refused": {
			target:  engine.ToolTarget{Params: with(func(p *engine.Params) { p.TLSMode = "require" })},
			dump:    dbselectv1.DumpDatabaseRequest_builder{Path: proto.String("shop.dmp")}.Build(),
			refused: "TCPS",
		},
		"Kerberos is refused": {
			target:  engine.ToolTarget{Params: with(func(p *engine.Params) { p.Kerberos = &kerberos.Params{Credentials: kerberos.TicketCache} })},
			dump:    dbselectv1.DumpDatabaseRequest_builder{Path: proto.String("shop.dmp")}.Build(),
			refused: "Kerberos",
		},
		"a password with a quote is refused": {
			target:  engine.ToolTarget{Params: with(func(p *engine.Params) { p.Password = "it's" })},
			dump:    dbselectv1.DumpDatabaseRequest_builder{Path: proto.String("shop.dmp")}.Build(),
			refused: "quote",
		},
		"a file name Data Pump would read otherwise is refused": {
			target:  engine.ToolTarget{Params: dumpParams()},
			dump:    dbselectv1.DumpDatabaseRequest_builder{Path: proto.String("my shop.dmp")}.Build(),
			refused: "letters, digits",
		},
		"a name with a quote is refused": {
			target:  engine.ToolTarget{Params: dumpParams()},
			dump:    dbselectv1.DumpDatabaseRequest_builder{Path: proto.String("shop.dmp"), Schemas: []string{`a"b`}}.Build(),
			refused: "holds a quote",
		},
		"schemas and tables at once are refused": {
			target:  engine.ToolTarget{Params: dumpParams()},
			dump:    dbselectv1.DumpDatabaseRequest_builder{Path: proto.String("shop.dmp"), Schemas: []string{"APP"}, Tables: []*dbselectv1.TableName{tableName("APP", "T")}}.Build(),
			refused: "not both",
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			inv, err := (*DB)(nil).PlanDump(tc.target, tc.dump)
			if tc.refused != "" {
				if err == nil || !strings.Contains(err.Error(), tc.refused) {
					t.Fatalf("PlanDump = %v, want a refusal of %q.", err, tc.refused)
				}
				return
			}
			if err != nil {
				t.Fatalf("Failed to plan: %v", err)
			}
			if inv.Tool != "expdp" || inv.Stdout || inv.ServerFile != "DATA_PUMP_DIR:shop.dmp" {
				t.Errorf("Planned %s, stdout %v, server file %q.", inv.Tool, inv.Stdout, inv.ServerFile)
			}
			lines := strings.Split(strings.TrimSpace(inv.Files["datapump.par"]), "\n")
			for _, w := range tc.lines {
				if !slices.Contains(lines, w) {
					t.Errorf("The parameter file %q lacks %q.", lines, w)
				}
			}
			for _, w := range tc.env {
				if !slices.Contains(inv.Env, w) {
					t.Errorf("%q lacks %q.", inv.Env, w)
				}
			}
			if inv.Args[0] != "parfile={datapump.par}" {
				t.Errorf("The first argument is %q.", inv.Args[0])
			}
			enginetest.SecretsHeld(t, inv, dumpSecret)
		})
	}
}

func TestPlanRestore(t *testing.T) {
	inv, err := (*DB)(nil).PlanRestore(engine.ToolTarget{Params: dumpParams()}, dbselectv1.RestoreDatabaseRequest_builder{
		Path:           proto.String("shop.dmp"),
		Switches:       []string{"clean"},
		ExtraArguments: proto.String("REMAP_SCHEMA=APP:APP_COPY"),
	}.Build())
	if err != nil {
		t.Fatalf("Failed to plan: %v", err)
	}
	if inv.Tool != "impdp" || !slices.Equal(inv.Args, []string{"parfile={datapump.par}", "REMAP_SCHEMA=APP:APP_COPY"}) {
		t.Errorf("Planned %s %q.", inv.Tool, inv.Args)
	}
	if !strings.Contains(inv.Files["datapump.par"], "TABLE_EXISTS_ACTION=REPLACE\n") || !strings.Contains(inv.Files["datapump.par"], "LOGFILE=shop.import.log\n") {
		t.Errorf("The parameter file %q does not replace tables.", inv.Files["datapump.par"])
	}
	enginetest.SecretsHeld(t, inv, dumpSecret)
}

// TestDumpRestore exports the suite login's fixture tables by expdp into DATA_PUMP_DIR, on the newest server, and
// imports them by impdp as SYSTEM into a schema of their own.
func TestDumpRestore(t *testing.T) {
	t.Parallel()
	raw := os.Getenv("DBSELECT_TEST_ORACLE_URL")
	if raw == "" {
		t.Skip("DBSELECT_TEST_ORACLE_URL is not set")
	}
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	u.User = url.UserPassword("system", "dbselect-sys")
	system := u.String()
	const target = "DBSELECT_DUMP_TARGET"
	admin := enginetest.OpenURL(t, Driver{}, system)
	enginetest.ExecCommitted(t, admin,
		"GRANT READ, WRITE ON DIRECTORY DATA_PUMP_DIR TO dbselect",
		"DROP USER IF EXISTS "+target+" CASCADE",
		"CREATE USER "+target+" IDENTIFIED BY \"Dbselect-dump-1\" QUOTA UNLIMITED ON USERS",
	)
	t.Cleanup(func() { enginetest.Try(t, admin, "DROP USER IF EXISTS "+target+" CASCADE") })
	enginetest.DumpRestore(t, enginetest.Dumps{
		Driver:       Driver{},
		Source:       raw,
		Target:       system,
		SourceSchema: "DBSELECT",
		TargetSchema: target,
		Fixture: []string{
			"DROP TABLE IF EXISTS dbselect_dump_pets",
			"DROP TABLE IF EXISTS dbselect_dump_owners",
			"CREATE TABLE dbselect_dump_owners (id NUMBER PRIMARY KEY, name VARCHAR2(40) NOT NULL UNIQUE, joined DATE)",
			"CREATE TABLE dbselect_dump_pets (id NUMBER GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY, owner_id NUMBER REFERENCES dbselect_dump_owners (id), name VARCHAR2(40) CHECK (name <> 'x'), photo RAW(16))",
			"CREATE INDEX dbselect_dump_pets_by_name ON dbselect_dump_pets (name)",
			"INSERT INTO dbselect_dump_owners VALUES (1, 'Ada', DATE '2026-01-02')",
			"INSERT INTO dbselect_dump_owners VALUES (2, 'Grace', NULL)",
			"INSERT INTO dbselect_dump_owners VALUES (3, 'Linus', DATE '2025-12-31')",
			"INSERT INTO dbselect_dump_pets (owner_id, name, photo) VALUES (1, 'Rex', HEXTORAW('00FF'))",
			"INSERT INTO dbselect_dump_pets (owner_id, name, photo) VALUES (1, 'Tom', NULL)",
			"INSERT INTO dbselect_dump_pets (owner_id, name, photo) VALUES (2, 'Kit''s', NULL)",
			"INSERT INTO dbselect_dump_pets (owner_id, name, photo) VALUES (NULL, 'Stray', NULL)",
		},
		Tables: map[string]uint64{"DBSELECT_DUMP_OWNERS": 3, "DBSELECT_DUMP_PETS": 4},
		Dump: dbselectv1.DumpDatabaseRequest_builder{
			Tables: []*dbselectv1.TableName{tableName("DBSELECT", "DBSELECT_DUMP_OWNERS"), tableName("DBSELECT", "DBSELECT_DUMP_PETS")},
		}.Build(),
		Restore: dbselectv1.RestoreDatabaseRequest_builder{ExtraArguments: proto.String("REMAP_SCHEMA=DBSELECT:" + target)}.Build(),
	})
}
