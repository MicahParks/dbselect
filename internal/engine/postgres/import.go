package postgres

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

const (
	// importBatch is how many rows are sent before their results are read.
	importBatch = 500
	// importCleanup bounds ending an import, which the request that began it does not.
	importCleanup = 10 * time.Second
)

// importer inserts each row with the unnamed prepared statement, a batch of them in one round trip. The server
// answers in order and stops at the first row it refuses, so the row is known without a savepoint: a transaction
// with many subtransactions slows every other session's snapshots. Unnamed, it is the transaction's alone, and goes
// with the next statement parsed: a statement prepared by name would stay on the server's connection, which a
// pooler in transaction mode lends to other clients after the commit.
type importer struct {
	conn    *pgxpool.Conn
	tx      pgx.Tx
	columns int
	rows    uint64
	kept    uint64
	ended   bool
	// loses tell the values each column stores less of, nil for one that keeps every value whole, and cut counts them.
	loses []func(text string) loss
	cut   engine.Cuts
	// insert is the statement prepared, and spans the intervals of the rows sent whose type the server must be asked of.
	insert string
	spans  []sentSpan
}

type sentSpan struct {
	span
	column int
	row    uint64
}

var (
	_ engine.Keeper = (*importer)(nil)
	_ engine.Cutter = (*importer)(nil)
)

// BeginImport opens a transaction on a connection of its own. Preparing its statement is where an unknown table
// or column is refused.
func (d *DB) BeginImport(ctx context.Context, schema, name string, columns []string) (engine.Import, error) {
	if len(columns) == 0 {
		return nil, engine.ErrNoImportColumns
	}
	held, err := d.heldColumns(ctx, schema, name)
	if err != nil {
		return nil, err
	}
	conn, err := d.pool.Acquire(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to acquire connection: %w", err)
	}
	tx, err := conn.Begin(ctx)
	if err != nil {
		conn.Release()
		return nil, err
	}
	i := &importer{conn: conn, tx: askingTx{tx, d}, columns: len(columns)}
	types := make([]string, len(columns))
	for n, c := range columns {
		if of := held[c].held; of != nil {
			types[n] = of.declared
			i.loses = append(i.loses, of.loses())
		} else {
			i.loses = append(i.loses, nil)
		}
	}
	i.cut = engine.NewCuts(columns, types)
	i.insert = d.dialect().InsertSQL(ident(schema, name), columns, 1)
	if _, err := i.pc().Prepare(ctx, "", i.insert, nil); err != nil {
		return nil, i.end(err)
	}
	return i, nil
}

func (i *importer) pc() *pgconn.PgConn {
	return i.conn.Conn().PgConn()
}

func (i *importer) Insert(ctx context.Context, rows []*dbselectv1.Row) error {
	if i.ended {
		return engine.ErrImportEnded
	}
	if err := engine.ImportWidth(rows, i.columns, i.rows+1); err != nil {
		return i.end(err)
	}
	for len(rows) > 0 {
		sent := rows[:min(len(rows), importBatch)]
		batch := &pgconn.Batch{}
		for n, row := range sent {
			i.count(row, i.rows+uint64(n)+1)
			batch.ExecPrepared("", cellArgs(row.GetCells()), nil, nil)
		}
		results := i.pc().ExecBatch(ctx, batch)
		taken := uint64(0)
		for results.NextResult() {
			tag, err := results.ResultReader().Close()
			if err != nil {
				break
			}
			taken++
			i.kept += uint64(tag.RowsAffected())
		}
		if err := results.Close(); err != nil {
			if ctx.Err() != nil {
				return i.end(err)
			}
			return i.end(&engine.RowError{Row: i.rows + taken + 1, Err: err})
		}
		i.rows += uint64(len(sent))
		rows = rows[len(sent):]
		if err := i.ask(ctx); err != nil {
			return i.end(err)
		}
	}
	return nil
}

// count notes the values of row, the file's at, that their columns store less of.
func (i *importer) count(row *dbselectv1.Row, at uint64) {
	for n, loses := range i.loses {
		c := row.GetCells()[n]
		if loses == nil || c.GetIsNull() {
			continue
		}
		lost := loses(c.GetText())
		if lost.cut {
			i.cut.Add(n, at)
			continue
		}
		for _, s := range lost.spans {
			i.spans = append(i.spans, sentSpan{s, n, at})
		}
	}
}

// ask counts the rows sent of whose intervals their columns store less. The server has taken each, so each is one.
func (i *importer) ask(ctx context.Context) error {
	if len(i.spans) == 0 {
		return nil
	}
	byType := map[string][]sentSpan{}
	for _, s := range i.spans {
		byType[s.declared] = append(byType[s.declared], s)
	}
	i.spans = i.spans[:0]
	var cut []sentSpan
	for declared, spans := range byType {
		texts := make([]string, len(spans))
		for n, s := range spans {
			texts[n] = s.text
		}
		rows, err := i.tx.Query(ctx, "SELECT u.n FROM pg_catalog.unnest($1::text[]) WITH ORDINALITY u (v, n) WHERE u.v::interval::"+declared+" <> u.v::interval", texts)
		if err != nil {
			return err
		}
		var n int64
		if _, err := pgx.ForEachRow(rows, []any{&n}, func() error {
			cut = append(cut, spans[n-1])
			return nil
		}); err != nil {
			return err
		}
	}
	slices.SortFunc(cut, func(a, b sentSpan) int { return cmp.Or(cmp.Compare(a.row, b.row), cmp.Compare(a.column, b.column)) })
	for n, s := range cut {
		if n == 0 || s.row != cut[n-1].row || s.column != cut[n-1].column {
			i.cut.Add(s.column, s.row)
		}
	}
	// The question took the unnamed statement's place.
	_, err := i.pc().Prepare(ctx, "", i.insert, nil)
	return err
}

// Cut are the columns that keep less of some values than the file has.
func (i *importer) Cut() []*dbselectv1.CutValues { return i.cut.Values() }

// Kept is what the server counted: a BEFORE INSERT trigger that returns NULL skips its row, or has put it in another
// table, as a rule can.
func (i *importer) Kept() uint64 {
	return i.kept
}

func (i *importer) Commit(ctx context.Context) error {
	if i.ended {
		return engine.ErrImportEnded
	}
	err := commitTx(ctx, i.tx)
	i.finish()
	return err
}

func (i *importer) Rollback() {
	if !i.ended {
		_ = i.end(nil)
	}
}

// end rolls the import back and returns err.
func (i *importer) end(err error) error {
	ctx, cancel := context.WithTimeout(context.Background(), importCleanup)
	defer cancel()
	_ = i.tx.Rollback(ctx)
	i.finish()
	return err
}

// finish gives the connection back to the pool.
func (i *importer) finish() {
	i.ended = true
	i.conn.Release()
}
