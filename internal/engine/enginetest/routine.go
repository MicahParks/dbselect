package enginetest

import (
	"context"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// Null is an argument's value given as NULL, and how a Ran writes one.
const Null = "\x00NULL"

// Ran is what a routine's run handed back, each value as its text.
type Ran struct {
	// Results are its result sets, their columns' names the first row.
	Results [][][]string
	// Capped are the result sets, by their place, that say they have more rows than were read.
	Capped   []bool
	Outputs  map[string]string
	Unshown  map[string]string
	Messages []string
	Refused  *dbselectv1.QueryError
	Finished *dbselectv1.QueryDone
}

// Rows writes result set i as lines of cells joined by "|", its header left out.
func (r Ran) Rows(i int) string {
	if i >= len(r.Results) {
		return "no result"
	}
	var lines []string
	for _, row := range r.Results[i][1:] {
		lines = append(lines, strings.Join(row, "|"))
	}
	return strings.Join(lines, "\n")
}

// RoutineByID reads a routine, a packaged one from its package's.
func RoutineByID(t *testing.T, db engine.DB, schema, id string) *dbselectv1.RoutineDetails {
	t.Helper()
	routines, err := db.(engine.RoutineReader).Routines(t.Context(), schema)
	if err != nil {
		t.Fatal(err)
	}
	r, ok := engine.FindRoutine(routines, id)
	if !ok {
		var ids []string
		for _, r := range routines {
			ids = append(ids, r.GetId())
		}
		t.Fatalf("no routine %q among %q", id, ids)
	}
	return r
}

// CallRoutine runs a routine with values by its arguments' places, and returns an error of a call that is not made.
func CallRoutine(t *testing.T, db engine.DB, routine *dbselectv1.RoutineDetails, maxRows int, values map[int]string) (Ran, error) {
	t.Helper()
	return callRoutine(t.Context(), db, routine, maxRows, "", values)
}

func callRoutine(ctx context.Context, db engine.DB, routine *dbselectv1.RoutineDetails, maxRows int, queryID string, values map[int]string) (Ran, error) {
	ran := Ran{Outputs: map[string]string{}, Unshown: map[string]string{}}
	call := engine.RoutineCall{Routine: routine, MaxRows: maxRows, QueryID: queryID}
	for i, text := range values {
		cell := dbselectv1.Cell_builder{Text: proto.String(text)}
		if text == Null {
			cell = dbselectv1.Cell_builder{IsNull: proto.Bool(true)}
		}
		call.Values = append(call.Values, dbselectv1.ArgumentValue_builder{Index: proto.Uint32(uint32(i)), Value: cell.Build()}.Build())
	}
	text := func(c *dbselectv1.Cell) string {
		if c.GetIsNull() {
			return Null
		}
		return c.GetText()
	}
	err := db.(engine.RoutineRunner).RunRoutine(ctx, call, func(e *dbselectv1.RunRoutineResponse) error {
		switch e.WhichEvent() {
		case dbselectv1.RunRoutineResponse_Message_case:
			ran.Messages = append(ran.Messages, e.GetMessage())
		case dbselectv1.RunRoutineResponse_Outputs_case:
			for _, o := range e.GetOutputs().GetOutputs() {
				if why := o.GetUnshown(); why != "" {
					ran.Unshown[o.GetName()] = why
					continue
				}
				ran.Outputs[o.GetName()] = text(o.GetValue())
			}
		case dbselectv1.RunRoutineResponse_Run_case:
			switch run := e.GetRun(); run.WhichEvent() {
			case dbselectv1.ExecuteQueryResponse_Columns_case:
				var names []string
				for _, c := range run.GetColumns().GetColumns() {
					names = append(names, c.GetName())
				}
				ran.Results, ran.Capped = append(ran.Results, [][]string{names}), append(ran.Capped, false)
			case dbselectv1.ExecuteQueryResponse_Rows_case:
				i := run.GetRows().GetResult()
				for _, row := range run.GetRows().GetRows() {
					var cells []string
					for _, c := range row.GetCells() {
						cells = append(cells, text(c))
					}
					ran.Results[i] = append(ran.Results[i], cells)
				}
			case dbselectv1.ExecuteQueryResponse_ResultDone_case:
				ran.Capped[run.GetResultDone().GetResult()] = run.GetResultDone().GetRowCountCapped()
			case dbselectv1.ExecuteQueryResponse_Done_case:
				if n := len(ran.Capped); n > 0 {
					ran.Capped[n-1] = run.GetDone().GetRowCountCapped()
				}
			case dbselectv1.ExecuteQueryResponse_Failed_case:
				ran.Refused = run.GetFailed().GetError()
			case dbselectv1.ExecuteQueryResponse_Finished_case:
				ran.Finished = run.GetFinished()
			}
		}
		return nil
	})
	return ran, err
}

// MustCall is CallRoutine for a call the database takes.
func MustCall(t *testing.T, db engine.DB, routine *dbselectv1.RoutineDetails, values map[int]string) Ran {
	t.Helper()
	ran, err := CallRoutine(t, db, routine, 100, values)
	if err != nil {
		t.Fatalf("%s: %v", routine.GetId(), err)
	}
	if ran.Refused != nil {
		t.Fatalf("%s: %v", routine.GetId(), ran.Refused)
	}
	if ran.Finished == nil {
		t.Fatalf("%s: the run did not finish", routine.GetId())
	}
	return ran
}

// SaveRoutine changes a routine's source as the service does: read, planned, and applied.
func SaveRoutine(t *testing.T, db engine.DB, schema, id string, part dbselectv1.RoutinePart, change func(source string) string) (engine.RoutinePlan, error) {
	t.Helper()
	alterer := db.(engine.RoutineAlterer)
	routine, err := alterer.Routine(t.Context(), schema, id)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := alterer.PlanRoutine(t.Context(), routine, part, change(engine.SourceOf(routine, part)))
	if err != nil {
		return plan, err
	}
	return plan, alterer.ApplyRoutine(t.Context(), plan)
}

// CancelRoutine runs a routine that sleeps longer than the test waits, and stops it.
func CancelRoutine(t *testing.T, db engine.DB, routine *dbselectv1.RoutineDetails) {
	t.Helper()
	const id = "cancel-routine"
	type ended struct {
		ran Ran
		err error
	}
	done := make(chan ended, 1)
	go func() {
		ran, err := callRoutine(t.Context(), db, routine, 10, id, nil)
		done <- ended{ran, err}
	}()
	deadline := time.After(10 * time.Second)
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	cancelled := false
	for {
		select {
		case e := <-done:
			if !cancelled || e.err != nil || e.ran.Refused == nil || !e.ran.Finished.GetCancelled() {
				t.Errorf("cancelled %v: %v, %v, %v", cancelled, e.err, e.ran.Refused, e.ran.Finished)
			}
			return
		case <-tick.C:
			cancelled = db.Cancel(id) || cancelled
		case <-deadline:
			t.Fatal("the routine was not stopped")
		}
	}
}
