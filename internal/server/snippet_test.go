package server

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/service"
)

func snippet(letters, sql string, engines ...dbselectv1.Engine) *dbselectv1.Snippet {
	return dbselectv1.Snippet_builder{Letters: proto.String(letters), Sql: proto.String(sql), Engines: engines}.Build()
}

// snippetLetters are each snippet's letters, in the file's order.
func (b *browser) snippetLetters(t *testing.T) string {
	t.Helper()
	resp, err := b.snippets.ListSnippets(t.Context(), &dbselectv1.ListSnippetsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, len(resp.GetSnippets()))
	for i, s := range resp.GetSnippets() {
		out[i] = s.GetLetters()
	}
	return strings.Join(out, " ")
}

// TestSnippets makes, changes, and deletes snippets through SnippetService.
func TestSnippets(t *testing.T) {
	s := start(t, sqliteConfig(newFile(t)))
	b := s.browser(t)
	create := func(sn *dbselectv1.Snippet) (*dbselectv1.Snippet, error) {
		resp, err := b.snippets.CreateSnippet(t.Context(), dbselectv1.CreateSnippetRequest_builder{Snippet: sn}.Build())
		return resp.GetSnippet(), err
	}
	update := func(sn *dbselectv1.Snippet) (*dbselectv1.Snippet, error) {
		resp, err := b.snippets.UpdateSnippet(t.Context(), dbselectv1.UpdateSnippetRequest_builder{Snippet: sn}.Build())
		return resp.GetSnippet(), err
	}
	remove := func(id string) error {
		_, err := b.snippets.DeleteSnippet(t.Context(), dbselectv1.DeleteSnippetRequest_builder{Id: proto.String(id)}.Build())
		return err
	}

	const sql = "SELECT ${columns}\nFROM ${table};\n"
	big, err := create(snippet(" big ", sql, dbselectv1.Engine_ENGINE_POSTGRESQL, dbselectv1.Engine_ENGINE_COCKROACHDB))
	if err != nil || big.GetId() == "" || big.GetLetters() != "big" || big.GetSql() != sql || len(big.GetEngines()) != 2 {
		t.Fatalf("create = %v, %v", big, err)
	}
	if _, err := create(snippet("late", "SELECT 1")); err != nil {
		t.Fatal(err)
	}
	if file := s.file(t); !strings.Contains(file, `"letters": "big"`) || !strings.Contains(file, `"cockroachdb"`) {
		t.Errorf("the config file:\n%s", file)
	}

	withID := func(id string, sn *dbselectv1.Snippet) *dbselectv1.Snippet {
		sn.SetId(id)
		return sn
	}
	refused := map[string]struct {
		call func() error
		want connect.Code
	}{
		"no letters": {
			call: func() error { _, err := create(snippet(" ", "SELECT 1")); return err },
			want: connect.CodeInvalidArgument,
		},
		"a space among the letters": {
			call: func() error { _, err := create(snippet("a b", "SELECT 1")); return err },
			want: connect.CodeInvalidArgument,
		},
		"letters another has, in another case": {
			call: func() error { _, err := create(snippet("BIG", "SELECT 1")); return err },
			want: connect.CodeInvalidArgument,
		},
		"no sql": {
			call: func() error { _, err := create(snippet("empty", " ")); return err },
			want: connect.CodeInvalidArgument,
		},
		"an engine that is not named": {
			call: func() error {
				_, err := create(snippet("any", "SELECT 1", dbselectv1.Engine_ENGINE_UNSPECIFIED))
				return err
			},
			want: connect.CodeInvalidArgument,
		},
		"nothing at all": {
			call: func() error { _, err := create(nil); return err },
			want: connect.CodeInvalidArgument,
		},
		"an update to another's letters": {
			call: func() error { _, err := update(withID(big.GetId(), snippet("Late", "SELECT 1"))); return err },
			want: connect.CodeInvalidArgument,
		},
		"an update of an id that is not saved": {
			call: func() error { _, err := update(withID("missing", snippet("ghost", "SELECT 1"))); return err },
			want: connect.CodeNotFound,
		},
		"a delete of an id that is not saved": {
			call: func() error { return remove("missing") },
			want: connect.CodeNotFound,
		},
	}
	for name, tt := range refused {
		t.Run(name, func(t *testing.T) {
			wantCode(t, tt.call(), tt.want)
		})
	}
	if got := b.snippetLetters(t); got != "big late" {
		t.Fatalf("a refused call changed the snippets: %s", got)
	}

	big.SetLetters("BIG")
	big.SetName(" Big orders ")
	big.SetEngines(nil)
	got, err := update(big)
	if err != nil || got.GetId() != big.GetId() || got.GetLetters() != "BIG" || got.GetName() != "Big orders" || len(got.GetEngines()) != 0 {
		t.Fatalf("update = %v, %v", got, err)
	}
	if err := remove(big.GetId()); err != nil {
		t.Fatal(err)
	}
	if got := b.snippetLetters(t); got != "late" {
		t.Errorf("after the delete: %s", got)
	}
}

// TestSnippetsAreNotLogged holds what a customer writes in a snippet out of the log, a refusal's words included.
func TestSnippetsAreNotLogged(t *testing.T) {
	s := start(t, sqliteConfig(newFile(t)))
	var log bytes.Buffer
	snippets := service.NewSnippet(s.store, slog.New(slog.NewTextHandler(&log, nil)))
	words := func() *dbselectv1.Snippet {
		sn := snippet("payroll", "SELECT salary FROM staff")
		sn.SetName("Wages")
		return sn
	}
	resp, err := snippets.CreateSnippet(t.Context(), dbselectv1.CreateSnippetRequest_builder{Snippet: words()}.Build())
	if err != nil {
		t.Fatal(err)
	}
	_, twice := snippets.CreateSnippet(t.Context(), dbselectv1.CreateSnippetRequest_builder{Snippet: words()}.Build())
	wantCode(t, twice, connect.CodeInvalidArgument)
	if _, err := snippets.UpdateSnippet(t.Context(), dbselectv1.UpdateSnippetRequest_builder{Snippet: resp.GetSnippet()}.Build()); err != nil {
		t.Fatal(err)
	}
	if _, err := snippets.DeleteSnippet(t.Context(), dbselectv1.DeleteSnippetRequest_builder{Id: proto.String(resp.GetSnippet().GetId())}.Build()); err != nil {
		t.Fatal(err)
	}
	for _, said := range []string{log.String(), twice.Error()} {
		for _, word := range []string{"payroll", "salary", "Wages"} {
			if strings.Contains(said, word) {
				t.Errorf("%q is in %q", word, said)
			}
		}
	}
	if !strings.Contains(log.String(), "snippet created") {
		t.Errorf("log = %q", log.String())
	}
}

// TestSnippetsTransfer exports snippets when they are chosen, and imports them in place of those with their letters.
func TestSnippetsTransfer(t *testing.T) {
	create := func(b *browser, sn *dbselectv1.Snippet) {
		t.Helper()
		if _, err := b.snippets.CreateSnippet(t.Context(), dbselectv1.CreateSnippetRequest_builder{Snippet: sn}.Build()); err != nil {
			t.Fatal(err)
		}
	}
	source := start(t, sqliteConfig(newFile(t))).browser(t)
	create(source, snippet("big", "SELECT 1"))
	create(source, snippet("late", "SELECT 2"))
	export := func(req *dbselectv1.ExportConfigRequest) string {
		t.Helper()
		resp, err := source.configs.ExportConfig(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		return resp.GetJson()
	}
	if plain := export(dbselectv1.ExportConfigRequest_builder{Settings: proto.Bool(true)}.Build()); strings.Contains(plain, `"snippets"`) {
		t.Errorf("an export without snippets:\n%s", plain)
	}
	whole := export(dbselectv1.ExportConfigRequest_builder{Snippets: proto.Bool(true)}.Build())

	target := start(t, sqliteConfig(newFile(t))).browser(t)
	create(target, snippet("LATE", "SELECT 3"))
	create(target, snippet("mine", "SELECT 4"))
	preview, err := target.configs.PreviewImport(t.Context(), dbselectv1.PreviewImportRequest_builder{Json: proto.String(whole)}.Build())
	if err != nil || preview.GetSnippetCount() != 2 {
		t.Fatalf("preview = %v, %v", preview, err)
	}
	importing := func(chosen bool) {
		t.Helper()
		if _, err := target.configs.ImportConfig(t.Context(), dbselectv1.ImportConfigRequest_builder{Json: proto.String(whole), Snippets: proto.Bool(chosen)}.Build()); err != nil {
			t.Fatal(err)
		}
	}
	importing(false)
	if got := target.snippetLetters(t); got != "LATE mine" {
		t.Errorf("snippets that were not chosen were imported: %s", got)
	}
	importing(true)
	importing(true)
	if got := target.snippetLetters(t); got != "late mine big" {
		t.Errorf("snippets after importing twice: %s", got)
	}
}
