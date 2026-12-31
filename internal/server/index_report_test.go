package server

import (
	"context"
	"errors"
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
