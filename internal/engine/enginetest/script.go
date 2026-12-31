package enginetest

import (
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// ScriptRun is what a script's run sent.
type ScriptRun struct {
	Statements []ScriptStatement
	// Said are the lines its commands said.
	Said []string
}

// ScriptStatement is a statement's part of a run, or that of a command the database answered.
type ScriptStatement struct {
	Tag      string
	Affected uint64
	Sets     []ScriptSet
	Failed   *dbselectv1.QueryError
}

// Text is every row of the statement's results, a line each.
func (s ScriptStatement) Text() string {
	var out []string
	for _, set := range s.Sets {
		for _, row := range set.Rows {
			out = append(out, strings.Join(row, "|"))
		}
	}
	return strings.Join(out, "\n")
}

// ScriptSet is a result set, each row its cells.
type ScriptSet struct {
	Columns []string
	Rows    [][]string
	// Done says the set was ended, by its own event or by its statement's.
	Done bool
}

// Script runs a script as the SQL editor's Run all does. It fails the test for an event out of its place.
func Script(t *testing.T, console engine.Console, p engine.ExecParams) (ScriptRun, error) {
	t.Helper()
	var run ScriptRun
	p.Commands, p.AskParameters = true, true
	if p.MaxRows == 0 {
		p.MaxRows = 1000
	}
	at := func(index uint32) *ScriptStatement {
		if int(index) != len(run.Statements)-1 {
			t.Fatalf("an event of statement %d, of %d begun", index, len(run.Statements))
		}
		return &run.Statements[index]
	}
	set := func(index, result uint32) *ScriptSet {
		s := at(index)
		if int(result) != len(s.Sets)-1 || s.Sets[result].Done {
			t.Fatalf("an event of result %d of statement %d, of %d begun", result, index, len(s.Sets))
		}
		return &s.Sets[result]
	}
	err := console.Execute(t.Context(), p, func(e *dbselectv1.ExecuteQueryResponse) error {
		switch {
		case e.HasSaid():
			run.Said = append(run.Said, e.GetSaid().GetText())
		case e.HasStarted():
			run.Statements = append(run.Statements, ScriptStatement{})
			at(e.GetStarted().GetIndex())
		case e.HasColumns():
			s := at(e.GetColumns().GetIndex())
			if int(e.GetColumns().GetResult()) != len(s.Sets) {
				t.Fatalf("result %d of statement %d began after %d", e.GetColumns().GetResult(), e.GetColumns().GetIndex(), len(s.Sets))
			}
			var begun ScriptSet
			for _, c := range e.GetColumns().GetColumns() {
				begun.Columns = append(begun.Columns, c.GetName())
			}
			s.Sets = append(s.Sets, begun)
		case e.HasRows():
			s := set(e.GetRows().GetIndex(), e.GetRows().GetResult())
			for _, r := range e.GetRows().GetRows() {
				var cells []string
				for _, c := range r.GetCells() {
					if c.GetIsNull() {
						cells = append(cells, null)
						continue
					}
					cells = append(cells, c.GetText())
				}
				s.Rows = append(s.Rows, cells)
			}
		case e.HasResultDone():
			set(e.GetResultDone().GetIndex(), e.GetResultDone().GetResult()).Done = true
		case e.HasDone():
			s := at(e.GetDone().GetIndex())
			s.Tag, s.Affected = e.GetDone().GetCommandTag(), e.GetDone().GetRowsAffected()
			for i, begun := range s.Sets {
				if last := i == len(s.Sets)-1; begun.Done == last {
					t.Errorf("result %d of statement %d: ended by its own event = %t, the last = %t", i, e.GetDone().GetIndex(), begun.Done, last)
				}
			}
		case e.HasFailed():
			at(e.GetFailed().GetIndex()).Failed = e.GetFailed().GetError()
		}
		return nil
	})
	return run, err
}
