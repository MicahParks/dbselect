package sqlite

import (
	"database/sql"
	"strings"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// commits is sqldb.Kit's.
func commits(c *sql.Conn, query string, syntax sqlsplit.Syntax) engine.Commits {
	open := false
	_ = c.Raw(func(driverConn any) error {
		switch driverConn := driverConn.(type) {
		case *conn:
			open = !driverConn.raw.AutocommitEnabled()
		case *farConn:
			open, _ = driverConn.transaction()
		}
		return nil
	})
	return commitsIn(query, syntax, open)
}

// commitsIn is what query commits on a connection with a transaction open or none.
func commitsIn(query string, syntax sqlsplit.Syntax, open bool) engine.Commits {
	words := sqlsplit.Words(query, syntax, 1)
	if len(words) == 0 {
		return engine.CommitsNothing
	}
	switch first := strings.ToUpper(words[0]); {
	case open && (first == "COMMIT" || first == "END"):
		return engine.IsCommit
	case open && first == "RELEASE":
		// That of a savepoint which began the transaction commits it.
		return engine.CommitsItself
	case open, !engine.MayWrite(query, syntax):
		return engine.CommitsNothing
	}
	return engine.CommitsItself
}

// RunCommits is engine.CommitTeller's.
func (c console) RunCommits() engine.RunCommits {
	return c.Console.(engine.CommitTeller).RunCommits()
}
