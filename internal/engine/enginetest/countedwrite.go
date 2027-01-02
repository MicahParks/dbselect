package enginetest

import (
	"context"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// CountedWrite checks that a write which returns more rows than its count's limit is not stopped there, where what it
// did would be rolled back: it changes every row that left finds, and its rows past MaxRows are counted alone.
func CountedWrite(t *testing.T, db engine.DB, write, left string, rows uint64) {
	t.Helper()
	var done *dbselectv1.StatementDone
	err := engine.Run(t.Context(), db, engine.ExecParams{SQL: write, MaxRows: 5, CountLimit: 10}, func(event *dbselectv1.ExecuteQueryResponse) error {
		if event.HasFailed() {
			t.Errorf("the write: %v", event.GetFailed().GetError())
		}
		if event.HasDone() {
			done = event.GetDone()
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if done.GetRowCount() != rows || done.GetRowCountCapped() {
		t.Errorf("the write: %v", done)
	}
	found := 0
	err = engine.Run(context.WithoutCancel(t.Context()), db, engine.ExecParams{SQL: left, MaxRows: 1}, func(event *dbselectv1.ExecuteQueryResponse) error {
		found += len(event.GetRows().GetRows())
		return nil
	})
	if err != nil || found != 0 {
		t.Errorf("%d rows were left, %v", found, err)
	}
}
