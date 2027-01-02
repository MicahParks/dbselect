package mysql

import (
	"database/sql"
	"math"
	"slices"
	"strings"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

var (
	// staysIn begin a statement that leaves an open transaction open, or takes it back. Any other may commit it: a
	// schema change, a BEGIN, a LOCK TABLES, and a CALL among them.
	staysIn = []string{
		"SELECT", "WITH", "TABLE", "VALUES", "INSERT", "REPLACE", "UPDATE", "DELETE", "LOAD", "DO", "HANDLER", "SHOW",
		"DESCRIBE", "DESC", "EXPLAIN", "HELP", "USE", "SAVEPOINT", "ROLLBACK", "RELEASE", "PREPARE", "DEALLOCATE",
		"SIGNAL", "RESIGNAL", "GET", "KILL",
	}
	// runsCode begin a statement that runs others, each of which may commit.
	runsCode = []string{"CALL", "EXECUTE", "BEGIN", "IF", "CASE", "FOR", "WHILE", "LOOP", "REPEAT"}
)

// commits is sqldb.Kit's.
func commits(c *sql.Conn, query string, syntax sqlsplit.Syntax) engine.Commits {
	open, auto := true, false
	_ = c.Raw(func(driverConn any) error {
		conn, ok := driverConn.(*conn)
		if !ok {
			return nil
		}
		var err error
		if open, err = conn.has(statusInTrans); err == nil {
			auto, err = conn.has(statusAutocommit)
		}
		return err
	})
	return commitsIn(query, syntax, open, auto)
}

// commitsIn is what query commits in a session with a transaction open or none, whose autocommit is auto.
func commitsIn(query string, syntax sqlsplit.Syntax, open, auto bool) engine.Commits {
	if sqlsplit.HidesCode(query, syntax) {
		return engine.MayCommit
	}
	words := sqlsplit.Words(query, syntax, math.MaxInt)
	for i := range words {
		words[i] = strings.ToUpper(words[i])
	}
	word := func(i int) string {
		if i < len(words) {
			return words[i]
		}
		return ""
	}
	first, second := word(0), word(1)
	switch {
	case first == "":
		return engine.CommitsNothing
	case first == "XA" && (second == "COMMIT" || second == "PREPARE"):
		// A prepared transaction outlives its connection as a committed one does.
		return engine.IsCommit
	case first == "XA":
		return engine.CommitsNothing
	case first == "COMMIT" && open:
		return engine.IsCommit
	case first == "COMMIT":
		return engine.CommitsNothing
	case slices.Contains(runsCode, first) && (first != "BEGIN" || second == "NOT"), first == "SET" && second == "STATEMENT":
		return engine.MayCommit
	case first == "SET" && open:
		// One that turns autocommit on commits.
		if slices.Contains(words, "AUTOCOMMIT") || slices.Contains(words, "@@AUTOCOMMIT") || slices.Contains(words, "PASSWORD") {
			return engine.MayCommit
		}
		return engine.CommitsNothing
	case open:
		if slices.Contains(staysIn, first) || (first == "CREATE" || first == "DROP") && second == "TEMPORARY" {
			return engine.CommitsNothing
		}
		return engine.MayCommit
	case !engine.MayWrite(query, syntax), !auto && slices.Contains(staysIn, first):
		return engine.CommitsNothing
	}
	return engine.CommitsItself
}
