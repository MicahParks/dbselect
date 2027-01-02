package enginetest

import (
	"context"
	"errors"
	"math/rand/v2"
	"strconv"
	"testing"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// CommitCut has cut end the server's session, or the server, as it commits an edit, and checks that what the edit
// answers is true: one answered as kept is there, and one answered as refused is not.
func CommitCut(t *testing.T, c Commits, times int, within time.Duration, cut func()) {
	ctx := t.Context()
	direct := OpenURL(t, c.Driver, c.URL)
	h := &holding{sent: c.Sent}
	db := OpenURL(t, c.Driver, h.before(t, c.URL))
	var heard, unheard, refused int
	for i := range times {
		id := int64(1_000_000 + i)
		changes := engine.Changes{Inserts: []*dbselectv1.NewRow{dbselectv1.NewRow_builder{Values: []*dbselectv1.CellChange{
			dbselectv1.CellChange_builder{Column: new(c.ID), Value: dbselectv1.Cell_builder{Text: new(strconv.FormatInt(id, 10))}.Build()}.Build(),
		}}.Build()}}
		stmts, err := direct.(engine.Editor).Plan(ctx, c.Schema, c.Name, changes)
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan struct{})
		cutting := false
		h.hold(passed, 0, func() {
			if cutting {
				return
			}
			cutting = true
			go func() {
				defer close(done)
				cut()
			}()
			// The commit goes out as the cut is under way.
			time.Sleep(rand.N(within))
		})
		err = db.(engine.Editor).Apply(toldCommit{ctx, h}, stmts)
		if !cutting {
			// The cut before it ended a session that waits in the pool.
			continue
		}
		<-done
		// It is there where the same row is refused.
		again := direct.(engine.Editor).Apply(context.WithoutCancel(ctx), stmts)
		for range 300 {
			if again == nil || direct.Describe(again) != nil {
				break
			}
			time.Sleep(100 * time.Millisecond)
			again = direct.(engine.Editor).Apply(context.WithoutCancel(ctx), stmts)
		}
		kept := again != nil
		switch {
		case err == nil:
			heard++
			if !kept {
				t.Errorf("%d was said to be kept, and is not there", id)
			}
		case errors.Is(err, engine.ErrCommitUnheard):
			unheard++
		default:
			refused++
			if kept {
				t.Errorf("%d was said to be refused, and is there: %v", id, err)
			}
		}
	}
	t.Logf("%d kept, %d refused, %d unheard", heard, refused, unheard)
	if heard+refused+unheard == 0 {
		t.Error("no commit was seen")
	}
}
