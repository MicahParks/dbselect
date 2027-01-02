package service

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"connectrpc.com/connect/v2"

	"github.com/MicahParks/dbselect/internal/engine"
)

// A commit without an answer is told from one that its limit or its customer ended, which changed nothing.
func TestUnheardCode(t *testing.T) {
	alone := engine.Alone(context.DeadlineExceeded, func(error) bool { return false })
	for name, c := range map[string]struct {
		err  error
		want connect.Code
	}{
		"a commit":                       {engine.ErrCommitUnheard, connect.CodeUnknown},
		"a commit within another error":  {fmt.Errorf("the commit: %w", engine.ErrCommitUnheard), connect.CodeUnknown},
		"a commit its limit ended":       {errors.Join(engine.ErrCommitUnheard, context.DeadlineExceeded), connect.CodeUnknown},
		"a statement that commits alone": {alone, connect.CodeUnknown},
		"a routine's":                    {&engine.RoutineRefused{Err: alone}, connect.CodeUnknown},
		"a time limit":                   {context.DeadlineExceeded, connect.CodeDeadlineExceeded},
		"a cancel":                       {context.Canceled, connect.CodeCanceled},
	} {
		t.Run(name, func(t *testing.T) {
			for by, got := range map[string]*connect.Error{
				"an edit":         rpcError(losing{}, c.err),
				"a schema change": planError(losing{}, c.err),
				"a routine":       routineError(losing{}, c.err, ""),
				"an undo":         undoError(losing{}, c.err),
			} {
				if got.Code() != c.want {
					t.Errorf("%s: %v, want %v", by, got, c.want)
				}
			}
		})
	}
}
