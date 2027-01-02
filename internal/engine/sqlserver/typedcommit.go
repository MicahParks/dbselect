package sqlserver

import (
	"database/sql"
	"math"
	"reflect"
	"slices"
	"strings"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

var (
	// rowWrites begin a statement that keeps all of its changes or none, and counts them.
	rowWrites = []string{"INSERT", "UPDATE", "DELETE", "MERGE"}
	// batchParts begin another statement of a batch, which needs no semicolon before it, where one of rowWrites begins it.
	batchParts = append([]string{"EXEC", "EXECUTE", "CREATE", "ALTER", "DROP", "TRUNCATE", "GRANT", "REVOKE", "FETCH"}, statementLeads...)
	// stated are the words that begin a batch which calls no procedure by its name alone.
	stated = append([]string{"SELECT", "WITH", "INSERT", "UPDATE", "DELETE", "MERGE", "KILL", "DUMP", "LOAD"}, batchParts...)
)

// commits is sqldb.Kit's.
func commits(c *sql.Conn, query string, syntax sqlsplit.Syntax) engine.Commits {
	open := true
	_ = c.Raw(func(driverConn any) error {
		// go-mssqldb keeps the transaction the server last told it of, and does not export it.
		sess := reflect.Indirect(reflect.ValueOf(driverConn)).FieldByName("sess")
		if sess.Kind() == reflect.Pointer && !sess.IsNil() {
			if id := sess.Elem().FieldByName("tranid"); id.IsValid() && id.CanUint() {
				open = id.Uint() != 0
			}
		}
		return nil
	})
	return commitsIn(query, syntax, open)
}

// commitsIn is what the batch query commits in a session with a transaction open or none.
func commitsIn(query string, syntax sqlsplit.Syntax, open bool) engine.Commits {
	words := sqlsplit.Words(query, syntax, math.MaxInt)
	for i := range words {
		words[i] = strings.ToUpper(words[i])
	}
	has := func(of ...string) bool {
		return slices.ContainsFunc(words, func(w string) bool { return slices.Contains(of, w) })
	}
	switch {
	case len(words) == 0 && !sqlsplit.HidesCode(query, syntax):
		return engine.CommitsNothing
	case loneCommit(words) && !sqlsplit.HidesCode(query, syntax):
		if open {
			return engine.IsCommit
		}
		return engine.CommitsNothing
	case has("COMMIT", "EXEC", "EXECUTE"), sqlsplit.HidesCode(query, syntax), !slices.Contains(stated, words[0]):
		return engine.MayCommit
	case !engine.MayWrite(query, syntax):
		return engine.CommitsNothing
	case open:
		// What follows a ROLLBACK is in no transaction.
		if has("ROLLBACK") {
			return engine.MayCommit
		}
		return engine.CommitsNothing
	case words[0] == "BEGIN" && has("TRAN", "TRANSACTION") && !has("ROLLBACK"):
		return engine.CommitsNothing
	}
	writes := 0
	for _, w := range words {
		if slices.Contains(rowWrites, w) {
			writes++
		}
	}
	if (words[0] == "WITH" || slices.Contains(rowWrites, words[0])) && writes == 1 && !has(batchParts...) {
		return engine.CommitsItself
	}
	return engine.MayCommit
}

// loneCommit reports a batch that is a COMMIT and no more: of a transaction with its name, and with DELAYED_DURABILITY.
func loneCommit(words []string) bool {
	if len(words) == 0 || words[0] != "COMMIT" {
		return false
	}
	rest := words[1:]
	if len(rest) > 0 && rest[0] == "WORK" {
		rest = rest[1:]
	} else if len(rest) > 0 && (rest[0] == "TRAN" || rest[0] == "TRANSACTION") {
		if rest = rest[1:]; len(rest) > 0 && rest[0] != "WITH" && !slices.Contains(stated, rest[0]) {
			rest = rest[1:]
		}
	}
	return len(rest) == 0 || len(rest) == 3 && rest[0] == "WITH" && rest[1] == "DELAYED_DURABILITY"
}
