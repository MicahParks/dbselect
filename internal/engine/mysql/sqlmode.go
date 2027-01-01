package mysql

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/go-sql-driver/mysql"

	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// syntaxOfMode is how a session of a sql_mode reads SQL. MariaDB's MSSQL mode quotes a name in brackets too.
func syntaxOfMode(mode string) sqlsplit.Syntax {
	syntax := sqlsplit.MySQL
	syntax.StringQuotes = !strings.Contains(mode, "ANSI_QUOTES")
	syntax.BackslashEscapes = !strings.Contains(mode, "NO_BACKSLASH_ESCAPES")
	syntax.Brackets = strings.Contains(mode, "MSSQL")
	return syntax
}

// syntaxOf is how conn's session reads text now: a statement may have set its sql_mode since it was opened. It asks only
// what text's quotes and backslashes turn on, and by a DO and not a SELECT of the mode, which would be the last result
// that the customer's own FOUND_ROWS() counts.
func syntaxOf(ctx context.Context, conn *sql.Conn, text string) (sqlsplit.Syntax, error) {
	syntax := sqlsplit.MySQL
	var err error
	if strings.Contains(text, `\`) {
		if syntax.BackslashEscapes, err = backslashEscapes(conn); err != nil {
			return syntax, err
		}
	}
	if strings.Contains(text, `"`) {
		name, err := readsName(ctx, conn, `"dbselect"`)
		if err != nil {
			return syntax, err
		}
		syntax.StringQuotes = !name
	}
	if strings.Contains(text, "[") {
		if syntax.Brackets, err = readsName(ctx, conn, "[dbselect]"); err != nil {
			return syntax, err
		}
	}
	return syntax, nil
}

func backslashEscapes(c *sql.Conn) (bool, error) {
	itself := false
	err := c.Raw(func(driverConn any) error {
		var err error
		itself, err = driverConn.(*conn).has(statusNoBackslashEscapes)
		return err
	})
	return !itself, err
}

// readsName reports quoted read as a column's name, which no DO finds.
func readsName(ctx context.Context, conn *sql.Conn, quoted string) (bool, error) {
	const unknownColumn, syntaxError = 1054, 1064
	_, err := conn.ExecContext(ctx, "DO "+quoted)
	var refused *mysql.MySQLError
	switch {
	case err == nil:
		return false, nil
	case errors.As(err, &refused) && refused.Number == unknownColumn:
		return true, nil
	case errors.As(err, &refused) && refused.Number == syntaxError:
		return false, nil
	}
	return false, err
}

// empty is the refusal of a /*! comment that holds code for another version alone.
func empty(err error) bool {
	const emptyQuery = 1065
	var refused *mysql.MySQLError
	return errors.As(err, &refused) && refused.Number == emptyQuery
}
