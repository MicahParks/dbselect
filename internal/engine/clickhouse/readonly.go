package clickhouse

import (
	"errors"
	"slices"
	"strings"

	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

var errNotRead = errors.New("a read-only query is one statement that begins with SELECT, WITH, FROM, SHOW, DESCRIBE, EXPLAIN, EXISTS, or CHECK and holds no INSERT, and this one was not run")

var reads = []string{"SELECT", "WITH", "FROM", "SHOW", "DESCRIBE", "DESC", "EXPLAIN", "EXISTS", "CHECK"}

// mayRead refuses what the server lets through though readonly is set: an INSERT INTO FUNCTION, which writes a file or
// another server, a BACKUP, a RESTORE, which makes tables and fills them, and a KILL.
func mayRead(query string) error {
	words := sqlsplit.Words(query, sqlsplit.ClickHouse, 1<<20)
	if len(words) == 0 || !slices.Contains(reads, strings.ToUpper(words[0])) {
		return errNotRead
	}
	if slices.ContainsFunc(words, func(w string) bool { return strings.EqualFold(w, "INSERT") }) {
		return errNotRead
	}
	return nil
}
