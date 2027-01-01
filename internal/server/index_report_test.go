package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// indexReport runs a report to its end.
func (b *browser) indexReport(ctx context.Context, req *dbselectv1.RunIndexReportRequest) (*dbselectv1.IndexReport, error) {
	stream, err := b.db.RunIndexReport(ctx, req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = stream.Close() }()
	var report *dbselectv1.IndexReport
	for {
		event, err := stream.Receive()
		if errors.Is(err, io.EOF) {
			return report, nil
		}
		if err != nil {
			return report, err
		}
		if event.HasReport() {
			report = event.GetReport()
		}
	}
}

func TestIndexReport(t *testing.T) {
	b, id := sqliteBrowser(t)
	const planted = "CREATE TABLE told (a INTEGER, b TEXT); CREATE INDEX told_a ON told (a); CREATE INDEX told_a_b ON told (a, b)"
	if got, err := b.execute(t.Context(), query(id, planted)); err != nil || strings.Contains(got.kinds(), "failed") {
		t.Fatalf("planting: %v: %v", err, got)
	}
	// SQLite counts nothing, so a replica named is not opened and its counters are no gap.
	report, err := b.indexReport(t.Context(), dbselectv1.RunIndexReportRequest_builder{
		ConnectionId: proto.String(id), Schemas: []string{"main"}, Replicas: []string{"nowhere"},
	}.Build())
	if err != nil {
		t.Fatal(err)
	}
	if len(report.GetGaps()) > 0 || report.HasQueries() || report.GetIndexUse().GetKept() {
		t.Errorf("gaps %v, queries %v, use %v", report.GetGaps(), report.GetQueries(), report.GetIndexUse())
	}
	var found *dbselectv1.IndexFinding
	for _, f := range report.GetFindings() {
		if f.GetIndex() == "told_a" {
			found = f
		}
	}
	if found.GetKind() != dbselectv1.IndexFindingKind_INDEX_FINDING_KIND_REDUNDANT || found.GetCoveringIndex() != "told_a_b" || len(found.GetStatements()) != 1 {
		t.Fatalf("the narrower index is %v", found)
	}
	// Its statement and what takes it back both run, and change what the next report finds.
	for i, sql := range []string{found.GetStatements()[0].GetSql(), found.GetStatements()[0].GetUndo()} {
		if got, err := b.execute(t.Context(), query(id, sql)); err != nil || strings.Contains(got.kinds(), "failed") {
			t.Fatalf("%s: %v: %v", sql, err, got)
		}
		again, err := b.indexReport(t.Context(), dbselectv1.RunIndexReportRequest_builder{ConnectionId: proto.String(id), Schemas: []string{"main"}}.Build())
		if err != nil {
			t.Fatal(err)
		}
		if got, want := again.GetIndexCount(), report.GetIndexCount()-1+uint32(i); got != want {
			t.Errorf("%s left %d indexes, want %d", sql, got, want)
		}
	}

	_, err = b.indexReport(t.Context(), dbselectv1.RunIndexReportRequest_builder{ConnectionId: proto.String(id)}.Build())
	wantCode(t, err, connect.CodeInvalidArgument)
	_, err = b.db.MeasureQueries(t.Context(), dbselectv1.MeasureQueriesRequest_builder{ConnectionId: proto.String(id)}.Build())
	wantCode(t, err, connect.CodeUnimplemented)
}

// suggestIndexes runs to its end, and returns how many events told how far it was.
func (b *browser) suggestIndexes(ctx context.Context, req *dbselectv1.SuggestIndexesRequest) (out *dbselectv1.IndexSuggestions, told int, err error) {
	stream, err := b.db.SuggestIndexes(ctx, req)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = stream.Close() }()
	for {
		event, err := stream.Receive()
		if errors.Is(err, io.EOF) {
			return out, told, nil
		}
		if err != nil {
			return out, told, err
		}
		if event.HasSuggestions() {
			out = event.GetSuggestions()
		} else {
			told++
		}
	}
}

func TestSuggestIndexes(t *testing.T) {
	b, id := sqliteBrowser(t)
	const planted = "CREATE TABLE sold (id INTEGER PRIMARY KEY, a INTEGER); INSERT INTO sold (a) WITH RECURSIVE k(n) AS (SELECT 1 UNION ALL SELECT n + 1 FROM k WHERE n < 30000) SELECT n FROM k"
	if got, err := b.execute(t.Context(), query(id, planted)); err != nil || strings.Contains(got.kinds(), "failed") {
		t.Fatalf("planting: %v: %v", err, got)
	}
	out, told, err := b.suggestIndexes(t.Context(), dbselectv1.SuggestIndexesRequest_builder{
		ConnectionId: proto.String(id), Statement: proto.String("SELECT * FROM sold WHERE a = 5;\n"),
		Queries: []*dbselectv1.QueryStatistic{dbselectv1.QueryStatistic_builder{Query: proto.String("DELETE FROM sold"), Id: proto.String("7")}.Build()},
	}.Build())
	if err != nil {
		t.Fatal(err)
	}
	if told != 3 || out.GetPlanned() != 2 || len(out.GetFindings()) != 1 || len(out.GetPassed()) != 1 || out.GetPassed()[0].GetQueries()[0].GetId() != "7" {
		t.Fatalf("told %d times: %v", told, out)
	}
	if f := out.GetFindings()[0]; f.GetIndex() != "sold_a_idx" || f.GetTriedWith() == "" || f.GetQueries()[0].GetQuery().GetQuery() != "SELECT * FROM sold WHERE a = 5;" {
		t.Errorf("suggested %v", f)
	}
	if got, err := b.execute(t.Context(), query(id, "SELECT count(*) FROM sqlite_master WHERE name = 'sold_a_idx'")); err != nil || !strings.Contains(fmt.Sprint(got), `"0"`) {
		t.Errorf("the index was made: %v, %v", got, err)
	}

	_, _, err = b.suggestIndexes(t.Context(), dbselectv1.SuggestIndexesRequest_builder{ConnectionId: proto.String(id), Statement: proto.String(" ")}.Build())
	wantCode(t, err, connect.CodeInvalidArgument)
}
