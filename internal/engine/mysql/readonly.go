package mysql

import (
	"cmp"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"slices"
	"strings"

	"github.com/go-sql-driver/mysql"

	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

var (
	errNotRead = errors.New("a read-only query is one statement that begins with SELECT, WITH, TABLE, VALUES, SHOW, DESCRIBE, EXPLAIN, ANALYZE SELECT, or CALL, and this one was not run")
	errInto    = errors.New("a read-only query writes no file and sets no variable, so SELECT … INTO was not run")
	errWrites  = errors.New("a read-only query changes no row, so one that holds a DELETE or an UPDATE was not run")
	errHidden  = errors.New("a read-only query holds no text the server runs out of a comment, as /*! … */ does, so it was not run")
	errNoCall  = errors.New("this server takes no XA transaction, as a Galera cluster takes none, so nothing here would keep a procedure from committing: a read-only query calls none")
)

// reads are what a read-only query may begin with, each a word the servers reserve: any other may be the label of a
// compound statement.
var reads = []string{"SELECT", "WITH", "TABLE", "VALUES", "SHOW", "DESCRIBE", "DESC", "EXPLAIN", "ANALYZE", "CALL"}

// mayRead refuses what is not plainly one statement that reads. The server's own refusal is the guard, and this
// keeps from it what could look for a way around: MariaDB runs a statement of its own settings (SET STATEMENT … FOR), one
// written as a string (EXECUTE IMMEDIATE), and a program (BEGIN NOT ATOMIC).
func mayRead(query string, syntax sqlsplit.Syntax) error {
	if sqlsplit.HidesCode(query, syntax) {
		return errHidden
	}
	words := sqlsplit.Words(query, syntax, 1<<20)
	for i := range words {
		words[i] = strings.ToUpper(words[i])
	}
	if len(words) == 0 || !slices.Contains(reads, words[0]) {
		return errNotRead
	}
	switch words[0] {
	case "SHOW", "CALL":
		return nil
	case "DESCRIBE", "DESC", "EXPLAIN":
		// Only a measured plan runs its statement.
		if len(words) < 2 || words[1] != "ANALYZE" {
			return nil
		}
		if !measures(query, syntax, "SELECT", "WITH", "TABLE", "VALUES") {
			return errNotRead
		}
	case "ANALYZE":
		if !measures(query, syntax, "SELECT", "WITH") {
			return errNotRead
		}
	}
	switch {
	case slices.Contains(words, "INTO"):
		return errInto
	case changesRows(query, syntax):
		return errWrites
	}
	return nil
}

// measures reports a query whose ANALYZE, after the format and the schema it may name, is of a statement that begins with
// one of leads. An INSERT may hold a SELECT, so nothing else may stand between.
func measures(query string, syntax sqlsplit.Syntax, leads ...string) bool {
	tokens := sqlsplit.Tokens(query, syntax)
	next := func() string {
		if len(tokens) == 0 {
			return ""
		}
		if tokens[0].Kind == sqlsplit.Quoted {
			return "`"
		}
		return strings.ToUpper(tokens[0].Text)
	}
	skip := func(n int) { tokens = tokens[min(n, len(tokens)):] }
	skip(1 + slices.IndexFunc(tokens, func(t sqlsplit.Token) bool { return strings.EqualFold(t.Text, "ANALYZE") }))
	if next() == "FORMAT" {
		skip(1)
		if next() == "=" {
			skip(1)
		}
		skip(1)
	}
	if next() == "FOR" {
		skip(3)
	}
	for next() == "(" {
		skip(1)
	}
	return slices.Contains(leads, next())
}

// changesRows reports a DELETE or an UPDATE, which WITH may begin. Both words are reserved: in a read, one follows FOR
// or a name's point. TiDB has no transaction that would refuse them.
func changesRows(query string, syntax sqlsplit.Syntax) bool {
	before := ""
	for _, t := range sqlsplit.Tokens(query, syntax) {
		word := strings.ToUpper(t.Text)
		if t.Kind == sqlsplit.Word && before != "." && (word == "DELETE" || word == "UPDATE" && before != "FOR") {
			return true
		}
		before = word
	}
	return false
}

// readOnly runs a read-only query inside an XA transaction of a read-only session, and puts back a session that may
// write. Inside one the server refuses every write, and all that would end the transaction or begin another: a COMMIT, a
// change of structure, a procedure's own transaction. Only its name ends it, which is made at random for each query.
// The session's setting alone would not do, nor a plain transaction: a statement can turn off the one and commit the other.
// An empty query is a routine the customer runs, which may hold a transaction of its own.
//
// A server that refuses XA, as a Galera cluster does, has nothing that holds: a compound statement commits the
// transaction, and a setting for one statement lets a DROP through. There the query runs only as a login that cannot
// write, and a vouched one in a plain transaction on mayRead's word.
func readOnly(session, mariadb, vouched bool, looked *looked) func(context.Context, *sql.Conn, string) (func(context.Context) error, error) {
	return func(ctx context.Context, conn *sql.Conn, query string) (func(context.Context) error, error) {
		var end []string
		restore := func(ctx context.Context) error {
			for _, statement := range end {
				if _, err := conn.ExecContext(ctx, statement); err != nil && !strings.HasPrefix(statement, "XA END") {
					return err
				}
			}
			return nil
		}
		if query != "" {
			syntax, err := syntaxOf(ctx, conn, query)
			if err != nil {
				return restore, err
			}
			if err := mayRead(query, syntax); err != nil {
				return restore, err
			}
		}
		if !session {
			end = []string{"SET SESSION TRANSACTION READ WRITE"}
		}
		var refused *mysql.MySQLError
		if _, err := conn.ExecContext(ctx, "SET SESSION TRANSACTION READ ONLY"); errors.As(err, &refused) && query != "" {
			// TiDB has no read-only transaction either: a login that only reads needs none.
			why := mayWrite(ctx, conn, mariadb, looked)
			switch {
			case why == "":
				return restore, nil
			case vouched:
				return restore, err
			}
			return restore, cmp.Or(ctx.Err(), notHeld(why))
		} else if err != nil || query == "" {
			return restore, err
		}
		id := make([]byte, 16)
		_, _ = rand.Read(id)
		name := "'dbselect-" + hex.EncodeToString(id) + "'"
		_, err := conn.ExecContext(ctx, "XA START "+name)
		switch {
		case err == nil:
			// The server refuses an XA END where the statement already lost the transaction, and the rollback ends it either way.
			end = append([]string{"XA END " + name, "XA ROLLBACK " + name}, end...)
			return restore, nil
		case !errors.As(err, &refused):
			return restore, err
		}
		if !vouched {
			if why := mayWrite(ctx, conn, mariadb, looked); why != "" {
				return restore, cmp.Or(ctx.Err(), notHeld(why))
			}
		}
		if lead := sqlsplit.Words(query, sqlsplit.MySQL, 1); strings.EqualFold(lead[0], "CALL") {
			return restore, errNoCall
		}
		if _, err := conn.ExecContext(ctx, "START TRANSACTION READ ONLY"); err != nil {
			return restore, err
		}
		end = append([]string{"ROLLBACK"}, end...)
		return restore, nil
	}
}
