package sqlite

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"math"
	"strconv"

	"modernc.org/libc"
	lib "modernc.org/sqlite/lib"
	"zombiezen.com/go/sqlite"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

// Host readies a new connection to a database that is no file: one in memory, whose tables it serves as virtual
// ones. Whatever it lets a statement do is all one can: it sets the authorizer last.
type Host func(ctx context.Context, raw *sqlite.Conn) (Hosted, error)

// Hosted is a host's part of one connection.
type Hosted interface {
	// Begin is told of each statement before it is prepared, with the context it runs under.
	Begin(ctx context.Context)
	// Failed is why the host ended the statement begun last, nil where SQLite did or it went on.
	Failed() error
	// Ended is asked once after a statement's last row, or the last that was wanted: an error is of rows that are none.
	Ended() error
	// Again reports that a statement SQLite refused may be taken now: the host has since made what it named.
	Again(err error) bool
}

// OpenHosted opens a database whose tables a host serves. It holds no transaction, and its host alone holds it
// read-only.
func OpenHosted(ctx context.Context, host Host, info engine.Info) (*DB, error) {
	source := connector{host: host}
	d := &DB{db: sql.OpenDB(source), info: info}
	d.db.SetConnMaxIdleTime(idleFor)
	kit := d.kit()
	kit.NoTransactions, kit.Checks = true, true
	kit.ReadOnly = func(context.Context, *sql.Conn, string) (func(context.Context) error, error) {
		return func(context.Context) error { return nil }, nil
	}
	d.Runner = sqldb.New(d.db, source, kit)
	d.info.ServerVersion = sqlite.Version
	return d, nil
}

func (c connector) connectHosted(ctx context.Context) (driver.Conn, error) {
	raw, err := sqlite.OpenConn(":memory:", sqlite.OpenReadWrite, sqlite.OpenMemory)
	if err != nil {
		return nil, refused(err, "")
	}
	opened := &conn{raw: raw}
	// A sort that outgrows its memory spills to a temporary file by default: the rows would reach the disk.
	if _, err = opened.ExecContext(ctx, "PRAGMA temp_store = MEMORY", nil); err == nil {
		raw.Limit(sqlite.LimitAttached, 0)
		opened.hosted, err = c.host(ctx, raw)
	}
	if err != nil {
		_ = raw.Close()
		return nil, err
	}
	return opened, nil
}

// float is a float's text: SQLite's own, but on a hosted database the shortest that reads back as the same float, so
// a number a host's table holds comes out with the digits it went in with.
func (c *conn) float(stmt *sqlite.Stmt, i int) string {
	if c.hosted == nil {
		return stmt.ColumnText(i)
	}
	f := stmt.ColumnFloat(i)
	if f != 0 && (math.Abs(f) < 1e-6 || math.Abs(f) >= 1e21) {
		return strconv.FormatFloat(f, 'g', -1, 64)
	}
	return strconv.FormatFloat(f, 'f', -1, 64)
}

// The library is built to count no memory, which has to change before its first connection.
func init() {
	tls := libc.NewTLS()
	defer tls.Close()
	list := libc.NewVaList(int32(1))
	defer libc.Xfree(tls, list)
	lib.Xsqlite3_config(tls, lib.SQLITE_CONFIG_MEMSTATUS, list)
}

// MemoryUsed is what SQLite holds in memory, in every connection of this process.
func MemoryUsed() int64 {
	tls := libc.NewTLS()
	defer tls.Close()
	return int64(lib.Xsqlite3_memory_used(tls))
}

// EachInteger hands fn the one integer of each row a statement of the app's returns.
func (d *DB) EachInteger(ctx context.Context, query string, fn func(n int64)) error {
	return d.each(ctx, query, nil, func(rows *sql.Rows) error {
		var n int64
		if err := rows.Scan(&n); err != nil {
			return err
		}
		fn(n)
		return nil
	})
}
