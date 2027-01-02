package sqlite

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestPlanDump(t *testing.T) {
	file := filepath.Join(t.TempDir(), "shop.db")
	table := func(name string) *dbselectv1.TableName {
		return dbselectv1.TableName_builder{Schema: proto.String("main"), Name: &name}.Build()
	}
	tests := map[string]struct {
		target engine.ToolTarget
		dump   *dbselectv1.DumpDatabaseRequest
		want   []string
	}{
		"the whole file, read only": {
			target: engine.ToolTarget{Params: engine.Params{File: file}},
			dump:   &dbselectv1.DumpDatabaseRequest{},
			want:   []string{"-readonly", "-batch", "-bail", file, ".dump"},
		},
		"chosen tables, a LIKE pattern each matching itself alone": {
			target: engine.ToolTarget{Params: engine.Params{URL: "sqlite:" + file}},
			dump:   dbselectv1.DumpDatabaseRequest_builder{Tables: []*dbselectv1.TableName{table("a_b"), table(`we"ird`), table(`50%\off`)}}.Build(),
			want: []string{"-readonly", "-batch", "-bail", file, `.dump "a\\_b" "we\"ird" "50\\%\\\\off"`, ".mode list",
				`SELECT sql || ';' FROM sqlite_schema WHERE type IN ('index', 'trigger') AND sql IS NOT NULL AND tbl_name COLLATE NOCASE IN ('a_b', 'we"ird', '50%\off') ORDER BY type = 'trigger', name`},
		},
		"data only": {
			target: engine.ToolTarget{Params: engine.Params{File: file}},
			dump:   dbselectv1.DumpDatabaseRequest_builder{Content: dbselectv1.DumpContent_DUMP_CONTENT_DATA_ONLY.Enum()}.Build(),
			want:   []string{"-readonly", "-batch", "-bail", file, ".dump --data-only"},
		},
		"the schema of two tables, a .schema each": {
			target: engine.ToolTarget{Params: engine.Params{File: file}},
			dump: dbselectv1.DumpDatabaseRequest_builder{
				Content: dbselectv1.DumpContent_DUMP_CONTENT_SCHEMA_ONLY.Enum(),
				Tables:  []*dbselectv1.TableName{table("a"), table("b")},
			}.Build(),
			want: []string{"-readonly", "-batch", "-bail", file, `.schema --nosys "a"`, `.schema --nosys "b"`},
		},
		"extra arguments before the file": {
			target: engine.ToolTarget{Params: engine.Params{File: file}},
			dump:   dbselectv1.DumpDatabaseRequest_builder{ExtraArguments: proto.String("-cmd '.timeout 2000'")}.Build(),
			want:   []string{"-readonly", "-batch", "-bail", "-cmd", ".timeout 2000", file, ".dump"},
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			inv, err := (*DB)(nil).PlanDump(tc.target, tc.dump)
			if err != nil {
				t.Fatalf("Failed to plan: %v", err)
			}
			if inv.Tool != "sqlite3" || !inv.Stdout || !slices.Equal(inv.Args, tc.want) {
				t.Errorf("Planned %s %q, stdout %v; want %q.", inv.Tool, inv.Args, inv.Stdout, tc.want)
			}
		})
	}
}

func TestPlanRestore(t *testing.T) {
	file := filepath.Join(t.TempDir(), "shop.db")
	tests := map[string]struct {
		switches []string
		want     []string
	}{
		"stopping at the first error": {switches: []string{"bail"}, want: []string{"-batch", "-bail", file}},
		"going on past errors":        {want: []string{"-batch", file}},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			inv, err := (*DB)(nil).PlanRestore(engine.ToolTarget{Params: engine.Params{File: file}}, dbselectv1.RestoreDatabaseRequest_builder{Switches: tc.switches}.Build())
			if err != nil {
				t.Fatalf("Failed to plan: %v", err)
			}
			if !inv.Stdin || !slices.Equal(inv.Args, tc.want) {
				t.Errorf("Planned %q, stdin %v; want %q.", inv.Args, inv.Stdin, tc.want)
			}
		})
	}
}

// TestDumpRestore dumps a fixture file by the sqlite3 shell, its tables chosen, and restores it into another.
func TestDumpRestore(t *testing.T) {
	dir := t.TempDir()
	source, target := filepath.Join(dir, "source.db"), filepath.Join(dir, "target.db")
	for _, file := range []string{source, target} {
		if err := os.WriteFile(file, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	tables := []*dbselectv1.TableName{
		dbselectv1.TableName_builder{Schema: proto.String("main"), Name: proto.String("owners")}.Build(),
		dbselectv1.TableName_builder{Schema: proto.String("main"), Name: proto.String("pet_s")}.Build(),
	}
	enginetest.DumpRestore(t, enginetest.Dumps{
		Driver:       Driver{},
		Source:       "sqlite:" + source,
		Target:       "sqlite:" + target,
		SourceSchema: "main",
		TargetSchema: "main",
		Fixture: []string{
			"CREATE TABLE owners (id INTEGER PRIMARY KEY, name TEXT NOT NULL UNIQUE, joined TEXT)",
			"CREATE TABLE pet_s (id INTEGER PRIMARY KEY AUTOINCREMENT, owner_id INTEGER REFERENCES owners (id), name TEXT CHECK (name <> ''), photo BLOB)",
			// Matched by pet_s's name as a bare LIKE pattern, and left out of the dump.
			"CREATE TABLE petXs (id INTEGER)",
			"CREATE INDEX pets_by_name ON pet_s (name)",
			"INSERT INTO owners VALUES (1, 'Ada', '2026-01-02'), (2, 'Grace', NULL), (3, 'Linus', '2025-12-31')",
			"INSERT INTO pet_s (owner_id, name, photo) VALUES (1, 'Rex', X'00FF'), (1, 'Tom', NULL), (2, 'Kit''s', NULL), (NULL, 'Stray', NULL)",
		},
		Tables:  map[string]uint64{"owners": 3, "pet_s": 4},
		Dump:    dbselectv1.DumpDatabaseRequest_builder{Tables: tables}.Build(),
		Restore: dbselectv1.RestoreDatabaseRequest_builder{Switches: []string{"bail"}}.Build(),
	})
	db := open(t, target, true)
	if _, err := db.Count(t.Context(), "main", "petXs", nil, ""); err == nil || !strings.Contains(err.Error(), "petXs") {
		t.Errorf("The restore made petXs, which the dump of pet_s should have left out: %v", err)
	}
}
