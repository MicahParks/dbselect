package mysql

import (
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
	"github.com/MicahParks/dbselect/internal/sshtunnel"
)

const dumpSecret = `s3cret "pass"\`

func dumpTarget(mode string, ssh bool) engine.ToolTarget {
	p := engine.Params{Host: "db.example.com", Port: 3306, Database: "shop", Username: "app", Password: dumpSecret, TLSMode: mode}
	t := engine.ToolTarget{Params: p, Addr: "db.example.com:3306"}
	if ssh {
		t.Params.SSH = &sshtunnel.Params{Host: "bastion"}
		t.Addr = "127.0.0.1:40123"
	}
	return t
}

func engineOf(e dbselectv1.Engine) *MySQL {
	return &MySQL{&DB{info: engine.Info{Engine: e}}}
}

func table(schema, name string) *dbselectv1.TableName {
	return dbselectv1.TableName_builder{Schema: &schema, Name: &name}.Build()
}

func TestPlanDump(t *testing.T) {
	mysql, mariadb := dbselectv1.Engine_ENGINE_MYSQL, dbselectv1.Engine_ENGINE_MARIADB
	tests := map[string]struct {
		engine  dbselectv1.Engine
		target  engine.ToolTarget
		dump    *dbselectv1.DumpDatabaseRequest
		tool    string
		args    []string
		absent  []string
		last    []string
		refused string
	}{
		"MySQL's database, its default switches": {
			engine: mysql,
			target: dumpTarget("", false),
			dump:   dbselectv1.DumpDatabaseRequest_builder{Switches: []string{"single_transaction", "clean"}}.Build(),
			tool:   "mysqldump",
			args:   []string{"--protocol=TCP", "--host=db.example.com", "--port=3306", "--user=app", "--ssl-mode=PREFERRED", "--single-transaction", "--hex-blob", "--no-tablespaces"},
			absent: []string{"--skip-add-drop-table", "--routines"},
			last:   []string{"shop"},
		},
		"chosen schemas, schema only, with routines and no drops": {
			engine: mysql,
			target: dumpTarget("required", false),
			dump: dbselectv1.DumpDatabaseRequest_builder{
				Schemas:  []string{"shop", "audit"},
				Content:  dbselectv1.DumpContent_DUMP_CONTENT_SCHEMA_ONLY.Enum(),
				Switches: []string{"routines"},
			}.Build(),
			tool: "mysqldump",
			args: []string{"--ssl-mode=REQUIRED", "--no-data", "--routines", "--events", "--skip-add-drop-table"},
			last: []string{"--databases", "shop", "audit"},
		},
		"one schema's tables, data only": {
			engine: mysql,
			target: dumpTarget("verify-identity", false),
			dump: dbselectv1.DumpDatabaseRequest_builder{
				Tables:  []*dbselectv1.TableName{table("shop", "orders"), table("shop", "order lines")},
				Content: dbselectv1.DumpContent_DUMP_CONTENT_DATA_ONLY.Enum(),
			}.Build(),
			tool: "mysqldump",
			args: []string{"--ssl-mode=VERIFY_IDENTITY", "--no-create-info", "--skip-triggers"},
			last: []string{"shop", "orders", "order lines"},
		},
		"MariaDB's tool and its TLS words": {
			engine: mariadb,
			target: dumpTarget("required", false),
			dump:   &dbselectv1.DumpDatabaseRequest{},
			tool:   "mariadb-dump",
			args:   []string{"--ssl", "--skip-ssl-verify-server-cert"},
			absent: []string{"--ssl-mode=REQUIRED"},
		},
		"MariaDB without TLS": {
			engine: mariadb,
			target: dumpTarget("disabled", false),
			dump:   &dbselectv1.DumpDatabaseRequest{},
			tool:   "mariadb-dump",
			args:   []string{"--skip-ssl"},
		},
		"through an SSH tunnel the forwarded port is dialed": {
			engine: mysql,
			target: dumpTarget("required", true),
			dump:   &dbselectv1.DumpDatabaseRequest{},
			tool:   "mysqldump",
			args:   []string{"--host=127.0.0.1", "--port=40123"},
		},
		"a URL's TLS mode": {
			engine: mysql,
			target: engine.ToolTarget{Params: engine.Params{URL: "mysql://app:" + url.PathEscape(dumpSecret) + "@db.example.com:3310/shop?tls=disabled"}},
			dump:   &dbselectv1.DumpDatabaseRequest{},
			tool:   "mysqldump",
			args:   []string{"--port=3310", "--ssl-mode=DISABLED"},
			last:   []string{"shop"},
		},
		"verify-identity through an SSH tunnel is refused": {
			engine:  mysql,
			target:  dumpTarget("verify-identity", true),
			dump:    &dbselectv1.DumpDatabaseRequest{},
			refused: "choose the TLS mode required",
		},
		"tables of two schemas are refused": {
			engine:  mysql,
			target:  dumpTarget("", false),
			dump:    dbselectv1.DumpDatabaseRequest_builder{Tables: []*dbselectv1.TableName{table("a", "x"), table("b", "y")}}.Build(),
			refused: "one schema at a time",
		},
		"a name read as an option is refused": {
			engine:  mysql,
			target:  dumpTarget("", false),
			dump:    dbselectv1.DumpDatabaseRequest_builder{Schemas: []string{"--all-databases"}}.Build(),
			refused: "as an option",
		},
		"no database to dump is refused": {
			engine:  mysql,
			target:  engine.ToolTarget{Params: engine.Params{Host: "db.example.com", Username: "app"}},
			dump:    &dbselectv1.DumpDatabaseRequest{},
			refused: "names no database",
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			inv, err := engineOf(tc.engine).PlanDump(tc.target, tc.dump)
			if tc.refused != "" {
				if err == nil || !strings.Contains(err.Error(), tc.refused) {
					t.Fatalf("PlanDump = %v, want a refusal of %q.", err, tc.refused)
				}
				return
			}
			if err != nil {
				t.Fatalf("Failed to plan: %v", err)
			}
			if inv.Tool != tc.tool || !inv.Stdout {
				t.Errorf("Planned %s, stdout %v; want %s.", inv.Tool, inv.Stdout, tc.tool)
			}
			if inv.Args[0] != "--defaults-extra-file={my.cnf}" {
				t.Errorf("The first argument is %q, want the option file.", inv.Args[0])
			}
			for _, w := range tc.args {
				if !slices.Contains(inv.Args, w) {
					t.Errorf("%q lacks %q.", inv.Args, w)
				}
			}
			for _, a := range tc.absent {
				if slices.Contains(inv.Args, a) {
					t.Errorf("%q holds %q.", inv.Args, a)
				}
			}
			if tc.last != nil && !slices.Equal(inv.Args[len(inv.Args)-len(tc.last):], tc.last) {
				t.Errorf("%q does not end in %q.", inv.Args, tc.last)
			}
			if want := "password=" + optionValue(dumpSecret); !strings.Contains(inv.Files["my.cnf"], want) {
				t.Errorf("The option file %q lacks %s.", inv.Files["my.cnf"], want)
			}
			enginetest.SecretsHeld(t, inv, dumpSecret)
		})
	}
}

func TestPlanRestore(t *testing.T) {
	inv, err := engineOf(dbselectv1.Engine_ENGINE_MARIADB).PlanRestore(dumpTarget("", false), dbselectv1.RestoreDatabaseRequest_builder{Switches: []string{"force"}}.Build())
	if err != nil {
		t.Fatalf("Failed to plan: %v", err)
	}
	if inv.Tool != "mariadb" || !inv.Stdin || inv.Args[0] != "--defaults-extra-file={my.cnf}" {
		t.Errorf("Planned %s %q, stdin %v.", inv.Tool, inv.Args, inv.Stdin)
	}
	if got := inv.Args[len(inv.Args)-2:]; !slices.Equal(got, []string{"--force", "--database=shop"}) {
		t.Errorf("The restore ends in %q, want --force and the database.", got)
	}
	enginetest.SecretsHeld(t, inv, dumpSecret)
}

func TestOptionValue(t *testing.T) {
	if got, want := optionValue("a\"b\\c\nd"), `"a\"b\\c\nd"`; got != want {
		t.Errorf("optionValue = %s, want %s.", got, want)
	}
}

// TestDumpRestore dumps a fixture of the suite's database on each newest server by its own tool, mysqldump or
// mariadb-dump, and restores it into a database of its own, made by root.
func TestDumpRestore(t *testing.T) {
	for _, name := range []string{"MySQL", "MariaDB"} {
		t.Run(name, func(t *testing.T) {
			raw := os.Getenv(servers[name].env)
			if raw == "" {
				t.Skipf("%s is not set", servers[name].env)
			}
			const target = "dbselect_dump_target"
			root, err := url.Parse(raw)
			if err != nil {
				t.Fatal(err)
			}
			root.User = url.UserPassword("root", "dbselect")
			root.Path = "/"
			admin := enginetest.OpenURL(t, Driver{}, root.String())
			enginetest.Exec(t, admin, "DROP DATABASE IF EXISTS "+target, "CREATE DATABASE "+target)
			t.Cleanup(func() { enginetest.Try(t, admin, "DROP DATABASE IF EXISTS "+target) })
			root.Path = "/" + target
			enginetest.DumpRestore(t, enginetest.Dumps{
				Driver:       Driver{},
				Source:       raw,
				Target:       root.String(),
				SourceSchema: "dbselect",
				TargetSchema: target,
				Fixture: []string{
					"DROP TABLE IF EXISTS dbselect_dump_pets",
					"DROP TABLE IF EXISTS dbselect_dump_owners",
					"CREATE TABLE dbselect_dump_owners (id INT PRIMARY KEY, name VARCHAR(40) NOT NULL UNIQUE, joined DATE)",
					"CREATE TABLE dbselect_dump_pets (id INT AUTO_INCREMENT PRIMARY KEY, owner_id INT, name VARCHAR(40), photo VARBINARY(16), KEY pets_by_name (name), CONSTRAINT dbselect_dump_pets_owner FOREIGN KEY (owner_id) REFERENCES dbselect_dump_owners (id))",
					"INSERT INTO dbselect_dump_owners VALUES (1, 'Ada', '2026-01-02'), (2, 'Grace', NULL), (3, 'Linus', '2025-12-31')",
					"INSERT INTO dbselect_dump_pets (owner_id, name, photo) VALUES (1, 'Rex', UNHEX('00FF')), (1, 'Tom', NULL), (2, 'Kit''s', NULL), (NULL, 'Stray', NULL)",
				},
				Tables: map[string]uint64{"dbselect_dump_owners": 3, "dbselect_dump_pets": 4},
				Dump: dbselectv1.DumpDatabaseRequest_builder{
					Tables:   []*dbselectv1.TableName{table("dbselect", "dbselect_dump_owners"), table("dbselect", "dbselect_dump_pets")},
					Switches: []string{"single_transaction", "clean"},
				}.Build(),
				Restore: &dbselectv1.RestoreDatabaseRequest{},
			})
		})
	}
}
