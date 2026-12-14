package server

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connectproto"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
	"github.com/MicahParks/dbselect/internal/engine/sqlite"
)

const markColor = "#d92d20"

// markedConfig is sqliteConfig with notes saved once more as notes-guarded: colored, and confirming writes.
func markedConfig(file string) config.Config {
	cfg := sqliteConfig(file)
	cfg.Connections = append(cfg.Connections, config.Connection{Name: "notes-guarded", Engine: "sqlite", File: file, Color: markColor, ConfirmWrites: true})
	return cfg
}

// writesToConfirm are the statements a refused run names for the client to show before it asks again.
func writesToConfirm(t *testing.T, err error) []string {
	t.Helper()
	wantCode(t, err, connect.CodeFailedPrecondition)
	var cerr *connect.Error
	if !errors.As(err, &cerr) {
		t.Fatalf("err = %v, not a connect error", err)
	}
	for _, detail := range cerr.Details() {
		msg, err := connectproto.UnmarshalErrorDetail(detail)
		if err != nil {
			t.Fatal(err)
		}
		if writes, ok := msg.(*dbselectv1.WritesNeedConfirming); ok {
			var out []string
			for _, s := range writes.GetStatements() {
				out = append(out, s.GetSql())
			}
			return out
		}
	}
	t.Fatalf("%v carries no WritesNeedConfirming", err)
	return nil
}

func scoresOf(t *testing.T, b *browser, id string) string {
	t.Helper()
	got, err := b.execute(t.Context(), query(id, "SELECT group_concat(score, ' ') FROM (SELECT score FROM people ORDER BY id)"))
	if err != nil || got.kinds() != "started columns rows done finished" {
		t.Fatalf("scores: %v: %v", err, got)
	}
	return got[2].GetRows().GetRows()[0].GetCells()[0].GetText()
}

func TestConfirmWrites(t *testing.T) {
	file := newFile(t)
	s := start(t, markedConfig(file))
	b := s.browser(t)
	ctx := t.Context()
	if got, err := b.execute(ctx, query(b.connect(t, saved("notes")).GetId(), seedSQL)); err != nil || strings.Contains(got.kinds(), "failed") {
		t.Fatalf("seeding: %v: %v", err, got)
	}
	guarded := b.connect(t, saved("notes-guarded"))
	if guarded.GetColor() != markColor || !guarded.GetConfirmWrites() || guarded.GetReadOnly() {
		t.Fatalf("the open connection = %v", guarded)
	}
	id := guarded.GetId()
	const before = "9 8 7 3 5"
	const run = "SELECT name FROM people WHERE id = 1;\nUPDATE people SET score = 0 WHERE id = 1;\n-- then\nDELETE FROM people WHERE id = 5;\nEXPLAIN QUERY PLAN DELETE FROM people"

	t.Run("a run with a write is refused whole, naming the writes", func(t *testing.T) {
		got, err := b.execute(ctx, query(id, run))
		if writes := writesToConfirm(t, err); !slices.Equal(writes, []string{"UPDATE people SET score = 0 WHERE id = 1", "-- then\nDELETE FROM people WHERE id = 5"}) {
			t.Errorf("writes = %q", writes)
		}
		if len(got) != 0 {
			t.Errorf("a refused run sent %s", got.kinds())
		}
		if after := scoresOf(t, b, id); after != before {
			t.Errorf("scores = %s after a refused run", after)
		}
	})
	t.Run("where each write is in the text", func(t *testing.T) {
		_, err := b.execute(ctx, query(id, "SELECT 1;\nDELETE FROM people WHERE id = 99"))
		var cerr *connect.Error
		if !errors.As(err, &cerr) || len(cerr.Details()) != 1 {
			t.Fatalf("err = %v", err)
		}
		msg, err := connectproto.UnmarshalErrorDetail(cerr.Details()[0])
		if err != nil {
			t.Fatal(err)
		}
		stmts := msg.(*dbselectv1.WritesNeedConfirming).GetStatements()
		if len(stmts) != 1 || stmts[0].GetOffset() != 10 || stmts[0].GetLength() != 32 {
			t.Errorf("statements = %v", stmts)
		}
	})
	t.Run("reads run unasked", func(t *testing.T) {
		got, err := b.execute(ctx, query(id, "SELECT 1;\nWITH top AS (SELECT name FROM people LIMIT 1) SELECT * FROM top;\nEXPLAIN QUERY PLAN DELETE FROM people"))
		if err != nil || strings.Contains(got.kinds(), "failed") {
			t.Errorf("reads: %v: %v", err, got)
		}
	})
	t.Run("the statement at the cursor alone is asked about", func(t *testing.T) {
		read := query(id, run)
		read.SetCursor(3)
		if got, err := b.execute(ctx, read); err != nil || got.kinds() != "started columns rows done finished" {
			t.Errorf("a read at the cursor: %v: %v", err, got)
		}
		write := query(id, run)
		write.SetCursor(45)
		_, err := b.execute(ctx, write)
		if writes := writesToConfirm(t, err); !slices.Equal(writes, []string{"UPDATE people SET score = 0 WHERE id = 1"}) {
			t.Errorf("writes = %q", writes)
		}
	})
	t.Run("a plan alone asks nothing, and a measured one asks", func(t *testing.T) {
		plan := query(id, "DELETE FROM people")
		plan.SetExplain(dbselectv1.ExplainMode_EXPLAIN_MODE_PLAN)
		if got, err := b.execute(ctx, plan); err != nil || strings.Contains(got.kinds(), "failed") {
			t.Errorf("a plan: %v: %v", err, got)
		}
		measured := query(id, "DELETE FROM people")
		measured.SetExplain(dbselectv1.ExplainMode_EXPLAIN_MODE_ANALYZE)
		_, err := b.execute(ctx, measured)
		if writes := writesToConfirm(t, err); len(writes) != 1 {
			t.Errorf("writes = %q", writes)
		}
		if after := scoresOf(t, b, id); after != before {
			t.Errorf("scores = %s after plans", after)
		}
	})
	t.Run("the same run, confirmed", func(t *testing.T) {
		confirmed := query(id, run)
		confirmed.SetWritesConfirmed(true)
		got, err := b.execute(ctx, confirmed)
		if err != nil || got.kinds() != "started columns rows done started done started done started columns done finished" {
			t.Fatalf("confirmed: %v: %v", err, got)
		}
		if after := scoresOf(t, b, id); after != "0 8 7 3" {
			t.Errorf("scores = %s after the confirmed run", after)
		}
	})
	t.Run("a connection that does not confirm runs unasked", func(t *testing.T) {
		plain := b.connect(t, saved("notes"))
		if plain.GetColor() != "" || plain.GetConfirmWrites() {
			t.Fatalf("the open connection = %v", plain)
		}
		if got, err := b.execute(ctx, query(plain.GetId(), "UPDATE people SET score = 1 WHERE id = 1")); err != nil || got.kinds() != "started done finished" {
			t.Errorf("a write: %v: %v", err, got)
		}
	})
}

func TestConnectOnceMarks(t *testing.T) {
	file := newFile(t)
	s := start(t, markedConfig(file))
	b := s.browser(t)
	tests := map[string]struct {
		req         *dbselectv1.ConnectRequest
		wantCode    connect.Code
		wantColor   string
		wantConfirm bool
	}{
		"a color and a confirm":        {req: dbselectv1.ConnectRequest_builder{Fields: byFile(file).GetFields(), Color: proto.String(" #D92D20 "), ConfirmWrites: proto.Bool(true)}.Build(), wantColor: markColor, wantConfirm: true},
		"a color alone, by URL":        {req: dbselectv1.ConnectRequest_builder{Url: proto.String("sqlite://" + file), Color: proto.String("#16a34a")}.Build(), wantColor: "#16a34a"},
		"neither":                      {req: byFile(file)},
		"a color that is not one":      {req: dbselectv1.ConnectRequest_builder{Fields: byFile(file).GetFields(), Color: proto.String("red")}.Build(), wantCode: connect.CodeInvalidArgument},
		"a saved connection keeps its": {req: dbselectv1.ConnectRequest_builder{SavedName: proto.String("notes-guarded"), Color: proto.String("#16a34a"), ConfirmWrites: proto.Bool(false)}.Build(), wantColor: markColor, wantConfirm: true},
		"a saved one without takes none": {
			req: dbselectv1.ConnectRequest_builder{SavedName: proto.String("notes"), Color: proto.String("#16a34a"), ConfirmWrites: proto.Bool(true)}.Build(),
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			resp, err := b.db.Connect(t.Context(), tt.req)
			if tt.wantCode != 0 {
				wantCode(t, err, tt.wantCode)
				if !strings.Contains(err.Error(), "#rrggbb") {
					t.Errorf("err = %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			c := resp.GetConnection()
			if c.GetColor() != tt.wantColor || c.GetConfirmWrites() != tt.wantConfirm {
				t.Fatalf("connection = %v", c)
			}
			_, err = b.execute(t.Context(), query(c.GetId(), "CREATE TABLE IF NOT EXISTS once (v TEXT)"))
			if tt.wantConfirm {
				writesToConfirm(t, err)
			} else if err != nil {
				t.Errorf("a write: %v", err)
			}
		})
	}
	session, err := b.db.GetSession(t.Context(), &dbselectv1.GetSessionRequest{})
	if err != nil {
		t.Fatal(err)
	}
	var colors []string
	for _, c := range session.GetConnections() {
		colors = append(colors, c.GetColor())
	}
	slices.Sort(colors)
	if !slices.Equal(colors, []string{"", "", "#16a34a", markColor, markColor}) {
		t.Errorf("the session's connections are colored %q", colors)
	}
}

// A chart is drawn unasked, so where the database cannot refuse a write, a connection that confirms writes runs
// no chart whose statement may write.
func TestConfirmWritesChart(t *testing.T) {
	file := newFile(t)
	s := startWith(t, markedConfig(file), engine.Drivers{dbselectv1.Engine_ENGINE_SQLITE: enginetest.Bare{Driver: sqlite.Driver{}}})
	b := s.browser(t)
	ctx := t.Context()
	plain := b.connect(t, saved("notes")).GetId()
	if got, err := b.execute(ctx, query(plain, seedSQL)); err != nil || strings.Contains(got.kinds(), "failed") {
		t.Fatalf("seed: %v: %v", err, got)
	}
	guarded := b.connect(t, saved("notes-guarded")).GetId()
	before := scoresOf(t, b, plain)
	run := func(t *testing.T, connection, id, sql string) (*dbselectv1.RunChartResponse, error) {
		t.Helper()
		c := scores(connection, true)
		c.SetSql(sql)
		made, err := b.charts.CreateChart(ctx, dbselectv1.CreateChartRequest_builder{Chart: c}.Build())
		if err != nil {
			t.Fatal(err)
		}
		return b.charts.RunChart(ctx, dbselectv1.RunChartRequest_builder{Id: proto.String(made.GetChart().GetId()), ConnectionId: proto.String(id)}.Build())
	}

	_, err := run(t, "notes-guarded", guarded, "UPDATE people SET score = 0")
	wantCode(t, err, connect.CodeFailedPrecondition)
	if !strings.Contains(err.Error(), "a chart is drawn unasked") {
		t.Errorf("the refusal says %q", err)
	}
	if got := scoresOf(t, b, plain); got != before {
		t.Errorf("the refused chart wrote: scores %s, were %s", got, before)
	}
	if got, err := run(t, "notes-guarded", guarded, "SELECT name, score FROM people ORDER BY id"); err != nil || len(got.GetResult().GetRows()) == 0 {
		t.Errorf("a chart that reads = %v, %v", got, err)
	}
	// A connection that asks nothing runs the chart as the editor would.
	if _, err := run(t, "notes", plain, "UPDATE people SET score = 0"); err != nil {
		t.Errorf("an unmarked connection's chart: %v", err)
	}
	if got := scoresOf(t, b, plain); got == before {
		t.Errorf("an unmarked connection's chart wrote nothing: scores %s", got)
	}
}

// listed is SQLite whose databases open another: the same file again.
type listed struct{ engine.Driver }

func (l listed) Open(ctx context.Context, p engine.Params) (engine.DB, error) {
	db, err := l.Driver.Open(ctx, p)
	if err != nil {
		return nil, err
	}
	return listedDB{DB: db, again: func(ctx context.Context) (engine.DB, error) { return l.Open(ctx, p) }}, nil
}

type listedDB struct {
	engine.DB
	again func(ctx context.Context) (engine.DB, error)
}

func (d listedDB) Databases(context.Context) ([]*dbselectv1.Database, error) {
	return nil, nil
}

func (d listedDB) Clone(ctx context.Context, _ string) (engine.DB, error) {
	return d.again(ctx)
}

// Another database of a marked connection's server opens marked as it is, saved or not.
func TestCloneKeepsMarks(t *testing.T) {
	file := newFile(t)
	s := startWith(t, markedConfig(file), engine.Drivers{dbselectv1.Engine_ENGINE_SQLITE: listed{sqlite.Driver{}}})
	b := s.browser(t)
	tests := map[string]struct {
		req         *dbselectv1.ConnectRequest
		wantColor   string
		wantConfirm bool
	}{
		"a saved connection's": {req: saved("notes-guarded"), wantColor: markColor, wantConfirm: true},
		"a Connect once's":     {req: dbselectv1.ConnectRequest_builder{Fields: byFile(file).GetFields(), Color: proto.String("#16a34a"), ConfirmWrites: proto.Bool(true)}.Build(), wantColor: "#16a34a", wantConfirm: true},
		"an unmarked one's":    {req: saved("notes")},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			base := b.connect(t, tt.req)
			clone := b.connect(t, dbselectv1.ConnectRequest_builder{
				Clone:         dbselectv1.CloneSource_builder{ConnectionId: proto.String(base.GetId()), Database: proto.String("other")}.Build(),
				Color:         proto.String("#2563eb"),
				ConfirmWrites: proto.Bool(!tt.wantConfirm),
			}.Build())
			if clone.GetId() == base.GetId() || clone.GetColor() != tt.wantColor || clone.GetConfirmWrites() != tt.wantConfirm {
				t.Fatalf("the clone = %v", clone)
			}
			_, err := b.execute(t.Context(), query(clone.GetId(), "CREATE TABLE IF NOT EXISTS cloned (v TEXT)"))
			if tt.wantConfirm {
				writesToConfirm(t, err)
			} else if err != nil {
				t.Errorf("a write: %v", err)
			}
		})
	}
}

func TestSavedMarks(t *testing.T) {
	file := newFile(t)
	s := start(t, markedConfig(file))
	b := s.browser(t)
	ctx := t.Context()
	fileHolds := func(t *testing.T, want bool, texts ...string) {
		t.Helper()
		data, err := os.ReadFile(s.store.Path())
		if err != nil {
			t.Fatal(err)
		}
		for _, text := range texts {
			if strings.Contains(string(data), text) != want {
				t.Errorf("the config file holds %s: %v, want %v:\n%s", text, !want, want, data)
			}
		}
	}

	list := b.saved(t)
	if savedNames(list) != "notes notes-locked remote notes-guarded" {
		t.Fatalf("saved = %v", list)
	}
	if guarded, plain := list[3], list[0]; guarded.GetColor() != markColor || !guarded.GetConfirmWrites() || plain.GetColor() != "" || plain.GetConfirmWrites() {
		t.Errorf("guarded = %v, plain = %v", guarded, plain)
	}

	marked := savedFile("marked", file)
	marked.SetColor(" #2563EB ")
	marked.SetConfirmWrites(true)
	created, err := b.configs.CreateSavedConnection(ctx, dbselectv1.CreateSavedConnectionRequest_builder{Connection: marked}.Build())
	if err != nil {
		t.Fatal(err)
	}
	if got := created.GetConnection(); got.GetColor() != "#2563eb" || !got.GetConfirmWrites() {
		t.Errorf("created = %v", got)
	}
	fileHolds(t, true, `"color": "#2563eb"`, `"confirmWrites": true`)
	if c := b.connect(t, saved("marked")); c.GetColor() != "#2563eb" || !c.GetConfirmWrites() {
		t.Errorf("the open connection = %v", c)
	}

	refused := savedFile("unmarked", file)
	refused.SetColor("blue")
	_, err = b.configs.CreateSavedConnection(ctx, dbselectv1.CreateSavedConnectionRequest_builder{Connection: refused}.Build())
	wantCode(t, err, connect.CodeInvalidArgument)
	if !strings.Contains(err.Error(), `color "blue" is not a color as #rrggbb`) {
		t.Errorf("err = %v", err)
	}

	recolored := savedFile("marked", file)
	recolored.SetColor("#16a34a")
	updated, err := b.configs.UpdateSavedConnection(ctx, dbselectv1.UpdateSavedConnectionRequest_builder{Name: proto.String("marked"), Connection: recolored}.Build())
	if err != nil {
		t.Fatal(err)
	}
	if got := updated.GetConnection(); got.GetColor() != "#16a34a" || got.GetConfirmWrites() {
		t.Errorf("updated = %v", got)
	}
	fileHolds(t, true, `"color": "#16a34a"`)
	fileHolds(t, false, "#2563eb")

	cleared, err := b.configs.UpdateSavedConnection(ctx, dbselectv1.UpdateSavedConnectionRequest_builder{Name: proto.String("marked"), Connection: savedFile("marked", file)}.Build())
	if err != nil {
		t.Fatal(err)
	}
	if got := cleared.GetConnection(); got.GetColor() != "" || got.GetConfirmWrites() {
		t.Errorf("cleared = %v", got)
	}
	fileHolds(t, false, "#16a34a")

	exported, err := b.configs.ExportConfig(ctx, dbselectv1.ExportConfigRequest_builder{Connections: []string{"notes", "notes-guarded"}}.Build())
	if err != nil {
		t.Fatal(err)
	}
	if got := exported.GetJson(); strings.Count(got, `"color": "`+markColor+`"`) != 1 || strings.Count(got, `"confirmWrites": true`) != 1 {
		t.Errorf("the export:\n%s", got)
	}
	target := start(t, config.Default()).browser(t)
	preview, err := target.configs.PreviewImport(ctx, dbselectv1.PreviewImportRequest_builder{Json: proto.String(exported.GetJson())}.Build())
	if err != nil {
		t.Fatal(err)
	}
	if got := preview.GetConnections(); len(got) != 2 || got[1].GetColor() != markColor || !got[1].GetConfirmWrites() {
		t.Errorf("the preview = %v", got)
	}
	if _, err := target.configs.ImportConfig(ctx, dbselectv1.ImportConfigRequest_builder{Json: proto.String(exported.GetJson()), Connections: []string{"notes", "notes-guarded"}}.Build()); err != nil {
		t.Fatal(err)
	}
	imported := target.saved(t)
	if savedNames(imported) != "notes notes-guarded" || imported[0].GetColor() != "" || imported[0].GetConfirmWrites() || imported[1].GetColor() != markColor || !imported[1].GetConfirmWrites() {
		t.Errorf("imported = %v", imported)
	}
}

func TestConfirmWritesExport(t *testing.T) {
	file := newFile(t)
	s := start(t, markedConfig(file))
	b := s.browser(t)
	ctx := t.Context()
	plain := b.connect(t, saved("notes")).GetId()
	if got, err := b.execute(ctx, query(plain, seedSQL)); err != nil || strings.Contains(got.kinds(), "failed") {
		t.Fatalf("seed: %v: %v", err, got)
	}
	guarded := b.connect(t, saved("notes-guarded")).GetId()
	before := scoresOf(t, b, plain)
	dir := t.TempDir()
	export := func(name, sql string, confirmed bool) (exported, string, error) {
		path := dir + "/" + name + ".csv"
		got, err := b.export(ctx, dbselectv1.ExportQueryRequest_builder{
			ConnectionId:    proto.String(guarded),
			QueryId:         proto.String(name),
			Sql:             proto.String(sql),
			Path:            proto.String(path),
			Format:          dbselectv1.ExportFormat_EXPORT_FORMAT_CSV.Enum(),
			WritesConfirmed: proto.Bool(confirmed),
		}.Build())
		return got, path, err
	}

	const write = "UPDATE people SET score = 0 RETURNING name"
	_, path, err := export("refused", write, false)
	if got := writesToConfirm(t, err); !slices.Equal(got, []string{write}) {
		t.Errorf("the refusal names %q", got)
	}
	for _, p := range []string{path, path + ".part"} {
		if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("the refused export left %s: %v", p, err)
		}
	}
	if got := scoresOf(t, b, plain); got != before {
		t.Errorf("the refused export wrote: scores %s, were %s", got, before)
	}

	if got, _, err := export("read", "SELECT name FROM people", false); err != nil || got.done.GetRows() != 5 {
		t.Errorf("an export that reads = %v, %v", got.done, err)
	}

	got, path, err := export("confirmed", write, true)
	if err != nil || got.done.GetRows() != 5 {
		t.Fatalf("the confirmed export = %v, %v", got.done, err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("the confirmed export's file: %v", err)
	}
	if got := scoresOf(t, b, plain); got != "0 0 0 0 0" {
		t.Errorf("the confirmed export's write: scores %s", got)
	}
}
