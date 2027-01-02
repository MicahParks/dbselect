package sqldb

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

func TestUntilEnded(t *testing.T) {
	refused := errors.New("refused")
	for name, test := range map[string]struct {
		// arrives is when a kill first finds the statement, which ends by it.
		arrives, within time.Duration
		err             error
		kills           int
	}{
		"there already":  {within: time.Minute, kills: 1},
		"on its way":     {arrives: 300 * time.Millisecond, within: time.Minute, kills: 4},
		"never there":    {arrives: time.Hour, within: 400 * time.Millisecond, kills: 4},
		"a kill refused": {within: time.Minute, err: refused, kills: 1},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), test.within)
				defer cancel()
				ended, start, kills := make(chan struct{}), time.Now(), 0
				err := UntilEnded(ctx, ended, func(context.Context) error {
					kills++
					if test.err == nil && time.Since(start) >= test.arrives {
						close(ended)
					}
					return test.err
				})
				if !errors.Is(err, test.err) || kills != test.kills {
					t.Errorf("%d kills: %v", kills, err)
				}
			})
		})
	}
}
