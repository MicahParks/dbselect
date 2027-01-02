package mcpserver

import (
	"errors"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

func started(index uint32) *dbselectv1.ExecuteQueryResponse {
	return dbselectv1.ExecuteQueryResponse_builder{Started: dbselectv1.StatementStarted_builder{Index: proto.Uint32(index)}.Build()}.Build()
}

func columns(index, result uint32, name string) *dbselectv1.ExecuteQueryResponse {
	return dbselectv1.ExecuteQueryResponse_builder{Columns: dbselectv1.ResultColumns_builder{
		Index:   proto.Uint32(index),
		Result:  proto.Uint32(result),
		Columns: []*dbselectv1.ResultColumn{dbselectv1.ResultColumn_builder{Name: proto.String(name)}.Build()},
	}.Build()}.Build()
}

func rowsOf(index, result uint32, texts ...string) *dbselectv1.ExecuteQueryResponse {
	var rows []*dbselectv1.Row
	for _, text := range texts {
		rows = append(rows, dbselectv1.Row_builder{Cells: []*dbselectv1.Cell{dbselectv1.Cell_builder{Text: proto.String(text)}.Build()}}.Build())
	}
	return dbselectv1.ExecuteQueryResponse_builder{Rows: dbselectv1.RowBatch_builder{Index: proto.Uint32(index), Result: proto.Uint32(result), Rows: rows}.Build()}.Build()
}

func resultDone(index, result uint32, count uint64, truncated bool) *dbselectv1.ExecuteQueryResponse {
	return dbselectv1.ExecuteQueryResponse_builder{ResultDone: dbselectv1.ResultDone_builder{
		Index:     proto.Uint32(index),
		Result:    proto.Uint32(result),
		RowCount:  proto.Uint64(count),
		Truncated: proto.Bool(truncated),
	}.Build()}.Build()
}

func statementDone(index uint32, tag string, count uint64, capped bool) *dbselectv1.ExecuteQueryResponse {
	return dbselectv1.ExecuteQueryResponse_builder{Done: dbselectv1.StatementDone_builder{
		Index:          proto.Uint32(index),
		CommandTag:     proto.String(tag),
		RowCount:       proto.Uint64(count),
		Truncated:      proto.Bool(capped),
		RowCountCapped: proto.Bool(capped),
	}.Build()}.Build()
}

func failedAt(index uint32, message string) *dbselectv1.ExecuteQueryResponse {
	return dbselectv1.ExecuteQueryResponse_builder{Failed: dbselectv1.StatementFailed_builder{
		Index: proto.Uint32(index),
		Error: dbselectv1.QueryError_builder{Message: proto.String(message)}.Build(),
	}.Build()}.Build()
}

// TestCollectorResultSets holds a statement's result sets to an entry each, numbered, with its command on every
// one and what ends it on the last.
func TestCollectorResultSets(t *testing.T) {
	type want struct {
		statement, result int
		command           string
		rows              int
		rowCount          uint64
		truncated, capped bool
		note, err         string
	}
	tests := map[string]struct {
		events []*dbselectv1.ExecuteQueryResponse
		want   []want
	}{
		"one result set is one entry, with no result number": {
			events: []*dbselectv1.ExecuteQueryResponse{started(0), columns(0, 0, "a"), rowsOf(0, 0, "1"), statementDone(0, "SELECT 1", 1, false)},
			want:   []want{{statement: 1, command: "SELECT 1", rows: 1, rowCount: 1}},
		},
		"several result sets of a statement, numbered from 1, beside the next statement's": {
			events: []*dbselectv1.ExecuteQueryResponse{
				started(0), columns(0, 0, "a"), rowsOf(0, 0, "1", "2"), resultDone(0, 0, 3, true),
				columns(0, 1, "b"), rowsOf(0, 1, "3"), statementDone(0, "EXEC 4", 1, false),
				started(1), statementDone(1, "UPDATE 2", 0, false),
			},
			want: []want{
				{statement: 1, result: 1, command: "EXEC 4", rows: 2, rowCount: 3, truncated: true, note: "first 2 of 3 rows. Raise max_rows."},
				{statement: 1, result: 2, command: "EXEC 4", rows: 1, rowCount: 1},
				{statement: 2, command: "UPDATE 2"},
			},
		},
		"a failure after a result set is on the last entry": {
			events: []*dbselectv1.ExecuteQueryResponse{
				started(0), columns(0, 0, "a"), rowsOf(0, 0, "1"), resultDone(0, 0, 1, false),
				columns(0, 1, "b"), failedAt(0, "Divide by zero"),
			},
			want: []want{
				{statement: 1, result: 1, rows: 1, rowCount: 1},
				{statement: 1, result: 2, err: "Divide by zero"},
			},
		},
		"the row limit names the limit, not the last result set's count": {
			events: []*dbselectv1.ExecuteQueryResponse{
				started(0), columns(0, 0, "a"), rowsOf(0, 0, "1", "2"), resultDone(0, 0, 2, false),
				columns(0, 1, "b"), rowsOf(0, 1, "3"), statementDone(0, "", 1, true),
			},
			want: []want{
				{statement: 1, result: 1, rows: 2, rowCount: 2},
				{statement: 1, result: 2, rows: 1, rowCount: 1, truncated: true, capped: true, note: "first 1 of more than 1 rows. Narrow the query. dbSelect stops a statement and its count at its row limit of 3."},
			},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			c := collector{limit: 3, maxRows: 2, more: "Raise max_rows."}
			for _, event := range tt.events {
				if err := c.send(event); err != nil {
					t.Fatal(err)
				}
			}
			if len(c.results) != len(tt.want) {
				t.Fatalf("%d results, want %d: %+v", len(c.results), len(tt.want), c.results)
			}
			for i, w := range tt.want {
				r := c.results[i]
				got := want{statement: r.Statement, result: r.Result, command: r.Command, rows: len(r.Rows), rowCount: r.RowCount, truncated: r.Truncated, capped: r.RowCountCapped, note: w.note, err: r.Error}
				if got != w || !strings.Contains(r.Note, w.note) {
					t.Errorf("result %d = %+v (note %q), want %+v", i, got, r.Note, w)
				}
			}
		})
	}
}

// A time limit's own text does not take the place of what the run says of a commit.
func TestCollectorEnded(t *testing.T) {
	stopped := errors.New("the SQL ran past the timeout and was stopped.")
	for said, want := range map[string]string{
		"the statement was cancelled":                       stopped.Error(),
		"the statement was cancelled: " + engine.KeptByThen: stopped.Error() + " Note: " + engine.KeptByThen + ".",
		engine.ErrCommitUnheard.Error() + " (EOF)":          engine.ErrCommitUnheard.Error() + " (EOF)",
	} {
		c := collector{limit: 10, maxRows: 10}
		for _, event := range []*dbselectv1.ExecuteQueryResponse{started(0), failedAt(0, said)} {
			if err := c.send(event); err != nil {
				t.Fatal(err)
			}
		}
		if results, err := c.ended(stopped); err != nil || results[0].Error != want {
			t.Errorf("%q, %v, want %q", results[0].Error, err, want)
		}
	}
}
