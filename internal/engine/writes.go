package engine

import (
	"slices"
	"strings"

	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// readLeads begin a statement that changes nothing the database holds, unless a word of writes follows.
var readLeads = []string{
	"SELECT", "WITH", "TABLE", "VALUES", "SHOW", "DESCRIBE", "DESC", "EXPLAIN", "EXISTS", "HELP", "USE", "SET",
	"BEGIN", "START", "COMMIT", "END", "ROLLBACK", "SAVEPOINT", "RELEASE", "FETCH", "CLOSE", "DECLARE",
}

// writes are words that write wherever they stand: a SELECT INTO a new table, a CTE that changes rows, a T-SQL
// batch's later statements, and a procedure that may write.
var writes = []string{
	"INSERT", "UPDATE", "DELETE", "MERGE", "UPSERT", "INTO", "CREATE", "ALTER", "DROP", "TRUNCATE", "RENAME",
	"GRANT", "REVOKE", "EXEC", "EXECUTE", "CALL", "COPY", "LOCK", "OPTIMIZE", "ATTACH", "DETACH", "KILL",
}

// MayWrite reports a statement that may change what the database holds, by its words outside quotes and
// comments in syntax: all but one that begins as a read and holds no word that writes. An EXPLAIN without
// ANALYZE runs nothing. A function a query calls is not seen, so it guards against a slip, not a writer.
func MayWrite(sql string, syntax sqlsplit.Syntax) bool {
	words := sqlsplit.Words(sql, syntax, 1<<20)
	if len(words) == 0 {
		return false
	}
	for i := range words {
		words[i] = strings.ToUpper(words[i])
	}
	if !slices.Contains(readLeads, words[0]) {
		return true
	}
	if words[0] == "EXPLAIN" && !slices.Contains(words, "ANALYZE") {
		return false
	}
	return slices.ContainsFunc(words[1:], func(w string) bool { return slices.Contains(writes, w) })
}
