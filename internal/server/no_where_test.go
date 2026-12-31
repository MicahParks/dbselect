package server

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connectproto"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/config"
)

// withoutWhere are what a refused run says of its writes with no WHERE, each "DELETE people every row".
func withoutWhere(t *testing.T, err error) (names []string, confirm int) {
	t.Helper()
	wantCode(t, err, connect.CodeFailedPrecondition)
	var cerr *connect.Error
	if !errors.As(err, &cerr) || len(cerr.Details()) != 1 {
		t.Fatalf("err = %v", err)
	}
	msg, err := connectproto.UnmarshalErrorDetail(cerr.Details()[0])
	if err != nil {
		t.Fatal(err)
	}
	writes := msg.(*dbselectv1.WritesNeedConfirming)
	for _, w := range writes.GetWithoutWhere() {
		name := strings.TrimPrefix(w.GetWrite().String(), "ROW_WRITE_") + " " + w.GetTable()
		if w.GetEveryRow() {
			name += " every row"
		}
		names = append(names, name)
	}
	return names, len(writes.GetStatements())
}

func TestConfirmNoWhere(t *testing.T) {
	file := newFile(t)
	cfg := markedConfig(file)
	cfg.Connections = append(cfg.Connections, config.Connection{Name: "notes-read", Engine: "sqlite", File: file, ReadOnly: true})
	s := start(t, cfg)
	b := s.browser(t)
	ctx := t.Context()
	id := b.connect(t, saved("notes")).GetId()
	if got, err := b.execute(ctx, query(id, seedSQL)); err != nil || strings.Contains(got.kinds(), "failed") {
		t.Fatalf("seeding: %v: %v", err, got)
	}
	const before = "9 8 7 3 5"
	kept := func(t *testing.T) {
		t.Helper()
		if after := scoresOf(t, b, id); after != before {
			t.Errorf("scores = %s after a refused run", after)
		}
	}

	t.Run("a run is refused whole, naming each write", func(t *testing.T) {
		got, err := b.execute(ctx, query(id, "UPDATE people SET score = 0 WHERE id = 1; UPDATE people SET score = 0; DELETE FROM nokey"))
		names, confirm := withoutWhere(t, err)
		if want := []string{"UPDATE people every row", "DELETE nokey every row"}; !slices.Equal(names, want) || confirm != 0 {
			t.Errorf("without a WHERE = %q, and %d writes to confirm", names, confirm)
		}
		if len(got) != 0 {
			t.Errorf("a refused run sent %s", got.kinds())
		}
		kept(t)
	})
	t.Run("the statement at the cursor alone is asked about", func(t *testing.T) {
		read := query(id, "SELECT 1; DELETE FROM people")
		read.SetCursor(2)
		if _, err := b.execute(ctx, read); err != nil {
			t.Errorf("a read at the cursor: %v", err)
		}
	})
	t.Run("a connection that confirms writes is asked once, for both", func(t *testing.T) {
		_, err := b.execute(ctx, query(b.connect(t, saved("notes-guarded")).GetId(), "DELETE FROM people"))
		if names, confirm := withoutWhere(t, err); len(names) != 1 || confirm != 1 {
			t.Errorf("without a WHERE = %q, and %d writes to confirm", names, confirm)
		}
		kept(t)
	})
	t.Run("a read-only session answers for itself", func(t *testing.T) {
		got, err := b.execute(ctx, query(b.connect(t, saved("notes-read")).GetId(), "DELETE FROM people"))
		if err != nil || !strings.Contains(got.kinds(), "failed") {
			t.Errorf("read-only: %v: %v", err, got)
		}
		kept(t)
	})
	t.Run("a plan alone asks nothing, and a measured one asks", func(t *testing.T) {
		plan := query(id, "DELETE FROM people")
		plan.SetExplain(dbselectv1.ExplainMode_EXPLAIN_MODE_PLAN)
		if _, err := b.execute(ctx, plan); err != nil {
			t.Errorf("a plan: %v", err)
		}
		measured := query(id, "DELETE FROM people")
		measured.SetExplain(dbselectv1.ExplainMode_EXPLAIN_MODE_ANALYZE)
		_, err := b.execute(ctx, measured)
		withoutWhere(t, err)
		kept(t)
	})
	t.Run("an export asks as well", func(t *testing.T) {
		request := dbselectv1.ExportQueryRequest_builder{
			ConnectionId: proto.String(id),
			QueryId:      proto.String("export"),
			Sql:          proto.String("DELETE FROM people RETURNING name"),
			Path:         proto.String(filepath.Join(t.TempDir(), "gone.csv")),
			Format:       dbselectv1.ExportFormat_EXPORT_FORMAT_CSV.Enum(),
		}
		_, err := b.export(ctx, request.Build())
		withoutWhere(t, err)
		kept(t)
	})
	t.Run("the same run, confirmed", func(t *testing.T) {
		confirmed := query(id, "DELETE FROM nokey")
		confirmed.SetWritesConfirmed(true)
		if got, err := b.execute(ctx, confirmed); err != nil || got.kinds() != "started done finished" {
			t.Errorf("confirmed: %v: %v", err, got)
		}
	})
	t.Run("with the setting off nothing asks", func(t *testing.T) {
		if _, err := s.store.Update(func(c *config.Config) error { c.ConfirmNoWhere = false; return nil }); err != nil {
			t.Fatal(err)
		}
		if got, err := b.execute(ctx, query(id, "UPDATE people SET score = 1")); err != nil || got.kinds() != "started done finished" {
			t.Errorf("a write: %v: %v", err, got)
		}
	})
}
