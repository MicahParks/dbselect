package engine

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

func TestCommit(t *testing.T) {
	refused := errors.New("refused")
	const limit = time.Second
	for name, c := range map[string]struct {
		// over is a commit whose time is over before it, and after how long it is answered, never where it is 0.
		over   bool
		after  time.Duration
		answer error
		want   error
		took   time.Duration
	}{
		"one answered in time":                  {after: limit / 2, took: limit / 2},
		"one refused in time":                   {after: limit / 2, answer: refused, want: refused, took: limit / 2},
		"one answered late":                     {after: limit * 10, took: limit * 10},
		"one refused late":                      {after: limit * 10, answer: refused, want: refused, took: limit * 10},
		"one whose connection is lost":          {after: limit / 2, answer: errors.New("EOF"), want: ErrCommitUnheard, took: limit / 2},
		"one never answered":                    {want: ErrCommitUnheard, took: limit + commitWait},
		"one whose time was over before it was": {over: true, want: context.DeadlineExceeded, took: limit},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), limit)
				defer cancel()
				begun := time.Now()
				if c.over {
					<-ctx.Done()
				}
				err := Commit(ctx, func(ctx context.Context) error {
					if c.over {
						t.Error("the commit was sent")
					}
					if c.after == 0 {
						<-ctx.Done()
						return ctx.Err()
					}
					time.Sleep(c.after)
					return c.answer
				}, func(err error) bool { return errors.Is(err, refused) })
				if !errors.Is(err, c.want) || (err == nil) != (c.want == nil) {
					t.Errorf("the commit: %v, want %v", err, c.want)
				}
				if took := time.Since(begun); took != c.took {
					t.Errorf("it took %s, want %s", took, c.took)
				}
			})
		})
	}
}
