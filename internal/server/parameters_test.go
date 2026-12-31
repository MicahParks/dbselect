package server

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connectproto"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

const (
	asText   = dbselectv1.ParameterType_PARAMETER_TYPE_TEXT
	asNumber = dbselectv1.ParameterType_PARAMETER_TYPE_NUMBER
)

// detailOf is the one detail of a refused run.
func detailOf(t *testing.T, err error) proto.Message {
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
	return msg
}

func TestParameters(t *testing.T) {
	file := newFile(t)
	s := start(t, markedConfig(file))
	b := s.browser(t)
	ctx := t.Context()
	id := b.connect(t, saved("notes")).GetId()
	if got, err := b.execute(ctx, query(id, seedSQL)); err != nil || strings.Contains(got.kinds(), "failed") {
		t.Fatalf("seeding: %v: %v", err, got)
	}
	guarded := b.connect(t, saved("notes-guarded")).GetId()
	const before = "9 8 7 3 5"

	t.Run("a run is refused for the values it lacks", func(t *testing.T) {
		req := query(id, "UPDATE people SET score = :score; SELECT :who, :score")
		req.SetParameters([]*dbselectv1.QueryParameter{enginetest.Param("score", asNumber, "ten")})
		got, err := b.execute(ctx, req)
		needed, ok := detailOf(t, err).(*dbselectv1.ParametersNeeded)
		if !ok || !slices.Equal(needed.GetMissing(), []string{"who"}) || !slices.Equal(needed.GetUnreadable(), []string{"score"}) || len(got) != 0 {
			t.Errorf("needed = %v, sent %s", needed, got.kinds())
		}
		if strings.Contains(err.Error(), "ten") {
			t.Errorf("the refusal holds the value: %v", err)
		}
		if after := scoresOf(t, b, id); after != before {
			t.Errorf("scores = %s after a refused run", after)
		}
	})
	t.Run("a statement at the cursor asks for its own", func(t *testing.T) {
		req := query(id, "SELECT 1; SELECT :who")
		req.SetCursor(2)
		if got, err := b.execute(ctx, req); err != nil || got.kinds() != "started columns rows done finished" {
			t.Errorf("events = %s: %v", got.kinds(), err)
		}
	})
	t.Run("a query as it is written", func(t *testing.T) {
		req := query(id, "SELECT ':who', :who IS NULL")
		req.SetAsWritten(true)
		got, err := b.execute(ctx, req)
		if err != nil || got.kinds() != "started columns rows done finished" || got[2].GetRows().GetRows()[0].GetCells()[1].GetText() != "1" {
			t.Errorf("events = %v: %v", got, err)
		}
	})
	t.Run("a connection that confirms writes asks for values, then for the writes", func(t *testing.T) {
		req := query(guarded, "UPDATE people SET score = :score WHERE id = :id AND score <> :score")
		_, err := b.execute(ctx, req)
		if needed, ok := detailOf(t, err).(*dbselectv1.ParametersNeeded); !ok || !slices.Equal(needed.GetMissing(), []string{"score", "id"}) {
			t.Errorf("needed = %v", needed)
		}
		req.SetParameters([]*dbselectv1.QueryParameter{enginetest.Param("score", asNumber, "1"), enginetest.Param("id", asNumber, "1")})
		_, err = b.execute(ctx, req)
		writes, ok := detailOf(t, err).(*dbselectv1.WritesNeedConfirming)
		if !ok || len(writes.GetStatements()) != 1 || !slices.Equal(writes.GetStatements()[0].GetParameters(), []string{"score", "id"}) {
			t.Errorf("writes = %v", writes)
		}
		if after := scoresOf(t, b, id); after != before {
			t.Errorf("scores = %s after a refused run", after)
		}
	})
	t.Run("an export", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "rows.csv")
		export := func(parameters ...*dbselectv1.QueryParameter) error {
			_, err := b.export(ctx, dbselectv1.ExportQueryRequest_builder{
				ConnectionId: &id, QueryId: new(t.Name()), Sql: new("SELECT :v AS v"), Path: &path,
				Format: dbselectv1.ExportFormat_EXPORT_FORMAT_CSV.Enum(), Parameters: parameters,
			}.Build())
			return err
		}
		if needed, ok := detailOf(t, export()).(*dbselectv1.ParametersNeeded); !ok || !slices.Equal(needed.GetMissing(), []string{"v"}) {
			t.Errorf("needed = %v", needed)
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("a refused export left a file: %v", err)
		}
		if err := export(enginetest.Param("v", asText, "it's")); err != nil {
			t.Fatal(err)
		}
		if got, err := os.ReadFile(path); err != nil || strings.TrimSpace(strings.ReplaceAll(string(got), "\r", "")) != "v\nit's" {
			t.Errorf("file = %q: %v", got, err)
		}
	})
	t.Run("the placeholders of a text", func(t *testing.T) {
		got, err := b.db.ListPlaceholders(ctx, dbselectv1.ListPlaceholdersRequest_builder{
			ConnectionId: &id, Sql: new("SELECT ':no' FROM :t WHERE a = :a AND b IN (:list) AND c = :a -- :no"),
		}.Build())
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, ph := range got.GetPlaceholders() {
			names = append(names, ph.GetName()+" "+strings.TrimPrefix(ph.GetMisplacement().String(), "MISPLACEMENT_"))
		}
		if want := []string{"t NAME", "a UNSPECIFIED", "list LIST", "a UNSPECIFIED"}; !slices.Equal(names, want) {
			t.Errorf("placeholders = %q, want %q", names, want)
		}
	})
}
