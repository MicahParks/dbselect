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

// batchWrites are T-SQL's own, each a word it reserves but RECEIVE. A batch needs no semicolon between its statements, so
// one may follow any other, a SET or a USE among them. OPENQUERY and its kin send another server a text of their own.
var batchWrites = []string{
	"BACKUP", "RESTORE", "DBCC", "DENY", "SHUTDOWN", "RECONFIGURE", "WRITETEXT", "UPDATETEXT", "CHECKPOINT", "SETUSER",
	"RECEIVE", "OPENQUERY", "OPENROWSET", "OPENDATASOURCE",
}

// batchPairs are T-SQL's statements of words it does not reserve, which name a column as well.
var batchPairs = []string{
	"ENABLE TRIGGER", "DISABLE TRIGGER", "SEND ON", "MOVE CONVERSATION", "END CONVERSATION", "GET CONVERSATION",
	"BEGIN CONVERSATION", "BEGIN DIALOG", "ADD SIGNATURE", "ADD COUNTER",
}

// kept follow a SET of what outlasts the session: a login's password or default role, a server's or a cluster's setting,
// and Firebird's sequences and index statistics. MariaDB's SET STATEMENT runs the statement after its FOR.
var kept = []string{"PASSWORD", "DEFAULT", "GLOBAL", "PERSIST", "PERSIST_ONLY", "CLUSTER", "GENERATOR", "STATISTICS", "STATEMENT"}

// keptLater are those that a SET of several settings may name after its first.
var keptLater = []string{"GLOBAL", "PERSIST", "PERSIST_ONLY"}

// setKeeps reports a SET of what outlasts the session. words are in upper case.
func setKeeps(words []string, syntax sqlsplit.Syntax) bool {
	if syntax.GoBatches {
		// T-SQL's SET STATISTICS is the session's, and @global a variable.
		return false
	}
	return len(words) > 1 && slices.Contains(kept, words[1]) ||
		syntax.CodeInComments && slices.ContainsFunc(words, func(w string) bool { return slices.Contains(keptLater, w) })
}

// measured are the words that make an EXPLAIN run its statement: PostgreSQL takes the second for the first.
var measured = []string{"ANALYZE", "ANALYSE"}

// runsNothing reports sql, which begins with EXPLAIN, as one that only plans. PostgreSQL takes an option in quotes too:
// EXPLAIN ("analyze").
func runsNothing(sql string, syntax sqlsplit.Syntax) bool {
	_, rest := sqlsplit.CutLead(sql, syntax, "EXPLAIN")
	if options, _, ok := sqlsplit.CutParens(rest, syntax); ok && slices.ContainsFunc(sqlsplit.Names(options, syntax), func(n sqlsplit.Name) bool { return n.Quoted }) {
		return false
	}
	return !slices.ContainsFunc(measured, func(word string) bool { return sqlsplit.HasWord(sql, syntax, word) })
}

// rowLocks are words of a read that locks the rows it reads and holds no word of writes, as FOR UPDATE and LOCK
// IN SHARE MODE do: FOR SHARE and FOR KEY SHARE, and SQL Server's table hints that take or keep a lock.
var rowLocks = []string{"SHARE", "HOLDLOCK", "UPDLOCK", "XLOCK", "TABLOCK", "TABLOCKX", "SERIALIZABLE", "REPEATABLEREAD"}

// LocksRows reports a read that may lock the rows it reads, by its words outside quotes and comments in syntax.
// Ended before its last row, it would lock only the rows read.
func LocksRows(sql string, syntax sqlsplit.Syntax) bool {
	return slices.ContainsFunc(sqlsplit.Words(sql, syntax, 1<<20), func(word string) bool {
		return slices.Contains(rowLocks, strings.ToUpper(word))
	})
}

// MayWrite reports a statement that may change what the database holds, by its words outside quotes and
// comments in syntax: all but one that begins as a read and holds no word that writes. An EXPLAIN without
// ANALYZE runs nothing, and a PL/SQL block and MariaDB's BEGIN NOT ATOMIC run whatever they hold. A function a query
// calls is not seen, so it guards against a slip, not a writer.
func MayWrite(sql string, syntax sqlsplit.Syntax) bool {
	words := sqlsplit.Words(sql, syntax, 1<<20)
	for i := range words {
		words[i] = strings.ToUpper(words[i])
	}
	switch {
	case sqlsplit.HidesCode(sql, syntax):
		return true
	case len(words) == 0:
		return false
	case !slices.Contains(readLeads, words[0]):
		return true
	}
	second := ""
	if len(words) > 1 {
		second = words[1]
	}
	switch lead := words[0]; {
	case syntax.SlashUnits && (lead == "BEGIN" || lead == "DECLARE"),
		lead == "BEGIN" && second == "NOT",
		// MySQL's replication, and a transaction that another session prepared.
		lead == "START" && second != "TRANSACTION",
		(lead == "COMMIT" || lead == "ROLLBACK") && second == "PREPARED",
		lead == "SET" && setKeeps(words, syntax):
		return true
	case lead == "EXPLAIN" && runsNothing(sql, syntax):
		return false
	case lead == "EXPLAIN" && slices.Contains(words, "REFRESH"):
		return true
	}
	if syntax.GoBatches {
		for i, w := range words {
			if slices.Contains(batchWrites, w) || i > 0 && slices.Contains(batchPairs, words[i-1]+" "+w) {
				return true
			}
		}
	}
	return slices.ContainsFunc(words[1:], func(w string) bool { return slices.Contains(writes, w) })
}

// rowLeads begin a statement that returns rows and leaves its session as it was.
var rowLeads = []string{"SELECT", "WITH", "TABLE", "VALUES", "SHOW", "DESCRIBE", "DESC", "EXPLAIN"}

// OnlyReads reports a statement that returns rows and changes nothing by its words, its session's settings
// included, which MayWrite lets pass.
func OnlyReads(sql string, syntax sqlsplit.Syntax) bool {
	words := sqlsplit.Words(sql, syntax, 1<<20)
	return len(words) > 0 && slices.Contains(rowLeads, strings.ToUpper(words[0])) && !takesNext(words) && !MayWrite(sql, syntax)
}

// takesNext reports a sequence moved on, as NEXT VALUE FOR s or as s.NEXTVAL: no rollback takes that back.
func takesNext(words []string) bool {
	for i, w := range words {
		if strings.EqualFold(w, "NEXTVAL") || i+2 < len(words) && strings.EqualFold(strings.Join(words[i:i+3], " "), "NEXT VALUE FOR") {
			return true
		}
	}
	return false
}
