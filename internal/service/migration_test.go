package service

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
	"github.com/MicahParks/dbselect/internal/engine/sqlite"
)

// TestWriteSchemaMigration writes a file's structure and a database's as a migration, each the source and the target.
func TestWriteSchemaMigration(t *testing.T) {
	s, ctx, ids := toolSession(t)
	id := ids["saved"]
	conn, err := openConn(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	at := func(name string) string { return filepath.Join(dir, name) }
	enginetest.Exec(t, conn.DB, "CREATE TABLE people (id INTEGER PRIMARY KEY, name TEXT NOT NULL)")
	save := dbselectv1.SaveSchemaSnapshotRequest_builder{ConnectionId: new(id), Schema: new(sqlite.Schema), Path: new(at("before.json"))}.Build()
	if _, err := s.SaveSchemaSnapshot(ctx, save); err != nil {
		t.Fatal(err)
	}
	enginetest.Exec(t, conn.DB, "ALTER TABLE people ADD COLUMN born TEXT")

	live := dbselectv1.SchemaRef_builder{ConnectionId: new(id), Schema: new(sqlite.Schema)}.Build()
	file := func(path string) *dbselectv1.SnapshotFile {
		return dbselectv1.SnapshotFile_builder{Path: new(path)}.Build()
	}
	compared, err := s.CompareSchemas(ctx, dbselectv1.CompareSchemasRequest_builder{Live: live, TargetSnapshot: file(at("before.json"))}.Build())
	if err != nil {
		t.Fatal(err)
	}
	if len(compared.GetDifferences()) != 1 || !compared.GetDifferences()[0].HasChange() || compared.GetTargetFile().GetSnapshot().GetDatabase() != dbselectv1.Engine_ENGINE_SQLITE {
		t.Fatalf("compared: %v", compared)
	}
	if _, err := s.CompareSchemas(ctx, dbselectv1.CompareSchemasRequest_builder{Live: live, Target: live, TargetSnapshot: file(at("before.json"))}.Build()); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("compared with two targets: %v", err)
	}

	write := func(up, down string, set func(*dbselectv1.WriteSchemaMigrationRequest)) (*dbselectv1.WriteSchemaMigrationResponse, error) {
		req := dbselectv1.WriteSchemaMigrationRequest_builder{
			Source:        dbselectv1.SchemaSide_builder{Live: live}.Build(),
			Target:        dbselectv1.SchemaSide_builder{Snapshot: file(at("before.json"))}.Build(),
			DifferenceIds: []string{compared.GetDifferences()[0].GetId()}, UpPath: new(up), DownPath: new(down),
		}.Build()
		if set != nil {
			set(req)
		}
		return s.WriteSchemaMigration(ctx, req)
	}
	read := func(name string) string {
		text, err := os.ReadFile(at(name))
		if err != nil {
			t.Fatal(err)
		}
		return string(text)
	}
	only := func(req *dbselectv1.WriteSchemaMigrationRequest) { req.SetValidateOnly(true) }
	shown, err := write("", "", only)
	if err != nil || !strings.Contains(shown.GetUp().GetSql(), `ADD COLUMN "born" TEXT;`) || shown.GetUp().GetPath() != "" || shown.GetDown().GetStatements() == 0 {
		t.Fatalf("shown: %v, %v", shown, err)
	}
	if gaps := shown.GetDown().GetGaps(); len(gaps) != 1 || gaps[0].GetKind() != dbselectv1.MigrationGapKind_MIGRATION_GAP_KIND_LOST {
		t.Errorf("the down says %v", gaps)
	}
	written, err := write(at("1.up.sql"), at("1.down.sql"), nil)
	if err != nil || written.GetUp().GetPath() != at("1.up.sql") {
		t.Fatalf("written: %v, %v", written, err)
	}
	up, down := read("1.up.sql"), read("1.down.sql")
	if up != written.GetUp().GetSql() || down != written.GetDown().GetSql() || !strings.Contains(down, `DROP COLUMN "born";`) || !strings.Contains(up, "Its other half: 1.down.sql") {
		t.Errorf("the files hold:\n%s\n%s", up, down)
	}
	if strings.Contains(up+down, filepath.Base(conn.DB.Info().File)) || strings.Contains(up+down, dir) {
		t.Errorf("a file names where the database is:\n%s\n%s", up, down)
	}

	// One file that is there keeps both from being written.
	if _, err := write(at("2.up.sql"), at("1.down.sql"), nil); connect.CodeOf(err) != connect.CodeAlreadyExists || read("1.down.sql") != down {
		t.Errorf("written over a file nobody chose: %v", err)
	}
	if left, err := filepath.Glob(at("*2*")); err != nil || len(left) != 0 {
		t.Errorf("left %q, %v", left, err)
	}
	if _, err := write(at("2.up.sql"), at("1.down.sql"), func(req *dbselectv1.WriteSchemaMigrationRequest) { req.SetOverwriteDown(true) }); err != nil || !strings.Contains(read("1.down.sql"), "Its other half: 2.up.sql") {
		t.Errorf("written over the file chosen: %v", err)
	}
	if left, err := filepath.Glob(at("*.part")); err != nil || len(left) != 0 {
		t.Errorf("left %q, %v", left, err)
	}
	for name, tt := range map[string]struct {
		up, down string
		set      func(*dbselectv1.WriteSchemaMigrationRequest)
		want     connect.Code
	}{
		"one path for both": {at("3.sql"), at("3.sql"), nil, connect.CodeInvalidArgument},
		"a path not whole":  {"3.up.sql", at("3.down.sql"), nil, connect.CodeInvalidArgument},
		"a difference gone": {"", "", func(req *dbselectv1.WriteSchemaMigrationRequest) {
			only(req)
			req.SetDifferenceIds([]string{"table:gone"})
		}, connect.CodeAborted},
		"nothing chosen":      {"", "", func(req *dbselectv1.WriteSchemaMigrationRequest) { only(req); req.SetDifferenceIds(nil) }, connect.CodeFailedPrecondition},
		"a side of no schema": {"", "", func(req *dbselectv1.WriteSchemaMigrationRequest) { only(req); req.ClearSource() }, connect.CodeInvalidArgument},
		"a file not there": {"", "", func(req *dbselectv1.WriteSchemaMigrationRequest) {
			only(req)
			req.SetTarget(dbselectv1.SchemaSide_builder{Snapshot: file(at("gone.json"))}.Build())
		}, connect.CodeFailedPrecondition},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := write(tt.up, tt.down, tt.set); connect.CodeOf(err) != tt.want {
				t.Errorf("got %v, want %v", err, tt.want)
			}
		})
	}

	// What each side does not read is a problem of its own file.
	if err := os.WriteFile(at("other.json"), []byte(strings.Replace(read("before.json"), `"sqlite"`, `"postgresql"`, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	other, err := s.CompareSchemas(ctx, dbselectv1.CompareSchemasRequest_builder{Snapshot: file(at("other.json")), TargetSnapshot: file(at("before.json"))}.Build())
	if err != nil || other.GetTargetFile().GetProblem().GetKind() != dbselectv1.SchemaFileProblemKind_SCHEMA_FILE_PROBLEM_KIND_OTHER_ENGINE {
		t.Errorf("another engine's: %v, %v", other, err)
	}
}
