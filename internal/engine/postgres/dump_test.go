package postgres

import (
	"net/url"
	"os"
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

const dumpSecret = "s3cret pass"

func fields() engine.Params {
	return engine.Params{Engine: dbselectv1.Engine_ENGINE_POSTGRESQL, Host: "db.example.com", Port: 5432, Database: "shop", Username: "app", Password: dumpSecret}
}

func TestPlanDump(t *testing.T) {
	tests := map[string]struct {
		target  engine.ToolTarget
		dump    *dbselectv1.DumpDatabaseRequest
		args    []string
		env     []string
		refused string
	}{
		"the fields, a custom archive on stdout": {
			target: engine.ToolTarget{Params: fields(), ServerVersion: "18.4"},
			dump:   dbselectv1.DumpDatabaseRequest_builder{Format: proto.String("custom")}.Build(),
			args:   []string{"--no-password", "--host=db.example.com", "--port=5432", "--username=app", "--dbname=shop", "--verbose", "--format=custom"},
			env:    []string{"PGPASSWORD=" + dumpSecret, "PGAPPNAME=dbselect/pg_dump"},
		},
		"plain SQL of chosen schemas and tables, schema only, its switches": {
			target: engine.ToolTarget{Params: fields(), ServerVersion: "18.4"},
			dump: dbselectv1.DumpDatabaseRequest_builder{
				Format:   proto.String("plain"),
				Content:  dbselectv1.DumpContent_DUMP_CONTENT_SCHEMA_ONLY.Enum(),
				Switches: []string{"clean", "no_owner", "no_privileges"},
				Schemas:  []string{"Sales"},
				Tables:   []*dbselectv1.TableName{dbselectv1.TableName_builder{Schema: proto.String("public"), Name: proto.String(`my "t"`)}.Build()},
			}.Build(),
			args: []string{"--format=plain", "--schema-only", "--clean", "--if-exists", "--no-owner", "--no-privileges", `--schema="Sales"`, `--table="public"."my ""t"""`},
		},
		"a custom archive leaves clean and owners to its restore": {
			target: engine.ToolTarget{Params: fields(), ServerVersion: "18.4"},
			dump:   dbselectv1.DumpDatabaseRequest_builder{Format: proto.String("custom"), Switches: []string{"clean", "no_owner"}}.Build(),
			args:   []string{"--format=custom"},
		},
		"extra arguments split as a shell splits them": {
			target: engine.ToolTarget{Params: fields(), ServerVersion: "18.4"},
			dump:   dbselectv1.DumpDatabaseRequest_builder{ExtraArguments: proto.String(`--exclude-table='public."audit log"' -Z 9`)}.Build(),
			args:   []string{`--exclude-table=public."audit log"`, "-Z", "9"},
		},
		"extra arguments a shell alone reads are refused": {
			target:  engine.ToolTarget{Params: fields()},
			dump:    dbselectv1.DumpDatabaseRequest_builder{ExtraArguments: proto.String("--jobs=4 | tee x")}.Build(),
			refused: "extra arguments:",
		},
		"a URL's TLS settings are libpq's variables": {
			target: engine.ToolTarget{Params: engine.Params{URL: "postgres://app:" + url.PathEscape(dumpSecret) + "@db.example.com:6543/shop?sslmode=verify-full&sslrootcert=/etc/ca.pem&sslcert=/c.pem&sslkey=/k.pem"}, ServerVersion: "16.2"},
			dump:   &dbselectv1.DumpDatabaseRequest{},
			args:   []string{"--host=db.example.com", "--port=6543", "--username=app", "--dbname=shop"},
			env:    []string{"PGPASSWORD=" + dumpSecret, "PGSSLMODE=verify-full", "PGSSLROOTCERT=/etc/ca.pem", "PGSSLCERT=/c.pem", "PGSSLKEY=/k.pem"},
		},
		"verify-full checks the system's CAs, as pgx does": {
			target: engine.ToolTarget{Params: engine.Params{Host: "db.example.com", Username: "app", Password: dumpSecret, TLSMode: "verify-full"}, ServerVersion: "17.1 (Debian 17.1-1)"},
			dump:   &dbselectv1.DumpDatabaseRequest{},
			env:    []string{"PGSSLMODE=verify-full", "PGSSLROOTCERT=system"},
		},
		"keyword/value text": {
			target: engine.ToolTarget{Params: engine.Params{URL: `host=db.example.com port=5444 user=app password='s3cret pass' dbname='my db' sslmode=require`}, ServerVersion: "18.4"},
			dump:   &dbselectv1.DumpDatabaseRequest{},
			args:   []string{"--host=db.example.com", "--port=5444", "--dbname=my db"},
			env:    []string{"PGPASSWORD=" + dumpSecret, "PGSSLMODE=require"},
		},
		"a database whose name reads as a connection string": {
			target: engine.ToolTarget{Params: engine.Params{Host: "db.example.com", Username: "app", Database: "a=b"}},
			dump:   &dbselectv1.DumpDatabaseRequest{},
			args:   []string{"--dbname=dbname='a=b'"},
		},
		"through an SSH tunnel the host is named and the forwarded port dialed": {
			target: engine.ToolTarget{Params: func() engine.Params { p := fields(); p.SSH = &sshtunnel.Params{Host: "bastion"}; return p }(), Addr: "127.0.0.1:40123", ServerVersion: "18.4"},
			dump:   &dbselectv1.DumpDatabaseRequest{},
			args:   []string{"--host=db.example.com", "--port=40123"},
			env:    []string{"PGHOSTADDR=127.0.0.1"},
		},
		"a pooler in transaction mode is refused": {
			target:  engine.ToolTarget{Params: func() engine.Params { p := fields(); p.Pooler = true; return p }()},
			dump:    &dbselectv1.DumpDatabaseRequest{},
			refused: "connection pooler",
		},
		"a client key's password is refused": {
			target:  engine.ToolTarget{Params: engine.Params{URL: "postgres://app@db.example.com/shop?sslmode=require&sslkey=/k.pem&sslpassword=hush"}},
			dump:    &dbselectv1.DumpDatabaseRequest{},
			refused: "client key's password",
		},
		"Kerberos by a password is refused": {
			target: engine.ToolTarget{Params: func() engine.Params {
				p := fields()
				p.Kerberos = &kerberos.Params{Principal: "app", Credentials: kerberos.Password}
				return p
			}()},
			dump:    &dbselectv1.DumpDatabaseRequest{},
			refused: "ticket cache alone",
		},
		"Kerberos by a KDC in place of a krb5.conf is refused": {
			target: engine.ToolTarget{Params: func() engine.Params {
				p := fields()
				p.Kerberos = &kerberos.Params{Credentials: kerberos.TicketCache, KDC: "kdc:88"}
				return p
			}()},
			dump:    &dbselectv1.DumpDatabaseRequest{},
			refused: "krb5.conf",
		},
		"Kerberos from the ticket cache, its role named": {
			target: engine.ToolTarget{Params: func() engine.Params {
				p := fields()
				p.Kerberos = &kerberos.Params{Credentials: kerberos.TicketCache, Config: "/etc/krb5.test.conf", ServicePrincipal: "pgsql/db.example.com@EXAMPLE.COM"}
				return p
			}()},
			dump: &dbselectv1.DumpDatabaseRequest{},
			args: []string{"--username=app"},
			env:  []string{"KRB5_CONFIG=/etc/krb5.test.conf", "PGKRBSRVNAME=pgsql"},
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			inv, err := (*PostgreSQL)(nil).PlanDump(tc.target, tc.dump)
			if tc.refused != "" {
				if err == nil || !strings.Contains(err.Error(), tc.refused) {
					t.Fatalf("PlanDump = %v, want a refusal of %q.", err, tc.refused)
				}
				return
			}
			if err != nil {
				t.Fatalf("Failed to plan: %v", err)
			}
			if inv.Tool != "pg_dump" || !inv.Stdout || inv.Stdin {
				t.Errorf("Planned %s, stdout %v, stdin %v.", inv.Tool, inv.Stdout, inv.Stdin)
			}
			holds(t, inv.Args, tc.args)
			holds(t, inv.Env, tc.env)
			if tc.target.Params.Kerberos != nil && slices.ContainsFunc(inv.Env, func(kv string) bool { return strings.HasPrefix(kv, "PGPASSWORD=") }) {
				t.Error("A Kerberos sign-in sends a password.")
			}
			enginetest.SecretsHeld(t, inv, dumpSecret)
		})
	}
}

func TestPlanRestore(t *testing.T) {
	tests := map[string]struct {
		restore *dbselectv1.RestoreDatabaseRequest
		tool    string
		args    []string
		absent  []string
		refused string
	}{
		"a custom archive through pg_restore, all or nothing": {
			restore: dbselectv1.RestoreDatabaseRequest_builder{Format: proto.String("custom"), Switches: []string{"single_transaction", "clean", "no_owner", "no_privileges"}}.Build(),
			tool:    "pg_restore",
			args:    []string{"--dbname=shop", "--clean", "--if-exists", "--single-transaction", "--no-owner", "--no-privileges"},
		},
		"plain SQL through psql": {
			restore: dbselectv1.RestoreDatabaseRequest_builder{Format: proto.String("plain"), Switches: []string{"single_transaction"}}.Build(),
			tool:    "psql",
			args:    []string{"--dbname=shop", "--no-psqlrc", "--set=ON_ERROR_STOP=1", "--single-transaction"},
		},
		"plain SQL going on past errors": {
			restore: dbselectv1.RestoreDatabaseRequest_builder{Format: proto.String("plain")}.Build(),
			tool:    "psql",
			args:    []string{"--dbname=shop", "--no-psqlrc"},
			absent:  []string{"--set=ON_ERROR_STOP=1", "--single-transaction"},
		},
		"a custom archive going on past errors": {
			restore: dbselectv1.RestoreDatabaseRequest_builder{Format: proto.String("custom")}.Build(),
			tool:    "pg_restore",
			args:    []string{"--dbname=shop", "--verbose"},
			absent:  []string{"--single-transaction", "--exit-on-error"},
		},
		"plain SQL keeps the switches it was dumped with": {
			restore: dbselectv1.RestoreDatabaseRequest_builder{Format: proto.String("plain"), Switches: []string{"clean"}}.Build(),
			refused: `turn off "clean"`,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			inv, err := (*PostgreSQL)(nil).PlanRestore(engine.ToolTarget{Params: fields(), ServerVersion: "18.4"}, tc.restore)
			if tc.refused != "" {
				if err == nil || !strings.Contains(err.Error(), tc.refused) {
					t.Fatalf("PlanRestore = %v, want a refusal of %q.", err, tc.refused)
				}
				return
			}
			if err != nil {
				t.Fatalf("Failed to plan: %v", err)
			}
			if inv.Tool != tc.tool || !inv.Stdin || inv.Stdout {
				t.Errorf("Planned %s, stdin %v, stdout %v; want %s from stdin.", inv.Tool, inv.Stdin, inv.Stdout, tc.tool)
			}
			holds(t, inv.Args, tc.args)
			for _, a := range tc.absent {
				if slices.Contains(inv.Args, a) {
					t.Errorf("%q holds %q.", inv.Args, a)
				}
			}
			enginetest.SecretsHeld(t, inv, dumpSecret)
		})
	}
}

// holds fails the test for each of want that got lacks.
func holds(t *testing.T, got, want []string) {
	t.Helper()
	for _, w := range want {
		if !slices.Contains(got, w) {
			t.Errorf("%q lacks %q.", got, w)
		}
	}
}

// TestDumpRestore dumps a fixture by pg_dump, in each format, and restores it into a database of its own, on the
// newest server alone: pg_dump 18.4's dump of PostgreSQL 14.25 or 16.16 sets the pg_attver option those releases
// give every column, which 18 refuses, and pg_restore and psql 18 set transaction_timeout, which a server before 17
// refuses.
func TestDumpRestore(t *testing.T) {
	raw := os.Getenv(servers[0].env)
	if raw == "" {
		t.Skipf("%s is not set", servers[0].env)
	}
	const target = "dbselect_dump_target"
	admin := enginetest.OpenURL(t, Driver{}, raw)
	t.Cleanup(func() { enginetest.Try(t, admin, "DROP DATABASE IF EXISTS "+target+" WITH (FORCE)") })
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + target
	for _, format := range []string{"custom", "plain"} {
		t.Run(format, func(t *testing.T) {
			enginetest.Exec(t, admin, "DROP DATABASE IF EXISTS "+target+" WITH (FORCE)", "CREATE DATABASE "+target)
			enginetest.DumpRestore(t, enginetest.Dumps{
				Driver:       Driver{},
				Source:       raw,
				Target:       u.String(),
				SourceSchema: "dbselect_dump",
				TargetSchema: "dbselect_dump",
				Fixture: []string{
					"DROP SCHEMA IF EXISTS dbselect_dump CASCADE",
					"CREATE SCHEMA dbselect_dump",
					"CREATE TABLE dbselect_dump.owners (id integer PRIMARY KEY, name text NOT NULL UNIQUE, joined date)",
					`CREATE TABLE dbselect_dump."Pets" (id serial PRIMARY KEY, owner_id integer REFERENCES dbselect_dump.owners (id), name text, photo bytea, CHECK (name <> ''))`,
					`CREATE INDEX pets_by_name ON dbselect_dump."Pets" (name)`,
					"INSERT INTO dbselect_dump.owners VALUES (1, 'Ada', '2026-01-02'), (2, 'Grace', NULL), (3, 'Linus', '2025-12-31')",
					`INSERT INTO dbselect_dump."Pets" (owner_id, name, photo) VALUES (1, 'Rex', '\x00ff'), (1, 'Tom', NULL), (2, 'Kit''s', NULL), (NULL, 'Stray', NULL)`,
				},
				Tables:   map[string]uint64{"owners": 3, "Pets": 4},
				Dump:     dbselectv1.DumpDatabaseRequest_builder{Format: proto.String(format), Schemas: []string{"dbselect_dump"}, Switches: []string{"no_privileges"}}.Build(),
				Restore:  dbselectv1.RestoreDatabaseRequest_builder{Format: proto.String(format), Switches: []string{"single_transaction"}}.Build(),
				Tunneled: format == "custom",
			})
		})
	}
}
