package oracle

import (
	"context"
	"database/sql"
	"slices"
	"strings"

	"github.com/sijms/go-ora/v3/network"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// staysIn begin a statement that leaves an open transaction open, or takes it back. Oracle commits before and after a
// schema change, and a block or a procedure may commit wherever it likes.
var staysIn = []string{"SELECT", "WITH", "INSERT", "UPDATE", "DELETE", "MERGE", "LOCK", "SAVEPOINT", "ROLLBACK", "EXPLAIN", "SET"}

// commits is sqldb.Kit's.
func commits(c *sql.Conn, query string, syntax sqlsplit.Syntax) engine.Commits {
	holds := true
	_ = c.Raw(func(driverConn any) error {
		if conn, ok := driverConn.(*watched); ok {
			holds = conn.holds.Load()
		}
		return nil
	})
	return commitsIn(query, syntax, holds)
}

// commitsIn is what query commits in a session that holds what it writes, as a query tab's does, or keeps each write.
func commitsIn(query string, syntax sqlsplit.Syntax, holds bool) engine.Commits {
	words := sqlsplit.Words(query, syntax, 2)
	if len(words) == 0 {
		return engine.CommitsNothing
	}
	switch first := strings.ToUpper(words[0]); {
	case first == "COMMIT":
		return engine.IsCommit
	case first == "ALTER" && len(words) > 1 && strings.EqualFold(words[1], "SESSION"):
		return engine.CommitsNothing
	case !slices.Contains(staysIn, first):
		return engine.MayCommit
	case holds, !engine.MayWrite(query, syntax):
		return engine.CommitsNothing
	}
	return engine.CommitsItself
}

// stoppedBy has the server's break of the connection's next statement follow stop, as go-ora's own context has it, but
// for a statement whose answer go-ora then passes on. What it returns is called as the statement returns.
func (c *watched) stoppedBy(stop context.Context) func() {
	session, ok := c.GetSession().(*network.Session)
	if !ok {
		return func() {}
	}
	done := session.StartContext(stop)
	return func() {
		session.EndContext(done)
		if session.TakeBreak() {
			// The server keeps a break that came after the answer for what is sent next.
			_ = c.Ping(context.Background())
		}
	}
}
