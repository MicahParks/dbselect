package mongodb

import (
	"os"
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
	fields := engine.Params{Host: "db.example.com", Port: 27017, Database: "shop", Username: "app", Password: dumpSecret}
	with := func(change func(*engine.Params)) engine.Params {
		p := fields
		change(&p)
		return p
	}
	collection := func(db, name string) *dbselectv1.TableName {
		return dbselectv1.TableName_builder{Schema: &db, Name: &name}.Build()
	}
	tests := map[string]struct {
		target  engine.ToolTarget
		dump    *dbselectv1.DumpDatabaseRequest
		uri     string
		args    []string
		refused string
	}{
		"the fields' database, signed in to admin": {
			target: engine.ToolTarget{Params: fields},
			dump:   &dbselectv1.DumpDatabaseRequest{},
			uri:    "mongodb://app:s3cret%20pass@db.example.com:27017/?authSource=admin&directConnection=true",
			args:   []string{"--config={mongo.yaml}", "--archive", "--db=shop"},
		},
		"one collection, gzipped": {
			target: engine.ToolTarget{Params: fields},
			dump:   dbselectv1.DumpDatabaseRequest_builder{Format: proto.String("gzip"), Tables: []*dbselectv1.TableName{collection("shop", "orders")}}.Build(),
			args:   []string{"--archive", "--gzip", "--db=shop", "--collection=orders"},
		},
		"TLS checked, OCSP's responder never asked": {
			target: engine.ToolTarget{Params: with(func(p *engine.Params) { p.TLSMode = "verify" })},
			dump:   &dbselectv1.DumpDatabaseRequest{},
			uri:    "mongodb://app:s3cret%20pass@db.example.com:27017/?authSource=admin&directConnection=true&tls=true&tlsDisableOCSPEndpointCheck=true",
		},
		"a URL of a replica set, as saved, with the offline rule's setting": {
			target: engine.ToolTarget{Params: engine.Params{URL: "mongodb://app:pw@a.example.com:27017,b.example.com:27017/shop?replicaSet=rs0&tls=true"}},
			dump:   &dbselectv1.DumpDatabaseRequest{},
			uri:    "mongodb://app:pw@a.example.com:27017,b.example.com:27017/?replicaSet=rs0&tls=true&tlsDisableOCSPEndpointCheck=true&authSource=shop",
			args:   []string{"--db=shop"},
		},
		"through an SSH tunnel the forwarded port alone, directly": {
			target: engine.ToolTarget{Params: engine.Params{URL: "mongodb://app:pw@a.example.com:27017,b.example.com:27017/shop?replicaSet=rs0", SSH: &sshtunnel.Params{Host: "bastion"}}, Addr: "127.0.0.1:40123"},
			dump:   &dbselectv1.DumpDatabaseRequest{},
			uri:    "mongodb://app:pw@127.0.0.1:40123/?replicaSet=rs0&authSource=shop&directConnection=true",
		},
		"every database where the connection names none": {
			target: engine.ToolTarget{Params: with(func(p *engine.Params) { p.Database = "" })},
			dump:   &dbselectv1.DumpDatabaseRequest{},
			args:   []string{"--config={mongo.yaml}", "--archive"},
		},
		"a mongodb+srv URL through an SSH tunnel is refused": {
			target:  engine.ToolTarget{Params: engine.Params{URL: "mongodb+srv://app:pw@cluster.example.com/shop", SSH: &sshtunnel.Params{Host: "bastion"}}, Addr: "127.0.0.1:40123"},
			dump:    &dbselectv1.DumpDatabaseRequest{},
			refused: "names its servers in DNS",
		},
		"a checked certificate through an SSH tunnel is refused": {
			target:  engine.ToolTarget{Params: with(func(p *engine.Params) { p.TLSMode = "verify"; p.SSH = &sshtunnel.Params{Host: "bastion"} }), Addr: "127.0.0.1:40123"},
			dump:    &dbselectv1.DumpDatabaseRequest{},
			refused: "choose the TLS mode require",
		},
		"two collections are refused": {
			target:  engine.ToolTarget{Params: fields},
			dump:    dbselectv1.DumpDatabaseRequest_builder{Tables: []*dbselectv1.TableName{collection("shop", "a"), collection("shop", "b")}}.Build(),
			refused: "one collection, at a time",
		},
		"schema only is refused": {
			target:  engine.ToolTarget{Params: fields},
			dump:    dbselectv1.DumpDatabaseRequest_builder{Content: dbselectv1.DumpContent_DUMP_CONTENT_SCHEMA_ONLY.Enum()}.Build(),
			refused: "documents and indexes together",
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
			if inv.Tool != "mongodump" || !inv.Stdout {
				t.Errorf("Planned %s, stdout %v.", inv.Tool, inv.Stdout)
			}
			if tc.args != nil && !slices.Equal(inv.Args, tc.args) && !containsAll(inv.Args, tc.args) {
				t.Errorf("%q lacks %q.", inv.Args, tc.args)
			}
			if tc.uri != "" {
				if want := "uri: \"" + tc.uri + "\"\n"; inv.Files["mongo.yaml"] != want {
					t.Errorf("The configuration file is %q, want %q.", inv.Files["mongo.yaml"], want)
				}
			}
			enginetest.SecretsHeld(t, inv, dumpSecret)
			enginetest.SecretsHeld(t, inv, "pw@")
		})
	}
}

func containsAll(got, want []string) bool {
	for _, w := range want {
		if !slices.Contains(got, w) {
			return false
		}
	}
	return true
}

func TestPlanRestore(t *testing.T) {
	inv, err := (*DB)(nil).PlanRestore(engine.ToolTarget{Params: engine.Params{Host: "db.example.com", Username: "app", Password: dumpSecret}}, dbselectv1.RestoreDatabaseRequest_builder{
		Format:         proto.String("gzip"),
		Switches:       []string{"clean"},
		ExtraArguments: proto.String("--nsFrom='shop.*' --nsTo='copy.*'"),
	}.Build())
	if err != nil {
		t.Fatalf("Failed to plan: %v", err)
	}
	want := []string{"--config={mongo.yaml}", "--archive", "--gzip", "--drop", "--nsFrom=shop.*", "--nsTo=copy.*"}
	if inv.Tool != "mongorestore" || !inv.Stdin || !slices.Equal(inv.Args, want) {
		t.Errorf("Planned %s %q, stdin %v; want %q.", inv.Tool, inv.Args, inv.Stdin, want)
	}
	enginetest.SecretsHeld(t, inv, dumpSecret)
}

// TestDumpRestore dumps a database of the suite's own on the replica set by mongodump, gzipped, and restores it by
// mongorestore under another name.
func TestDumpRestore(t *testing.T) {
	raw := os.Getenv("DBSELECT_TEST_MONGODB_URL")
	if raw == "" {
		t.Skip("DBSELECT_TEST_MONGODB_URL is not set")
	}
	const source, target = "dbselect_dump_source", "dbselect_dump_target"
	admin := enginetest.OpenURL(t, Driver{}, raw)
	t.Cleanup(func() {
		enginetest.Try(t, admin, "use "+target, "db.dropDatabase()", "use "+source, "db.dropDatabase()")
	})
	enginetest.DumpRestore(t, enginetest.Dumps{
		Driver:       Driver{},
		Source:       raw,
		Target:       raw,
		SourceSchema: source,
		TargetSchema: target,
		Fixture: []string{
			"use " + target,
			"db.dropDatabase()",
			"use " + source,
			"db.dropDatabase()",
			`db.owners.insertMany([{_id: 1, name: "Ada", joined: ISODate("2026-01-02T00:00:00Z")}, {_id: 2, name: "Grace"}, {_id: 3, name: "Linus", tags: ["kernel"]}])`,
			`db.pets.insertMany([{owner: 1, name: "Rex", photo: BinData(0, "AP8=")}, {owner: 1, name: "Tom"}, {owner: 2, name: "Kit's"}, {name: "Stray", n: NumberLong("9007199254740993")}])`,
			`db.pets.createIndex({name: 1})`,
		},
		Tables:  map[string]uint64{"owners": 3, "pets": 4},
		Dump:    dbselectv1.DumpDatabaseRequest_builder{Format: proto.String("gzip"), Schemas: []string{source}}.Build(),
		Restore: dbselectv1.RestoreDatabaseRequest_builder{Switches: []string{"clean"}, ExtraArguments: proto.String("--nsFrom=" + source + ".* --nsTo=" + target + ".*")}.Build(),
	})
}
