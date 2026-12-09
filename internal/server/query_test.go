package server

import (
	"strings"
	"testing"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

func savedQuery(name, connection, sql string) *dbselectv1.SavedQuery {
	return dbselectv1.SavedQuery_builder{Name: proto.String(name), Connection: proto.String(connection), Sql: proto.String(sql)}.Build()
}

// savedQueries names each saved query as connection/name, in the file's order.
func (b *browser) savedQueries(t *testing.T) string {
	t.Helper()
	resp, err := b.queries.ListSavedQueries(t.Context(), &dbselectv1.ListSavedQueriesRequest{})
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, len(resp.GetSavedQueries()))
	for i, q := range resp.GetSavedQueries() {
		out[i] = q.GetConnection() + "/" + q.GetName()
	}
	return strings.Join(out, " ")
}

// TestSavedQueries makes, changes, and deletes saved queries through SavedQueryService, and follows a connection's
// rename and delete.
func TestSavedQueries(t *testing.T) {
	s := start(t, sqliteConfig(newFile(t)))
	b := s.browser(t)
	create := func(q *dbselectv1.SavedQuery) (*dbselectv1.SavedQuery, error) {
		resp, err := b.queries.CreateSavedQuery(t.Context(), dbselectv1.CreateSavedQueryRequest_builder{SavedQuery: q}.Build())
		return resp.GetSavedQuery(), err
	}
	update := func(q *dbselectv1.SavedQuery) (*dbselectv1.SavedQuery, error) {
		resp, err := b.queries.UpdateSavedQuery(t.Context(), dbselectv1.UpdateSavedQueryRequest_builder{SavedQuery: q}.Build())
		return resp.GetSavedQuery(), err
	}

	scores, err := create(savedQuery("Scores", "notes", "SELECT * FROM scores"))
	if err != nil || scores.GetId() == "" || scores.GetSql() != "SELECT * FROM scores" {
		t.Fatalf("create = %v, %v", scores, err)
	}
	if _, err := create(savedQuery("The time", "", "SELECT CURRENT_TIMESTAMP")); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(s.file(t), `"savedQueries"`) || !strings.Contains(s.file(t), `"name": "The time"`) {
		t.Errorf("the config file:\n%s", s.file(t))
	}

	refused := map[string]struct {
		call func() error
		want connect.Code
	}{
		"no name": {
			call: func() error { _, err := create(savedQuery(" ", "notes", "SELECT 1")); return err },
			want: connect.CodeInvalidArgument,
		},
		"no sql": {
			call: func() error { _, err := create(savedQuery("Empty", "notes", "")); return err },
			want: connect.CodeInvalidArgument,
		},
		"a connection that is not saved": {
			call: func() error { _, err := create(savedQuery("Lost", "gone", "SELECT 1")); return err },
			want: connect.CodeInvalidArgument,
		},
		"an update of an id that is not saved": {
			call: func() error {
				q := savedQuery("Ghost", "notes", "SELECT 1")
				q.SetId("missing")
				_, err := update(q)
				return err
			},
			want: connect.CodeNotFound,
		},
		"a delete of an id that is not saved": {
			call: func() error {
				_, err := b.queries.DeleteSavedQuery(t.Context(), dbselectv1.DeleteSavedQueryRequest_builder{Id: proto.String("missing")}.Build())
				return err
			},
			want: connect.CodeNotFound,
		},
	}
	for name, tt := range refused {
		t.Run(name, func(t *testing.T) {
			wantCode(t, tt.call(), tt.want)
		})
	}
	if got := b.savedQueries(t); got != "notes/Scores /The time" {
		t.Fatalf("a refused call changed the saved queries: %s", got)
	}

	t.Run("an update renames, rewrites, and moves one to every connection", func(t *testing.T) {
		scores.SetName("Top scores")
		scores.SetSql("SELECT * FROM scores ORDER BY score DESC")
		scores.SetConnection("")
		got, err := update(scores)
		if err != nil || got.GetId() != scores.GetId() || got.GetName() != "Top scores" {
			t.Fatalf("update = %v, %v", got, err)
		}
		if got := b.savedQueries(t); got != "/Top scores /The time" {
			t.Errorf("saved queries = %s", got)
		}
		scores.SetConnection("notes")
		if _, err := update(scores); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("a rename takes a connection's saved queries along, and a delete takes them away", func(t *testing.T) {
		renamed := savedFile("journal", s.store.Config().Connections[0].File)
		if _, err := b.configs.UpdateSavedConnection(t.Context(), dbselectv1.UpdateSavedConnectionRequest_builder{Name: proto.String("notes"), Connection: renamed}.Build()); err != nil {
			t.Fatal(err)
		}
		if got := b.savedQueries(t); got != "journal/Top scores /The time" {
			t.Errorf("after the rename: %s", got)
		}
		if _, err := b.configs.DeleteSavedConnection(t.Context(), dbselectv1.DeleteSavedConnectionRequest_builder{Name: proto.String("journal")}.Build()); err != nil {
			t.Fatal(err)
		}
		if got := b.savedQueries(t); got != "/The time" {
			t.Errorf("after the delete: %s", got)
		}
	})

	t.Run("a delete", func(t *testing.T) {
		resp, err := b.queries.ListSavedQueries(t.Context(), &dbselectv1.ListSavedQueriesRequest{})
		if err != nil {
			t.Fatal(err)
		}
		id := resp.GetSavedQueries()[0].GetId()
		if _, err := b.queries.DeleteSavedQuery(t.Context(), dbselectv1.DeleteSavedQueryRequest_builder{Id: proto.String(id)}.Build()); err != nil {
			t.Fatal(err)
		}
		if got := b.savedQueries(t); got != "" || strings.Contains(s.file(t), "savedQueries") {
			t.Errorf("after the delete: %q\n%s", got, s.file(t))
		}
	})
}

// TestSavedQueriesTransfer exports a connection's saved queries and every connection's, and imports them where
// their connection is saved.
func TestSavedQueriesTransfer(t *testing.T) {
	source := start(t, sqliteConfig(newFile(t))).browser(t)
	for _, q := range []*dbselectv1.SavedQuery{
		savedQuery("Scores", "notes", "SELECT * FROM scores"),
		savedQuery("Locked", "notes-locked", "SELECT 1"),
		savedQuery("The time", "", "SELECT CURRENT_TIMESTAMP"),
	} {
		if _, err := source.queries.CreateSavedQuery(t.Context(), dbselectv1.CreateSavedQueryRequest_builder{SavedQuery: q}.Build()); err != nil {
			t.Fatal(err)
		}
	}
	export := func(req *dbselectv1.ExportConfigRequest) string {
		t.Helper()
		resp, err := source.configs.ExportConfig(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		return resp.GetJson()
	}
	if plain := export(dbselectv1.ExportConfigRequest_builder{Connections: []string{"notes"}}.Build()); strings.Contains(plain, "savedQueries") {
		t.Errorf("an export without saved queries:\n%s", plain)
	}
	whole := export(dbselectv1.ExportConfigRequest_builder{Connections: []string{"notes"}, SavedQueries: proto.Bool(true)}.Build())
	if !strings.Contains(whole, `"name": "Scores"`) || !strings.Contains(whole, `"name": "The time"`) || strings.Contains(whole, "Locked") {
		t.Fatalf("an export with saved queries:\n%s", whole)
	}

	target := start(t, sqliteConfig(newFile(t))).browser(t)
	preview, err := target.configs.PreviewImport(t.Context(), dbselectv1.PreviewImportRequest_builder{Json: proto.String(whole)}.Build())
	if err != nil || preview.GetSavedQueryCount() != 2 {
		t.Fatalf("preview = %v, %v", preview, err)
	}
	if _, err := target.configs.ImportConfig(t.Context(), dbselectv1.ImportConfigRequest_builder{Json: proto.String(whole), Connections: []string{"notes"}}.Build()); err != nil {
		t.Fatal(err)
	}
	if got := target.savedQueries(t); got != "" {
		t.Errorf("saved queries that were not chosen were imported: %s", got)
	}
	for range 2 {
		if _, err := target.configs.ImportConfig(t.Context(), dbselectv1.ImportConfigRequest_builder{Json: proto.String(whole), SavedQueries: proto.Bool(true)}.Build()); err != nil {
			t.Fatal(err)
		}
	}
	if got := target.savedQueries(t); got != "notes/Scores /The time" {
		t.Errorf("saved queries after importing twice: %s", got)
	}
}
