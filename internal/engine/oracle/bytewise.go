package oracle

import (
	"cmp"
	"context"
	"database/sql"
	"database/sql/driver"
	"strings"
	"time"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

// textOrder is a session's NLS_COMP and NLS_SORT. A login's own may compare and sort text by a language's rules, under
// which two keys are one: BINARY_CI takes a for A. The statements the app makes go by the text's bytes, as a key and a
// foreign key do, and leave the session as it is, since the customer's conditions, views, and triggers run in it too.
type textOrder struct {
	comp, sort string
}

const binaryOrder = "BINARY"

func (t textOrder) compares() bool { return t.comp != binaryOrder && t.comp != "" }

func (t textOrder) sorts() bool { return t.sort != binaryOrder && t.sort != "" }

// linguistic is a session that does not go by the bytes already.
func (t textOrder) linguistic() bool { return t.compares() || t.sorts() }

func binary(expr string) string { return expr + " COLLATE BINARY" }

// byLanguage is a column whose text compares as the session says: one of text with no collation of its own.
func byLanguage(declared, collation string) bool {
	name, _, _ := strings.Cut(declared, "(")
	switch name {
	case "VARCHAR2", "NVARCHAR2", "CHAR", "NCHAR":
		collation = strings.TrimSpace(collation)
		return collation == "" || collation == "USING_NLS_COMP"
	}
	return false
}

// querier reads the dictionary.
type querier interface {
	sqldb.Queryer
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// catalog runs fn, which reads the dictionary alone, in a session that compares text by its bytes: by a language's
// rules the tables a and A are one, and no index of the dictionary is used.
func (d *DB) catalog(ctx context.Context, fn func(q querier) error) error {
	if !d.text.compares() {
		return fn(d.db)
	}
	conn, release, err := d.catalogConn(ctx)
	if err != nil {
		return err
	}
	defer release()
	return fn(conn)
}

// catalogConn is a connection of the pool for catalog, which release hands back with the session's own settings.
func (d *DB) catalogConn(ctx context.Context) (conn *sql.Conn, release func(), err error) {
	if conn, err = d.db.Conn(ctx); err != nil {
		return nil, nil, err
	}
	if !d.text.compares() {
		return conn, func() { _ = conn.Close() }, nil
	}
	release = func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), settingsWait)
		defer cancel()
		if _, err := conn.ExecContext(ctx, d.text.own()); err != nil {
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		}
		_ = conn.Close()
	}
	if _, err = conn.ExecContext(ctx, bytesSession); err != nil {
		release()
		return nil, nil, err
	}
	return conn, release, nil
}

const (
	ownSession   = "ALTER SESSION SET NLS_COMP = "
	bytesSession = ownSession + "BINARY NLS_SORT = BINARY"
	settingsWait = 5 * time.Second
)

// own puts the session's own settings back.
func (t textOrder) own() string {
	return ownSession + engine.Literal(t.comp) + " NLS_SORT = " + engine.Literal(t.sort)
}

// byBytes is catalog on q, a transaction, between whose statements fn's run.
func (d *DB) byBytes(ctx context.Context, q sqldb.Queryer, fn func() error) error {
	tx, ok := q.(interface {
		ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	})
	if !ok || !d.text.compares() {
		return fn()
	}
	_, err := tx.ExecContext(ctx, bytesSession)
	if err == nil {
		err = fn()
	}
	// The session outlives the transaction. A canceled one has ended already, and its connection is closed (watched).
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), settingsWait)
	defer cancel()
	_, own := tx.ExecContext(ctx, d.text.own())
	return cmp.Or(err, own)
}

// oneRow is a row of the dictionary, read by Scan.
type oneRow func(dest ...any) error

func (r oneRow) Scan(dest ...any) error { return r(dest...) }

func (d *DB) one(ctx context.Context, query string, args ...any) oneRow {
	return func(dest ...any) error {
		return d.catalog(ctx, func(q querier) error { return q.QueryRowContext(ctx, query, args...).Scan(dest...) })
	}
}
