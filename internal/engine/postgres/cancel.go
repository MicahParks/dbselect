package postgres

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgconn/ctxwatch"

	"github.com/MicahParks/dbselect/internal/crash"
)

// cancelArrives is how long a cancel request may take to reach the backend once the server has it.
const cancelArrives = 100 * time.Millisecond

// canceler asks the server to stop a statement whose context ended, and asks again until it has: a request that
// comes before the backend has begun the statement is lost. The connection survives a statement that stops within
// hangUpAfter.
type canceler struct {
	conn        *pgconn.PgConn
	hangUpAfter time.Duration
	stop        context.CancelFunc
	done        chan struct{}
}

var _ ctxwatch.Handler = (*canceler)(nil)

func (c *canceler) HandleCancel(context.Context) {
	ctx, stop := context.WithTimeout(context.Background(), cancelFor)
	c.stop, c.done = stop, make(chan struct{})
	_ = c.conn.Conn().SetDeadline(time.Now().Add(c.hangUpAfter))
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
