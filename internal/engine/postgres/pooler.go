package postgres

import (
	"math"
	"slices"
	"strings"

	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// pooledRefusal is a statement a connection through a pooler refuses: what it leaves on the server's connection
// outlasts the transaction, and a pooler in transaction mode lends that connection to other clients after it and
// this console's next transaction to whichever of its connections is free.
type pooledRefusal struct {
	message string
	hint    string
}

func (r *pooledRefusal) Error() string {
	return r.message
}

// sessionLocks are the advisory locks a session holds past its transaction.
var sessionLocks = []string{
	"pg_advisory_lock", "pg_advisory_lock_shared", "pg_try_advisory_lock", "pg_try_advisory_lock_shared",
	"pg_advisory_unlock", "pg_advisory_unlock_shared", "pg_advisory_unlock_all",
}

// pooled is why a connection through a pooler refuses sql, nil where it runs: a SET or RESET, LISTEN, a prepared
// statement, DISCARD, a cursor WITH HOLD, a session's advisory lock, and a temporary object, unless it is a table
// made in a transaction ON COMMIT DROP. What a function sets is not seen. syntax is how the session reads sql.
func pooled(sql string, syntax sqlsplit.Syntax, inTransaction bool) *pooledRefusal {
	words := sqlsplit.Words(sql, syntax, math.MaxInt)
	for i := range words {
		words[i] = strings.ToUpper(words[i])
	}
	word := func(i int) string {
		if i < len(words) {
			return words[i]
		}
		return ""
	}
	follows := func(seq ...string) bool {
		for i := range words {
			if slices.Equal(words[i:min(i+len(seq), len(words))], seq) {
				return true
			}
		}
		return false
	}
	switch first := word(0); {
	case first == "SET" && !slices.Contains([]string{"LOCAL", "TRANSACTION", "CONSTRAINTS"}, word(1)), first == "RESET":
		return &pooledRefusal{
			message: "through a connection pooler, " + first + " changes the server connection the pooler lent this statement, which outlasts its transaction and goes to other clients",
			hint:    "Use SET LOCAL inside a transaction: it lasts until the transaction ends.",
		}
	case first == "LISTEN" || first == "UNLISTEN":
		return &pooledRefusal{
			message: "through a connection pooler, LISTEN waits on a server connection the pooler lends to other clients between transactions: no notification would reach this console",
			hint:    "Listen on a connection that reaches the server directly.",
		}
	case first == "PREPARE" && word(1) != "TRANSACTION", first == "DEALLOCATE":
		return &pooledRefusal{
			message: "through a connection pooler, a prepared statement is kept by a server connection the pooler lends to other clients between transactions",
			hint:    "Run the statement itself.",
		}
	case first == "DISCARD":
		return &pooledRefusal{
			message: "through a connection pooler, DISCARD resets a server connection the pooler lends to other clients, and holds nothing of this console's",
			hint:    "The pooler resets its server connections itself.",
		}
	case first == "DECLARE" && follows("WITH", "HOLD"):
		return &pooledRefusal{
			message: "through a connection pooler, a cursor WITH HOLD outlasts its transaction on a server connection the pooler lends to other clients",
			hint:    "Declare it WITHOUT HOLD inside a transaction.",
		}
	}
	for _, n := range sqlsplit.Names(sql, syntax) {
		if n.Called && slices.Contains(sessionLocks, strings.ToLower(n.Text)) {
			return &pooledRefusal{
				message: "through a connection pooler, " + strings.ToLower(n.Text) + " is the session's, which outlasts the transaction on a server connection the pooler lends to other clients",
				hint:    "Use pg_advisory_xact_lock inside a transaction: the transaction's end releases it.",
			}
		}
	}
	temp := func(w string) bool { return w == "TEMP" || w == "TEMPORARY" }
	kind := 1
	if word(1) == "OR" && word(2) == "REPLACE" {
		kind = 3
	}
	if word(kind) == "GLOBAL" || word(kind) == "LOCAL" {
		kind++
	}
	creates := word(0) == "CREATE" && temp(word(kind))
	selects := (word(0) == "SELECT" || word(0) == "WITH") && (follows("INTO", "TEMP") || follows("INTO", "TEMPORARY"))
	if !creates && !selects {
		return nil
	}
	if inTransaction && follows("ON", "COMMIT", "DROP") {
		return nil
	}
	return &pooledRefusal{
		message: "through a connection pooler, a temporary object lasts for the session of a server connection the pooler lends to other clients after the transaction, and this console's next transaction may run on another",
		hint:    "Make a temporary table inside a transaction, ON COMMIT DROP.",
	}
}
