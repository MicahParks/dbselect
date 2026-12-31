package server

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// runOnMany is a run's events, each as its target and what it holds: "1 Ada", "1 done".
func (b *browser) runOnMany(ctx context.Context, req *dbselectv1.RunOnManyRequest, seen func(*dbselectv1.RunOnManyResponse)) ([]string, error) {
	stream, err := b.db.RunOnMany(ctx, req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = stream.Close() }()
	var out []string
	for {
		e, err := stream.Receive()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return out, err
		}
		if seen != nil {
			seen(e)
		}
		kind := strconv.Itoa(int(e.GetTarget()))
		switch {
		case e.HasStarted():
			kind = "started"
		case e.HasRows():
			for _, row := range e.GetRows().GetRows() {
				kind += " " + row.GetCells()[0].GetText()
			}
		case e.HasDone():
			kind += " done"
			if e.GetDone().GetCutShort() {
				kind += " cut"
			}
		case e.HasFailed():
			kind += " " + e.GetFailed().GetReason().String() + ": " + e.GetFailed().GetError().GetMessage()
		case e.HasFinished():
			kind = "finished"
			if e.GetFinished().GetCancelled() {
				kind += " cancelled"
			}
		default:
			continue
		}
		out = append(out, kind)
	}
}

func onMany(connectionID, sql string, names ...string) *dbselectv1.RunOnManyRequest {
	var targets []*dbselectv1.RunTarget
	for _, name := range names {
		targets = append(targets, dbselectv1.RunTarget_builder{SavedName: proto.String(name)}.Build())
	}
	return dbselectv1.RunOnManyRequest_builder{
		ConnectionId: &connectionID, QueryId: proto.String("many"), Sql: &sql, Targets: targets,
	}.Build()
}

func TestRunOnMany(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default()
	cfg.MaxQueryRows = 100
	for _, name := range []string{"a", "b", "c", "guarded"} {
		file := filepath.Join(dir, name+".db")
		if err := os.WriteFile(file, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		cfg.Connections = append(cfg.Connections, config.Connection{Name: name, Engine: "sqlite", File: file, ConfirmWrites: name == "guarded"})
	}
	cfg.Connections = append(cfg.Connections,
		config.Connection{Name: "down", Engine: "sqlite", File: filepath.Join(dir, "down.db")},
		config.Connection{Name: "other", URL: "postgres://admin:hunter2@db.example.com/prod"},
	)
	s := start(t, cfg)
	b := s.browser(t)
	ctx := t.Context()
	ids := map[string]string{}
	for _, name := range []string{"a", "b", "c", "guarded"} {
		ids[name] = b.connect(t, saved(name)).GetId()
		req := query(ids[name], "CREATE TABLE people (name TEXT); INSERT INTO people VALUES ('of-"+name+"')")
		req.SetWritesConfirmed(true)
		if got, err := b.execute(ctx, req); err != nil || strings.Contains(got.kinds(), "failed") {
			t.Fatalf("seeding: %v: %v", err, got)
		}
	}
	id := ids["a"]

	t.Run("each answers, and each failure is named", func(t *testing.T) {
		got, err := b.runOnMany(ctx, onMany(id, "SELECT name FROM people", "", "b", "gone", "down", "other", "guarded"), nil)
		if err != nil {
			t.Fatal(err)
		}
		slices.Sort(got)
		want := []string{
			"0 done", "0 of-a", "1 done", "1 of-b",
			"2 TARGET_FAILURE_NOT_RUN: It is no longer saved.",
			"3 TARGET_FAILURE_UNREACHED: ",
			"4 TARGET_FAILURE_NOT_RUN: It is another kind of database: a run on many is of one.",
			"5 done", "5 of-guarded", "finished", "started",
		}
		if len(got) != len(want) {
			t.Fatalf("events = %q", got)
		}
		for i := range want {
			if !strings.HasPrefix(got[i], want[i]) {
				t.Errorf("event %q, want %q", got[i], want[i])
			}
		}
	})
	t.Run("nothing that may write is sent", func(t *testing.T) {
		for _, sql := range []string{"DELETE FROM people", "SELECT 1 -- x\n; DELETE FROM people", "PRAGMA user_version = 4", "WITH x AS (SELECT 1) DELETE FROM people"} {
			req := onMany(id, sql, "", "b")
			if strings.Contains(sql, ";") {
				req.SetCursor(uint32(len(sql)))
			}
			got, err := b.runOnMany(ctx, req, nil)
			if writes := writesToConfirm(t, err); len(writes) != 1 || len(got) != 0 {
				t.Errorf("%s: %q, %q", sql, writes, got)
			}
		}
		got, err := b.runOnMany(ctx, onMany(id, "SELECT count(*) FROM people", "", "b"), nil)
		if slices.Sort(got); err != nil || !slices.Equal(got, []string{"0 1", "0 done", "1 1", "1 done", "finished", "started"}) {
			t.Errorf("after the writes refused: %q: %v", got, err)
		}
	})
	t.Run("what is no run on many", func(t *testing.T) {
		for name, change := range map[string]func(*dbselectv1.RunOnManyRequest){
			"several statements": func(r *dbselectv1.RunOnManyRequest) { r.SetSql("SELECT 1; SELECT 2") },
			"no statement":       func(r *dbselectv1.RunOnManyRequest) { r.SetSql("-- nothing") },
			"no database":        func(r *dbselectv1.RunOnManyRequest) { r.SetTargets(nil) },
			"no name to stop by": func(r *dbselectv1.RunOnManyRequest) { r.ClearQueryId() },
		} {
			req := onMany(id, "SELECT 1", "")
			change(req)
			if got, err := b.runOnMany(ctx, req, nil); connect.CodeOf(err) != connect.CodeInvalidArgument || len(got) != 0 {
				t.Errorf("%s: %q: %v", name, got, err)
			}
		}
	})
	t.Run("a value is asked for once and bound on each", func(t *testing.T) {
		req := onMany(id, "SELECT name FROM people WHERE name <> :not", "", "b")
		got, err := b.runOnMany(ctx, req, nil)
		if needed, ok := detailOf(t, err).(*dbselectv1.ParametersNeeded); !ok || !slices.Equal(needed.GetMissing(), []string{"not"}) || len(got) != 0 {
			t.Errorf("needed = %v, sent %q", needed, got)
		}
		req.SetParameters([]*dbselectv1.QueryParameter{enginetest.Param("not", asText, "of-b")})
		got, err = b.runOnMany(ctx, req, nil)
		if slices.Sort(got); err != nil || !slices.Equal(got, []string{"0 done", "0 of-a", "1 done", "finished", "started"}) {
			t.Errorf("events = %q: %v", got, err)
		}
	})
	const endless = "WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n) SELECT count(*) FROM n"
	t.Run("the rows are shared", func(t *testing.T) {
		req := onMany(id, "WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n) SELECT i FROM n", "", "b")
		for shares, want := range map[uint32]int{0: 50, 20: 5} {
			req.SetShares(shares)
			got, err := b.runOnMany(ctx, req, nil)
			if err != nil || !slices.Contains(got, "0 done cut") || !slices.Contains(got, "1 done cut") {
				t.Fatalf("events = %q: %v", got, err)
			}
			rows := 0
			for _, e := range got {
				if !strings.Contains(e, "done") {
					rows += strings.Count(e, " ")
				}
			}
			if rows != 2*want {
				t.Errorf("%d rows of %d shares, want %d", rows, shares, 2*want)
			}
		}
	})
	t.Run("a cancel stops every database", func(t *testing.T) {
		cancelled := false
		got, err := b.runOnMany(ctx, onMany(id, endless, "", "b", "c", "a", "b", "c"), func(e *dbselectv1.RunOnManyResponse) {
			if e.HasRunning() && !cancelled {
				cancelled = true
				if _, err := b.db.CancelQuery(ctx, dbselectv1.CancelQueryRequest_builder{ConnectionId: &id, QueryId: proto.String("many")}.Build()); err != nil {
					t.Error(err)
				}
			}
		})
		if err != nil || len(got) != 8 || got[len(got)-1] != "finished cancelled" {
			t.Fatalf("events = %q: %v", got, err)
		}
		for _, e := range got[1:7] {
			if !strings.Contains(e, "CANCELLED") {
				t.Errorf("event %q", e)
			}
		}
	})
	t.Run("a window that is lost leaves nothing running", func(t *testing.T) {
		lost, leave := context.WithCancel(ctx)
		_, err := b.runOnMany(lost, onMany(id, endless, slices.Repeat([]string{"", "b", "c", "guarded"}, 5)...), func(e *dbselectv1.RunOnManyResponse) {
			if e.HasRunning() {
				leave()
			}
		})
		if err == nil {
			t.Fatal("the stream went on")
		}
		// Every place of the app's was taken, and each is free only once its connection is closed.
		got, err := b.runOnMany(ctx, onMany(id, "SELECT name FROM people", "", "b", "c", "guarded"), nil)
		if err != nil || len(got) != 10 {
			t.Errorf("events = %q: %v", got, err)
		}
	})
}
