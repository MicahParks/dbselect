package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"

	"zombiezen.com/go/sqlite"

	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

// toldBy are the pragmas whose argument names what they tell of. Any other's is a setting.
var toldBy = []string{
	"table_info", "table_xinfo", "table_list", "index_list", "index_info", "index_xinfo", "foreign_key_list",
	"foreign_key_check", "integrity_check", "quick_check",
}

// readOnly brackets a read-only query. SQLite has no read-only transaction: query_only refuses a write, a limit of no
// attached databases refuses ATTACH, which would open another file to read, and the authorizer refuses a pragma that
// sets anything. query_only lets those through: one rewrites the file for another journal, and others would stay on the
// connection, with foreign keys off for the next write, or on the whole process.
func readOnly(ctx context.Context, c *sql.Conn, _ string) (func(context.Context) error, error) {
	var restore func(context.Context) error
	var err error
	far(c, func(f *farConn) { restore, err = f.holdReadOnly(ctx) })
	if restore != nil {
		return func(ctx context.Context) (err error) {
			far(c, func(*farConn) { err = restore(ctx) })
			return err
		}, err
	}
	limit := func(databases int32) (was int32) {
		_ = c.Raw(func(driverConn any) error {
			was = driverConn.(*conn).raw.Limit(sqlite.LimitAttached, databases)
			return nil
		})
		return was
	}
	attached := limit(0)
	statements, err := sqldb.Bracket([]string{"PRAGMA query_only = ON"}, []string{"PRAGMA query_only = OFF"})(ctx, c)
	if err == nil {
		err = authorize(c, sqlite.AuthorizeFunc(tells))
	}
	return func(ctx context.Context) error {
		limit(attached)
		return errors.Join(authorize(c, nil), statements(ctx))
	}, err
}

func authorize(c *sql.Conn, by sqlite.Authorizer) error {
	return c.Raw(func(driverConn any) error {
		closingMu.Lock()
		defer closingMu.Unlock()
		opened := driverConn.(*conn)
		opened.reading = by != nil
		return opened.raw.SetAuthorizer(by)
	})
}

func tells(a sqlite.Action) sqlite.AuthResult {
	if a.Type() != sqlite.OpPragma {
		return sqlite.AuthResultOK
	}
	name := strings.ToLower(a.Pragma())
	if a.PragmaArg() != "" && !slices.Contains(toldBy, name) || slices.Contains([]string{"wal_checkpoint", "optimize", "incremental_vacuum", "shrink_memory"}, name) {
		return sqlite.AuthResultDeny
	}
	return sqlite.AuthResultOK
}
