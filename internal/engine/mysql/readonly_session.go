package mysql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/go-sql-driver/mysql"

	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

// errNotHeld refuses a read-only connection to a server whose sessions write on all the same.
var errNotHeld = errors.New("this server doesn't hold a session to reading, so a read-only connection here could still write: turn Read-only off, and connect with a login that can't write")

// notSupported is the server's error number for what its version doesn't support.
const notSupported = 1235

// holdsReading checks that SET SESSION TRANSACTION READ ONLY, which opened the connection, took. Vitess answers it OK
// and changes nothing. TiDB refuses it, or where tidb_enable_noop_functions is on takes it, says it did, and writes on:
// it is known by a variable of its own, since its server-version setting may give it any version.
func holdsReading(ctx context.Context, db *sql.DB) error {
	held, tidb := false, false
	err := sqldb.Each(ctx, db, "SHOW SESSION VARIABLES WHERE Variable_name IN ('transaction_read_only', 'tx_read_only', 'tidb_current_ts')", nil, func(rows *sql.Rows) error {
		var name, value string
		if err := rows.Scan(&name, &value); err != nil {
			return err
		}
		tidb = tidb || strings.EqualFold(name, "tidb_current_ts")
		held = held || strings.EqualFold(value, "ON")
		return nil
	})
	switch {
	case err != nil:
		return fmt.Errorf("failed to read whether the session is read-only: %w", err)
	case !held, tidb:
		return errNotHeld
	}
	return nil
}

// refusedReading is err as errNotHeld where the server refused to make the session read-only.
func refusedReading(err error) error {
	var refused *mysql.MySQLError
	if errors.As(err, &refused) && refused.Number == notSupported {
		return errNotHeld
	}
	return err
}
