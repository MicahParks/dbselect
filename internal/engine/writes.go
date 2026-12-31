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
// ANALYZE runs nothing, and a PL/SQL block runs whatever it calls. A function a query calls is not seen, so it guards against a slip, not a writer.
func MayWrite(sql string, syntax sqlsplit.Syntax) bool {
	words := sqlsplit.Words(sql, syntax, 1<<20)
	if len(words) == 0 {
		return false
	}
	for i := range words {
		words[i] = strings.ToUpper(words[i])
	}
	if !slices.Contains(readLeads, words[0]) || sqlsplit.HidesCode(sql, syntax) {
		return true
	}
	if syntax.SlashUnits && (words[0] == "BEGIN" || words[0] == "DECLARE") {
		return true
	}
	if words[0] == "EXPLAIN" && !slices.Contains(words, "ANALYZE") {
		return false
	}
	return slices.ContainsFunc(words[1:], func(w string) bool { return slices.Contains(writes, w) })
}

// rowLeads begin a statement that returns rows and leaves its session as it was.
var rowLeads = []string{"SELECT", "WITH", "TABLE", "VALUES", "SHOW", "DESCRIBE", "DESC", "EXPLAIN"}

// OnlyReads reports a statement that returns rows and changes nothing by its words, its session's settings
// included, which MayWrite lets pass: SET GLOBAL changes a server.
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
