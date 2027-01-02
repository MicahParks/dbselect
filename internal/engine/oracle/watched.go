package oracle

import (
	"cmp"
	"context"
	"database/sql/driver"
	"errors"
	"net"
	"strings"
	"sync/atomic"
	"time"

	goora "github.com/sijms/go-ora/v3"
	"github.com/sijms/go-ora/v3/configurations"
	"github.com/sijms/go-ora/v3/network"

	"github.com/MicahParks/dbselect/internal/crash"
	"github.com/MicahParks/dbselect/internal/engine"
)

const (
	// cancelAfter is how long a statement whose context ended has to hear go-ora's break before a second session
	// stops it.
	cancelAfter = time.Second
	// severAfter is how long it has before its connection is closed. A server whose BREAK_POLL_SKIP is the default
	// hears a break within three looks, three seconds apart.
	severAfter = 12 * time.Second
	// unheardAfter is how long a statement that commits itself has to say what became of it, once Oracle was asked to stop
	// it.
	unheardAfter = 30 * time.Second
)

// watched is a connection whose statements end with their contexts. go-ora breaks a statement by a packet, which one
// that waits for another session's lock reads as its server looks for it now and then: never, in effect, where
// BREAK_POLL_SKIP is high, as Oracle's container images have it. So a second session stops the statement, where the
// login has ALTER SYSTEM, and else the connection is closed under a statement whose transaction Oracle then rolls back.
// Under any other it is closed only where Oracle stopped the statement, or can't be reached, and no answer came. One whose
// answer must be known has engine.CommitWait for it, and its connection is then closed whatever it is.
type watched struct {
	*goora.Connection
	connector connector
	// line is the connection's network connection.
	line net.Conn
	// kept is a connection that is never closed under a statement: the customer's own session is on it.
	kept bool
	// holds is a transaction begun and not ended, without which Oracle commits a statement as it succeeds.
	holds atomic.Bool
	// severed is a connection closed under its statement, which the pool is to forget.
	severed atomic.Bool
	// stray is a connection that a cancel may reach yet, which the pool is to forget too.
	stray atomic.Bool
	// bytewise is a session that compares text by its bytes for a while, and not by its own settings (textOrder).
	bytewise atomic.Bool
}

// IsValid is asked as the connection goes back to the pool.
func (c *watched) IsValid() bool {
	return !c.severed.Load() && !c.stray.Load() && !c.bytewise.Load() && c.Connection.IsValid()
}

type lineKey struct{}

// lineDialer puts the network connection it opens where its context says.
type lineDialer struct{ configurations.DialerContext }

func (d lineDialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	conn, err := d.DialerContext.DialContext(ctx, network, address)
	if line, ok := ctx.Value(lineKey{}).(*net.Conn); ok && err == nil {
		*line = conn
	}
	return conn, err
}

func (c *watched) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	if sent, ok := ctx.Value(sentKey{}).(*sentTo); ok {
		*sent = sentTo{query: query, session: sessionID(c.SessionProperties)}
	}
	ended := c.watch(ctx, query)
	if query == bytesSession {
		c.bytewise.Store(true)
	}
	result, err := c.Connection.ExecContext(ctx, query, args)
	if result != nil {
		// The statement is done, and what failed is the close of its cursor, as by a break that came after the answer.
		err = nil
	}
	if err == nil && query != bytesSession && strings.HasPrefix(query, ownSession) {
		c.bytewise.Store(false)
	}
	return result, ended(err)
}

func (c *watched) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	ended := c.watch(ctx, query)
	rows, err := c.Connection.QueryContext(ctx, query, args)
	return rows, ended(err)
}

func (c *watched) Begin() (driver.Tx, error) {
	return c.BeginTx(context.Background(), driver.TxOptions{})
}

func (c *watched) BeginTx(ctx context.Context, options driver.TxOptions) (driver.Tx, error) {
	tx, err := c.Connection.BeginTx(ctx, options)
	if err != nil {
		return nil, err
	}
	c.holds.Store(true)
	return heldTx{Tx: tx, c: c, ctx: ctx}, nil
}

type heldTx struct {
	driver.Tx
	c   *watched
	ctx context.Context
}

// Commit waits for its answer as long as the transaction's context lasts, which go-ora's does not look at.
func (t heldTx) Commit() error {
	t.c.holds.Store(false)
	ended := t.c.answeredBy(t.ctx)
	return ended(t.Tx.Commit())
}

func (t heldTx) Rollback() error {
	t.c.holds.Store(false)
	return t.Tx.Rollback()
}

// watch sees that query, which runs next, ends soon after ctx does. What it returns is called with the query's error
// as it returns, and gives the one to pass on.
func (c *watched) watch(ctx context.Context, query string) func(error) error {
	if engine.Committing(ctx) {
		return c.answeredBy(ctx)
	}
	ctx, hear := engine.StopsWith(ctx)
	if ctx.Done() == nil {
		return func(err error) error { return err }
	}
	stopped := func() {}
	if hear {
		stopped = c.stoppedBy(ctx)
	}
	returned, over := context.WithCancel(context.Background())
	canceled, heard := false, true
	done := make(chan struct{})
	crash.Go(func() {
		defer close(done)
		select {
		case <-returned.Done():
			return
		case <-ctx.Done():
		}
		if !outlasts(returned, cancelAfter) {
			return
		}
		canceled, heard = c.cancel(returned)
		var wait time.Duration
		switch {
		case hear:
			wait = engine.CommitWait - cancelAfter
		case c.undone(query):
			wait = severAfter - cancelAfter
		case c.connector.refused.Load():
			return
		default:
			wait = unheardAfter
		}
		if !hear && c.kept || !outlasts(returned, wait) {
			return
		}
		c.severed.Store(true)
		_ = c.line.Close()
	})
	return func(err error) error {
		over()
		<-done
		stopped()
		switch {
		case c.severed.Load():
			return cmp.Or(ctx.Err(), err, driver.ErrBadConn)
		case canceled:
			// A cancel that came as the statement ended is kept for the next one.
			_, _ = c.Connection.ExecContext(context.Background(), "BEGIN NULL; END;", nil)
		}
		if !heard && !c.kept {
			c.stray.Store(true)
		}
		return err
	}
}

// answeredBy closes the connection under a commit that has no answer as ctx ends, a customer's own session too: nothing
// stops a commit. What it returns is watch's.
func (c *watched) answeredBy(ctx context.Context) func(error) error {
	closed := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(closed)
		c.severed.Store(true)
		_ = c.line.Close()
	})
	return func(err error) error {
		if !stop() {
			<-closed
		}
		return err
	}
}

// outlasts waits for d, and reports a statement that has not returned by then.
func outlasts(returned context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-returned.Done():
		return false
	case <-timer.C:
		return true
	}
}

// undone is a statement that leaves nothing behind where its connection closes as it runs.
func (c *watched) undone(query string) bool {
	word := strings.ToUpper(query[:min(len("INSERT"), len(query))])
	switch word {
	case "SELECT":
		return true
	case "INSERT", "UPDATE", "DELETE":
		return c.holds.Load()
	}
	return strings.HasPrefix(word, "MERGE") && c.holds.Load()
}

// cancel stops the statement from a session of its own, and reports one that Oracle took, or may have, and whether it
// answered.
func (c *watched) cancel(returned context.Context) (taken, heard bool) {
	if c.connector.refused.Load() {
		return false, true
	}
	ctx, stop := context.WithTimeout(context.Background(), severAfter-cancelAfter)
	defer stop()
	second, err := c.connector.OracleConnector.Connect(ctx)
	if err != nil {
		return false, true
	}
	defer func() { _ = second.Close() }()
	execer, ok := second.(driver.ExecerContext)
	if !ok || returned.Err() != nil {
		return false, true
	}
	p := c.SessionProperties
	_, err = execer.ExecContext(ctx, "ALTER SYSTEM CANCEL SQL "+engine.Literal(p["AUTH_SESSION_ID"]+", "+p["AUTH_SERIAL_NUM"]+", @"+p["AUTH_SC_INSTANCE_ID"]), nil)
	var refused *network.OracleError
	if errors.As(err, &refused) && refused.ErrCode == 1031 {
		c.connector.refused.Store(true)
	}
	return refused == nil, refused != nil || err == nil
}
