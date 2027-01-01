package filedb

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/MicahParks/dbselect/internal/progress"
)

type named struct{ Table }

func (named) Name() string { return "t" }

func TestRuns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var d DB
		d.runs.init()
		defer d.runs.close()
		begun, stopped := 0, 0
		// A read of a minute, which tells how far it is each second.
		read := func(ctx context.Context) (answer, error) {
			begun++
			for i := range int64(60) {
				select {
				case <-time.After(time.Second):
				case <-ctx.Done():
					stopped++
					return answer{}, ctx.Err()
				}
				progress.Of(ctx).Set(i+1, 60)
			}
			return answer{n: 7}, nil
		}
		ask := func(ctx context.Context) (answer, error) { return d.runs.do(ctx, named{}, "key", read) }
		late, cancel := context.WithTimeout(t.Context(), 30*time.Second+time.Millisecond)
		defer cancel()
		if _, err := ask(late); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("a request whose time ran out: %v", err)
		}
		if done, looking := d.RowsProgress("main", "t"); !looking || done != 0.5 {
			t.Errorf("half way it is at %v, %v", done, looking)
		}
		if got, err := ask(t.Context()); err != nil || got.n != 7 || begun != 1 {
			t.Errorf("asked again it found %d in %d reads: %v", got.n, begun, err)
		}
		if _, looking := d.RowsProgress("main", "t"); looking {
			t.Error("it is still looking once it has found")
		}

		given, stop := context.WithCancel(t.Context())
		time.AfterFunc(time.Second, stop)
		if _, err := ask(given); !errors.Is(err, context.Canceled) {
			t.Errorf("a request given up: %v", err)
		}
		synctest.Wait()
		if stopped != 1 {
			t.Error("a read nobody wants goes on")
		}

		late, cancel = context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		_, _ = ask(late)
		time.Sleep(unasked + time.Second)
		synctest.Wait()
		if stopped != 2 {
			t.Error("a read not asked for again goes on")
		}
	})
}
