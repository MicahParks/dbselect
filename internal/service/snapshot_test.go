package service

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
	"github.com/MicahParks/dbselect/internal/engine/sqlite"
	"github.com/MicahParks/dbselect/internal/snapshot"
)

// TestSchemaSnapshot saves a SQLite file's schema, and compares it with the file it was saved to and with files that
// no compare reads.
func TestSchemaSnapshot(t *testing.T) {
	s, ctx, ids := toolSession(t)
	id := ids["saved"]
	conn, err := openConn(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	at := func(name string) string { return filepath.Join(dir, name) }
	save := func(path string, overwrite bool) (*dbselectv1.SaveSchemaSnapshotResponse, error) {
		return s.SaveSchemaSnapshot(ctx, dbselectv1.SaveSchemaSnapshotRequest_builder{ConnectionId: new(id), Schema: new(sqlite.Schema), Path: new(path), Overwrite: new(overwrite)}.Build())
	}
	compare := func(path string) *dbselectv1.CompareSchemasResponse {
		t.Helper()
		resp, err := s.CompareSchemas(ctx, dbselectv1.CompareSchemasRequest_builder{
			Snapshot: dbselectv1.SnapshotFile_builder{Path: new(path)}.Build(),
			Target:   dbselectv1.SchemaRef_builder{ConnectionId: new(id), Schema: new(sqlite.Schema)}.Build(),
		}.Build())
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	enginetest.Exec(t, conn.DB, "CREATE TABLE people (id INTEGER PRIMARY KEY, name TEXT NOT NULL)")
	first, err := save(at("app.schema.json"), false)
	if err != nil || first.GetUnchanged() || first.GetContents().GetTables() != 1 {
		t.Fatalf("saved %v, %v", first, err)
	}
	text, err := os.ReadFile(at("app.schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(text, []byte("notes")) {
		t.Errorf("the file names where the database is:\n%s", text)
	}
	if again, err := save(at("app.schema.json"), false); err != nil || !again.GetUnchanged() {
		t.Errorf("saved again: %v, %v", again, err)
	}
	if resp := compare(at("app.schema.json")); len(resp.GetDifferences()) != 0 || resp.GetFile().GetSnapshot().GetEngine() != "SQLite" {
		t.Errorf("compared with itself: %v", resp)
	}

	enginetest.Exec(t, conn.DB, "ALTER TABLE people ADD COLUMN born TEXT")
	if _, err := save(at("app.schema.json"), false); connect.CodeOf(err) != connect.CodeAlreadyExists {
		t.Errorf("saved over a file nobody chose: %v", err)
	}
	if now, err := os.ReadFile(at("app.schema.json")); err != nil || !bytes.Equal(now, text) {
		t.Errorf("the file changed, %v:\n%s", err, now)
	}
	if resp := compare(at("app.schema.json")); len(resp.GetDifferences()) != 1 || !resp.GetDifferences()[0].GetDestructive() {
		t.Errorf("compared with the schema before: %v", resp.GetDifferences())
	}
	if over, err := save(at("app.schema.json"), true); err != nil || over.GetUnchanged() {
		t.Errorf("saved over the file chosen: %v, %v", over, err)
	}
	if resp := compare(at("app.schema.json")); len(resp.GetDifferences()) != 0 {
		t.Errorf("compared with the file saved over: %v", resp.GetDifferences())
	}
	if left, err := filepath.Glob(at("*.part")); err != nil || len(left) != 0 {
		t.Errorf("left %q, %v", left, err)
	}
	if _, err := save("app.schema.json", false); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("saved to a path that is not whole: %v", err)
	}

	whole := string(text)
	for name, tt := range map[string]struct {
		text string
		kind dbselectv1.SchemaFileProblemKind
		want string
	}{
		"another engine":  {strings.Replace(whole, `"sqlite"`, `"postgresql"`, 1), dbselectv1.SchemaFileProblemKind_SCHEMA_FILE_PROBLEM_KIND_OTHER_ENGINE, "and the target is SQLite"},
		"an engine named": {strings.Replace(whole, `"sqlite"`, `"nosuchdb"`, 1), dbselectv1.SchemaFileProblemKind_SCHEMA_FILE_PROBLEM_KIND_OTHER_ENGINE, "nosuchdb"},
		"a newer format":  {strings.Replace(whole, `snapshot": 1`, `snapshot": 99`, 1), dbselectv1.SchemaFileProblemKind_SCHEMA_FILE_PROBLEM_KIND_NEWER, "format 99"},
		"cut short":       {whole[:len(whole)/2], dbselectv1.SchemaFileProblemKind_SCHEMA_FILE_PROBLEM_KIND_UNREADABLE, "cut short"},
		"nothing":         {"", dbselectv1.SchemaFileProblemKind_SCHEMA_FILE_PROBLEM_KIND_UNREADABLE, "cut short"},
	} {
		t.Run(name, func(t *testing.T) {
			if err := os.WriteFile(at("hostile.json"), []byte(tt.text), 0o600); err != nil {
				t.Fatal(err)
			}
			got := compare(at("hostile.json"))
			problem := got.GetFile().GetProblem()
			if problem.GetKind() != tt.kind || !strings.Contains(problem.GetMessage(), tt.want) || len(got.GetDifferences()) != 0 {
				t.Errorf("got %v", got)
			}
		})
	}
	large, err := os.Create(at("large.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(large.Truncate(snapshot.MaxSize*4), large.Close()); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{at("large.json"): "larger than 64 MB", dir: "it is not a file", at("gone.json"): "not there"} {
		if problem := compare(path).GetFile().GetProblem(); !strings.Contains(problem.GetMessage(), want) {
			t.Errorf("%s: %v", path, problem)
		}
	}
}
