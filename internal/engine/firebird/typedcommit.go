package firebird

import (
	"database/sql"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// commits is sqldb.Kit's.
func commits(c *sql.Conn, query string, syntax sqlsplit.Syntax) engine.Commits {
	held := true
	_ = c.Raw(func(driverConn any) error {
		if conn, ok := driverConn.(*conn); ok {
			held = conn.holding()
		}
		return nil
	})
	return commitsIn(query, syntax, held)
}

// commitsIn is what query commits on a connection that holds a transaction or none.
func commitsIn(query string, syntax sqlsplit.Syntax, held bool) engine.Commits {
	words := leadingWords(query)
	switch {
	case len(words) > 0 && words[0] == "COMMIT":
		if held {
			return engine.IsCommit
		}
		return engine.CommitsNothing
	case held, !engine.MayWrite(query, syntax):
		return engine.CommitsNothing
	}
	return engine.CommitsItself
}
