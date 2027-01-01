package sqldb

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"time"

	"github.com/MicahParks/dbselect/internal/engine"
)

// briefly is how long one read of an index report may take.
const briefly = 10 * time.Second

// Briefly runs one read of an index report's on a connection of its own, which settings are set on and which is
// closed after, so no other query finds them.
func Briefly(ctx context.Context, db *sql.DB, settings []string, read func(ctx context.Context, conn *sql.Conn) error) error {
	ctx, cancel := context.WithTimeout(ctx, briefly)
	defer cancel()
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	defer func() { _ = conn.Raw(func(any) error { return driver.ErrBadConn }) }()
	for _, s := range settings {
		if _, err := conn.ExecContext(ctx, s); err != nil {
			return err
		}
	}
	return read(ctx, conn)
}

// ReportKeys reads foreign keys from a query with a row per column of each key, in key order: the key's schema, table,
// and name, the column, and the schema and table it references.
func ReportKeys(ctx context.Context, q Queryer, query string, args ...any) ([]engine.KeyFact, error) {
	var out []engine.KeyFact
	err := Each(ctx, q, query, args, func(rows *sql.Rows) error {
		var k engine.KeyFact
		var column string
		var refSchema, refTable sql.NullString
		if err := rows.Scan(&k.Schema, &k.Table, &k.Name, &column, &refSchema, &refTable); err != nil {
			return err
		}
		k.RefSchema, k.RefTable = refSchema.String, refTable.String
		last := len(out) - 1
		if last < 0 || out[last].Name != k.Name || out[last].Table != k.Table || out[last].Schema != k.Schema {
			out = append(out, k)
			last++
		}
		out[last].Columns = append(out[last].Columns, column)
		return nil
	})
	return out, err
}
