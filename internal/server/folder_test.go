package server

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
	"github.com/MicahParks/dbselect/internal/engine/sqlite"
)

func putFile(t *testing.T, root, name, text string) {
	t.Helper()
	file := filepath.Join(root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func setFolder(t *testing.T, b *browser, root string) *dbselectv1.Folder {
	t.Helper()
	resp, err := b.folders.SetFolder(t.Context(), dbselectv1.SetFolderRequest_builder{Path: proto.String(root)}.Build())
	if err != nil {
		t.Fatal(err)
	}
	return resp.GetFolder()
}

// TestFolder moves what is saved into a folder and back through the services, saves over a file only as it was read,
// and keeps the list from taking a missing folder's queries for deleted ones.
func TestFolder(t *testing.T) {
	_, b, _ := seeded(t)
	ctx := t.Context()
	root := filepath.Join(t.TempDir(), "work")
	_, err := b.folders.SetFolder(ctx, dbselectv1.SetFolderRequest_builder{Path: proto.String(root)}.Build())
	wantCode(t, err, connect.CodeInvalidArgument)
	if _, err := b.folders.SetFolder(ctx, dbselectv1.SetFolderRequest_builder{Path: proto.String(root), Create: proto.Bool(true)}.Build()); err != nil {
		t.Fatal(err)
	}
	if _, err := b.queries.CreateSavedQuery(ctx, dbselectv1.CreateSavedQueryRequest_builder{SavedQuery: savedQuery("People", "notes", "SELECT 1")}.Build()); err != nil {
		t.Fatal(err)
	}
	plan, err := b.folders.PlanMoveToFolder(ctx, &dbselectv1.PlanMoveToFolderRequest{})
	if err != nil || len(plan.GetItems()) != 1 || plan.GetItems()[0].GetPath() != "queries/people.sql" {
		t.Fatalf("plan = %v, %v", plan, err)
	}
	moved, err := b.folders.MoveToFolder(ctx, dbselectv1.MoveToFolderRequest_builder{Kinds: map[string]string{"notes": "people"}}.Build())
	if err != nil || moved.GetMovedCount() != 1 || moved.GetLeftCount() != 0 {
		t.Fatalf("moved = %v, %v", moved, err)
	}
	conns, err := b.configs.ListSavedConnections(ctx, &dbselectv1.ListSavedConnectionsRequest{})
	if err != nil || conns.GetConnections()[0].GetKind() != "people" {
		t.Errorf("connections = %v, %v", conns, err)
	}

	listed := func() *dbselectv1.ListSavedQueriesResponse {
		t.Helper()
		resp, err := b.queries.ListSavedQueries(ctx, &dbselectv1.ListSavedQueriesRequest{})
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	q := listed().GetSavedQueries()[0]
	if q.GetId() != "queries/people.sql" || q.GetConnection() != "" || !slices.Contains(q.GetFile().GetConnections(), "notes") {
		t.Errorf("query = %v", q)
	}
	putFile(t, root, "queries/people.sql", "SELECT 2\n")
	q.SetSql("SELECT 3")
	_, err = b.queries.UpdateSavedQuery(ctx, dbselectv1.UpdateSavedQueryRequest_builder{SavedQuery: q}.Build())
	wantCode(t, err, connect.CodeAborted)
	_, err = b.queries.DeleteSavedQuery(ctx, dbselectv1.DeleteSavedQueryRequest_builder{Id: proto.String(q.GetId()), Revision: proto.String(q.GetFile().GetRevision())}.Build())
	wantCode(t, err, connect.CodeAborted)

	if err := os.Rename(root, root+"-away"); err != nil {
		t.Fatal(err)
	}
	if resp := listed(); !resp.GetFolderMissing() || len(resp.GetSavedQueries()) != 0 {
		t.Errorf("a missing folder's list = %v", resp)
	}
	place := dbselectv1.CreateSavedQueryRequest_builder{SavedQuery: savedQuery("New", "", "SELECT 1"), Place: &dbselectv1.FilePlace{}}.Build()
	_, err = b.queries.CreateSavedQuery(ctx, place)
	wantCode(t, err, connect.CodeFailedPrecondition)
	if err := os.Rename(root+"-away", root); err != nil {
		t.Fatal(err)
	}

	back, err := b.folders.MoveToConfig(ctx, &dbselectv1.MoveToConfigRequest{})
	if err != nil || back.GetMovedCount() != 1 {
		t.Fatalf("moved back = %v, %v", back, err)
	}
	if resp := listed(); len(resp.GetSavedQueries()) != 1 || resp.GetSavedQueries()[0].HasFile() || resp.GetSavedQueries()[0].GetSql() != "SELECT 2" {
		t.Errorf("after moving back, the list = %v", resp)
	}
}

// An edit of a connection that says nothing of its kind would take the kind away: the form sends what it was given.
func TestKindIsKept(t *testing.T) {
	_, b, _ := seeded(t)
	ctx := t.Context()
	if _, err := b.folders.SetConnectionKind(ctx, dbselectv1.SetConnectionKindRequest_builder{Connection: proto.String("notes"), Kind: proto.String("people")}.Build()); err != nil {
		t.Fatal(err)
	}
	got, err := b.configs.GetSavedConnection(ctx, dbselectv1.GetSavedConnectionRequest_builder{Name: proto.String("notes")}.Build())
	if err != nil || got.GetConnection().GetKind() != "people" {
		t.Fatalf("connection = %v, %v", got, err)
	}
	kept, err := b.configs.UpdateSavedConnection(ctx, dbselectv1.UpdateSavedConnectionRequest_builder{Name: proto.String("notes"), Connection: got.GetConnection()}.Build())
	if err != nil || kept.GetConnection().GetKind() != "people" {
		t.Errorf("after an edit = %v, %v", kept, err)
	}
	_, err = b.folders.SetConnectionKind(ctx, dbselectv1.SetConnectionKindRequest_builder{Connection: proto.String("notes"), Kind: proto.String("db.example.com")}.Build())
	wantCode(t, err, connect.CodeInvalidArgument)
}

// TestRunFolderChart runs a file's chart only as the screen read it, only on a connection it is for, and never where
// it may write, on a database that cannot hold it to reading, whatever the connection asks.
func TestRunFolderChart(t *testing.T) {
	file := newFile(t)
	cfg := markedConfig(file)
	i := slices.IndexFunc(cfg.Connections, func(c config.Connection) bool { return c.Name == "notes" })
	cfg.Connections[i].Kind = "people"
	s := startWith(t, cfg, engine.Drivers{dbselectv1.Engine_ENGINE_SQLITE: enginetest.Bare{Driver: sqlite.Driver{}}})
	b := s.browser(t)
	ctx := t.Context()
	plain := b.connect(t, saved("notes")).GetId()
	if got, err := b.execute(ctx, query(plain, seedSQL)); err != nil || strings.Contains(got.kinds(), "failed") {
		t.Fatalf("seed: %v: %v", err, got)
	}
	guarded := b.connect(t, saved("notes-guarded")).GetId()
	before := scoresOf(t, b, plain)
	root := t.TempDir()
	put := func(name, sql string) {
		putFile(t, root, "charts/"+name+".json", `{"dbselect": 1, "title": "`+name+`", "kind": "people", "sql": "`+sql+`", "type": "bar", "x": "name", "y": ["score"]}`)
	}
	put("reads", "SELECT name, score FROM people")
	put("writes", "UPDATE people SET score = 0")
	putFile(t, root, "charts/broken.json", "{")
	setFolder(t, b, root)
	revision := func(id string) string {
		t.Helper()
		got, err := b.charts.GetChart(ctx, dbselectv1.GetChartRequest_builder{Id: proto.String(id)}.Build())
		if err != nil {
			t.Fatal(err)
		}
		return got.GetChart().GetFile().GetRevision()
	}
	run := func(id, connection, revision string) error {
		_, err := b.charts.RunChart(ctx, dbselectv1.RunChartRequest_builder{Id: proto.String(id), ConnectionId: proto.String(connection), Revision: proto.String(revision)}.Build())
		return err
	}
	if err := run("charts/reads.json", plain, revision("charts/reads.json")); err != nil {
		t.Errorf("a chart that reads: %v", err)
	}
	wantCode(t, run("charts/reads.json", guarded, revision("charts/reads.json")), connect.CodeFailedPrecondition)
	wantCode(t, run("charts/broken.json", plain, revision("charts/broken.json")), connect.CodeFailedPrecondition)
	wantCode(t, run("charts/writes.json", plain, revision("charts/writes.json")), connect.CodeFailedPrecondition)
	if got := scoresOf(t, b, plain); got != before {
		t.Errorf("the refused chart wrote: scores %s, were %s", got, before)
	}
	read := revision("charts/reads.json")
	put("reads", "SELECT name, score FROM people LIMIT 1")
	wantCode(t, run("charts/reads.json", plain, read), connect.CodeAborted)
	wantCode(t, run("charts/reads.json", plain, ""), connect.CodeAborted)
}
