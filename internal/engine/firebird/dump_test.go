package firebird

import (
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
	"github.com/MicahParks/dbselect/internal/sshtunnel"
)

const dumpSecret = "s3cret pass"

func TestPlanDump(t *testing.T) {
	fields := engine.Params{Host: "db.example.com", Port: 3050, Database: "/data/shop.fdb", Username: "app", Password: dumpSecret}
	with := func(change func(*engine.Params)) engine.Params {
		p := fields
		change(&p)
		return p
	}
	tests := map[string]struct {
		target  engine.ToolTarget
		args    []string
		refused string
	}{
		"a file's path": {
			target: engine.ToolTarget{Params: fields},
			args:   []string{"-backup_database", "-verify", "db.example.com/3050:/data/shop.fdb", "stdout"},
		},
		"an alias": {
			target: engine.ToolTarget{Params: with(func(p *engine.Params) { p.Database = "employee"; p.TLSMode = "enabled" })},
			args:   []string{"-backup_database", "-verify", "db.example.com/3050:employee", "stdout"},
		},
		"a URL's Windows path": {
			target: engine.ToolTarget{Params: engine.Params{URL: "firebird://app:pw@db.example.com:3051/C:/data/shop.fdb"}},
			args:   []string{"-backup_database", "-verify", "db.example.com/3051:C:/data/shop.fdb", "stdout"},
		},
		"through an SSH tunnel the forwarded port": {
			target: engine.ToolTarget{Params: with(func(p *engine.Params) { p.SSH = &sshtunnel.Params{Host: "bastion"} }), Addr: "127.0.0.1:40123"},
			args:   []string{"-backup_database", "-verify", "127.0.0.1/40123:/data/shop.fdb", "stdout"},
		},
		"required wire encryption is refused": {
			target:  engine.ToolTarget{Params: with(func(p *engine.Params) { p.TLSMode = "required" })},
			refused: "choose the TLS mode enabled",
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			inv, err := (*DB)(nil).PlanDump(tc.target, &dbselectv1.DumpDatabaseRequest{})
			if tc.refused != "" {
				if err == nil || !strings.Contains(err.Error(), tc.refused) {
					t.Fatalf("PlanDump = %v, want a refusal of %q.", err, tc.refused)
				}
				return
			}
			if err != nil {
				t.Fatalf("Failed to plan: %v", err)
			}
			if inv.Tool != "gbak" || !inv.Stdout || !slices.Equal(inv.Args, tc.args) {
				t.Errorf("Planned %s %q, stdout %v; want %q.", inv.Tool, inv.Args, inv.Stdout, tc.args)
			}
			if !slices.Contains(inv.Env, "ISC_USER=app") || !slices.ContainsFunc(inv.Env, func(kv string) bool { return strings.HasPrefix(kv, "ISC_PASSWORD=") }) {
				t.Errorf("The login is not in the environment: %q.", inv.Env)
			}
			enginetest.SecretsHeld(t, inv, dumpSecret)
		})
	}
}

func TestPlanRestore(t *testing.T) {
	fields := engine.Params{Host: "db.example.com", Database: "/data/shop.fdb", Username: "app", Password: dumpSecret}
	tests := map[string]struct {
		target  string
		extra   string
		want    []string
		refused string
	}{
		"a new database by its path":     {target: "/data/copy.fdb", want: []string{"-create_database", "-verify", "stdin", "db.example.com/3050:/data/copy.fdb"}},
		"a new database by its alias":    {target: "copy", extra: "-page_size 16384", want: []string{"-create_database", "-verify", "-page_size", "16384", "stdin", "db.example.com/3050:copy"}},
		"no target":                      {refused: "name its path or alias"},
		"the open database":              {target: "/data/shop.fdb", refused: "the open database"},
		"replacing by an extra argument": {target: "/data/copy.fdb", extra: "-rep", refused: "replaces none"},
		"recreating over one":            {target: "/data/copy.fdb", extra: "-recreate overwrite", refused: "replaces none"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			inv, err := (*DB)(nil).PlanRestore(engine.ToolTarget{Params: fields}, dbselectv1.RestoreDatabaseRequest_builder{TargetDatabase: &tc.target, ExtraArguments: &tc.extra}.Build())
			if tc.refused != "" {
				if err == nil || !strings.Contains(err.Error(), tc.refused) {
					t.Fatalf("PlanRestore = %v, want a refusal of %q.", err, tc.refused)
				}
				return
			}
			if err != nil {
				t.Fatalf("Failed to plan: %v", err)
			}
			if !inv.Stdin || !slices.Equal(inv.Args, tc.want) {
				t.Errorf("Planned %q, stdin %v; want %q.", inv.Args, inv.Stdin, tc.want)
			}
			enginetest.SecretsHeld(t, inv, dumpSecret)
		})
	}
}

// TestDumpRestore backs the suite's database up by gbak, its fixture tables in it, and restores it into a new
// database of the test's own, which Firebird's isql drops before and after: gbak never replaces one.
func TestDumpRestore(t *testing.T) {
	raw := os.Getenv("DBSELECT_TEST_FIREBIRD_URL")
	if raw == "" {
		t.Skip("DBSELECT_TEST_FIREBIRD_URL is not set")
	}
	const path = "/var/lib/firebird/data/dbselect_dump_target.fdb"
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	drop := func() {
		password, _ := u.User.Password()
		cmd := exec.Command(filepath.Join(os.Getenv("DBSELECT_TEST_TOOLS"), "isql-fb"), "-q", u.Hostname()+"/"+u.Port()+":"+path)
		cmd.Env = append(os.Environ(), "ISC_USER="+u.User.Username(), "ISC_PASSWORD="+password)
		cmd.Stdin = strings.NewReader("DROP DATABASE;\n")
		_ = cmd.Run()
	}
	enginetest.Tools(t)
	drop()
	t.Cleanup(drop)
	target := *u
	target.Path = path
	source := enginetest.OpenURL(t, Driver{}, raw)
	enginetest.Try(t, source, "DROP TABLE dbselect_dump_pets", "DROP TABLE dbselect_dump_owners")
	enginetest.DumpRestore(t, enginetest.Dumps{
		Driver:       Driver{},
		Source:       raw,
		Target:       target.String(),
		SourceSchema: publicSchema,
		TargetSchema: publicSchema,
		Fixture: []string{
			"CREATE TABLE dbselect_dump_owners (id INTEGER PRIMARY KEY, name VARCHAR(40) NOT NULL UNIQUE, joined DATE)",
			"CREATE TABLE dbselect_dump_pets (id INTEGER GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY, owner_id INTEGER REFERENCES dbselect_dump_owners (id), name VARCHAR(40), photo VARBINARY(16))",
			"CREATE INDEX dbselect_dump_pets_by_name ON dbselect_dump_pets (name)",
			"INSERT INTO dbselect_dump_owners VALUES (1, 'Ada', DATE '2026-01-02')",
			"INSERT INTO dbselect_dump_owners VALUES (2, 'Grace', NULL)",
			"INSERT INTO dbselect_dump_owners VALUES (3, 'Linus', DATE '2025-12-31')",
			"INSERT INTO dbselect_dump_pets (owner_id, name, photo) VALUES (1, 'Rex', x'00FF')",
			"INSERT INTO dbselect_dump_pets (owner_id, name) VALUES (1, 'Tom')",
			"INSERT INTO dbselect_dump_pets (owner_id, name) VALUES (2, 'Kit''s')",
			"INSERT INTO dbselect_dump_pets (name) VALUES ('Stray')",
		},
		Tables:  map[string]uint64{"DBSELECT_DUMP_OWNERS": 3, "DBSELECT_DUMP_PETS": 4},
		Dump:    &dbselectv1.DumpDatabaseRequest{},
		Restore: dbselectv1.RestoreDatabaseRequest_builder{TargetDatabase: proto.String(path)}.Build(),
		Created: true,
	})
}
