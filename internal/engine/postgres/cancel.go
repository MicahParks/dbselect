package postgres

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgconn/ctxwatch"

	"github.com/MicahParks/dbselect/internal/crash"
	"github.com/MicahParks/dbselect/internal/engine"
)

// cancelArrives is how long a cancel request may take to reach the backend once the server has it.
const cancelArrives = 100 * time.Millisecond

// canceler asks the server to stop a statement whose context ended, and asks again until it has: a request that
// comes before the backend has begun the statement is lost. The connection survives a statement that stops within
// hangUpAfter, or within CommitWait where it may have committed.
type canceler struct {
	conn        *pgconn.PgConn
	hangUpAfter time.Duration
	stop        context.CancelFunc
	done        chan struct{}
}

var _ ctxwatch.Handler = (*canceler)(nil)

func (c *canceler) HandleCancel(canceled context.Context) {
	hangUpAfter := c.hangUpAfter
	if commits := engine.CommitsOf(canceled); commits == engine.CommitsItself || commits == engine.MayCommit {
		hangUpAfter = engine.CommitWait
	}
	ctx, stop := context.WithTimeout(context.Background(), cancelFor)
	c.stop, c.done = stop, make(chan struct{})
	_ = c.conn.Conn().SetDeadline(time.Now().Add(hangUpAfter))
	crash.Go(func() {
		defer close(c.done)
		for wait := cancelArrives; ctx.Err() == nil; wait *= 2 {
			_ = c.conn.CancelRequest(ctx)
			// Never cut short: a request still on its way would stop the connection's next statement.
			time.Sleep(cancelArrives)
			select {
			case <-ctx.Done():
			case <-time.After(wait - cancelArrives):
			}
		}
	})
}

func (c *canceler) HandleUnwatchAfterCancel() {
	c.stop()
	<-c.done
	_ = c.conn.Conn().SetDeadline(time.Time{})
}
