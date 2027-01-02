package sqldb

import (
	"context"
	"time"
)

const (
	// killAgain is the time to the second kill, twice as long to each after it up to killSlow.
	killAgain = 50 * time.Millisecond
	killSlow  = time.Second
)

// UntilEnded calls kill, which ends a connection's statement over another connection, until ended is closed, as it is
// once the statement has ended, or until ctx ends or a kill fails. A kill that comes before the server has the statement
// finds nothing to stop, and the statement would run on. None is under way once UntilEnded returns.
func UntilEnded(ctx context.Context, ended <-chan struct{}, kill func(ctx context.Context) error) error {
	for wait := killAgain; ; wait = min(2*wait, killSlow) {
		if err := kill(ctx); err != nil {
			return err
		}
		select {
		case <-ended:
			return nil
		case <-ctx.Done():
			return nil
		case <-time.After(wait):
		}
	}
}
