package filedb

import (
	"errors"
	"fmt"
	"math"
	"strconv"

	zombiezen "zombiezen.com/go/sqlite"

	"github.com/MicahParks/dbselect/internal/engine/sqlite"
	"github.com/MicahParks/dbselect/internal/progress"
)

func itoa(i int) string { return strconv.Itoa(i) }

// sqlMemory is what SQLite may hold at once in this process: a sort or a group of a whole table is all in memory.
var sqlMemory = int64(2 << 30)

// checkEvery is how many rows are read between two looks at it.
const checkEvery = 1 << 14

func errSQLMemory() error {
	return fmt.Errorf("the statement needs more than %d MB of memory to sort or group its rows: read fewer columns, or filter the rows first", sqlMemory>>20)
}

// table is a virtual table on one connection.
type table struct {
	Table
	session *session
	columns []Column
}

func (d *DB) connect(s *session) zombiezen.VTableConnectFunc {
	return func(_ *zombiezen.Conn, o *zombiezen.VTableConnectOptions) (zombiezen.VTable, *zombiezen.VTableConfig, error) {
		if len(o.Args) != 1 {
			return nil, nil, errors.New("a table is named by its place")
		}
		i, err := strconv.Atoi(o.Args[0])
		tables := d.source.Tables()
		if err != nil || i < 0 || i >= len(tables) {
			return nil, nil, fmt.Errorf("there is no table %q", o.Args[0])
		}
		t := &table{Table: tables[i], session: s, columns: tables[i].Columns()}
		return t, &zombiezen.VTableConfig{Declaration: definition(t, "t")}, nil
	}
}

func (*table) Disconnect() error { return nil }
func (*table) Destroy() error    { return nil }

// The ways a cursor finds its rows.
const (
	// Zero reads every row. byRow reads from a row on, and byOneRow it alone.
	byRow = iota + 1
	byOneRow
	// byValue reads the rows whose value in a column is one.
	byValue
)

// lookedUpBytes is about what a row takes in an index.
const lookedUpBytes = 48

// BestIndex offers a row by its id, and a column's value looked up: SQLite makes no index of its own for a virtual
// table, so a join would read one of the two to its end for every row of the other.
func (t *table) BestIndex(in *zombiezen.IndexInputs) (*zombiezen.IndexOutputs, error) {
	// A plan made by how many rows are read so far would be another table's. Filter says why one has not all of them.
	_ = t.Ready(t.session.ctx)
	count := float64(max(t.Count(), 1))
	out := &zombiezen.IndexOutputs{EstimatedCost: count, EstimatedRows: int64(count)}
	for i, c := range in.Constraints {
		if !c.Usable {
			continue
		}
		id, cost, rows := zombiezen.IndexID{}, 0.0, 0.0
		switch {
		case c.Column == -1 && c.Op == zombiezen.IndexConstraintEq:
			id.Num, cost, rows = byOneRow, 10, 1
		case c.Column == -1 && (c.Op == zombiezen.IndexConstraintGE || c.Op == zombiezen.IndexConstraintGT):
			id.Num, cost, rows = byRow, count/2, count/2
		case c.Column >= 0 && c.Op == zombiezen.IndexConstraintEq && (c.Collation == "BINARY" || c.Collation == byNumber || c.Collation == anyCase):
			id.Num, cost, rows = byValue, 20+math.Log2(count), 1+math.Sqrt(count)/10
			if count*lookedUpBytes > float64(indexMemory) {
				// Too long to be looked up in: it is to be the table read through, where there is a choice.
				cost = count / 2
			}
			id.String = strconv.Itoa(c.Column) + " " + strconv.FormatUint(in.ColumnsUsed, 10)
		default:
			continue
		}
		if cost >= out.EstimatedCost {
			continue
		}
		// SQLite checks each row against the constraint again, so a cursor may return too many.
		usage := make([]zombiezen.IndexConstraintUsage, len(in.Constraints))
		usage[i].ArgvIndex = 1
		out = &zombiezen.IndexOutputs{ConstraintUsage: usage, ID: id, EstimatedCost: cost, EstimatedRows: int64(rows)}
	}
	return out, nil
}

func (t *table) Open() (zombiezen.VTableCursor, error) {
	t.session.read[t] = true
	return &cursor{table: t}, nil
}

// cursor is one read of the table by a statement, begun again for each row of a table it is joined to.
type cursor struct {
	*table
	rows Rows
	// one ends the read after a row, read says that one was, and row is the row it is at.
	one, read bool
	row       int64
	eof       bool

	// lookups are the reads by a column's value so far: one reads the table through, and the next makes an index.
	lookups int
	looking bool
	index   *index
	found   []Value
	match   int
}

func (c *cursor) Close() error {
	if c.rows != nil {
		c.rows.Close()
		c.rows = nil
	}
	return nil
}

func (c *cursor) Filter(id zombiezen.IndexID, args []zombiezen.Value) error {
	if err := c.Close(); err != nil {
		return err
	}
	c.eof, c.one, c.read, c.looking = false, false, false, false
	from := int64(0)
	switch id.Num {
	case byRow, byOneRow:
		if args[0].Type() == zombiezen.TypeInteger {
			from, c.one = max(args[0].Int64()-1, 0), id.Num == byOneRow
		}
	case byValue:
		if args[0].Type() == zombiezen.TypeNull {
			c.eof = true
			return nil
		}
		if c.lookups++; c.lookups > 1 {
			c.looking = true
			return c.lookup(id, args[0])
		}
	}
	c.row = from - 1
	if err := c.session.ctx.Err(); err != nil {
		return c.session.fail(err)
	}
	if err := c.Ready(c.session.ctx); err != nil {
		return c.session.fail(failed(c.session.ctx, err))
	}
	rows, err := c.Scan(c.session.ctx, from)
	if err != nil {
		return c.session.fail(failed(c.session.ctx, err))
	}
	c.rows = rows
	return c.Next()
}

func (c *cursor) Next() error {
	switch {
	case c.looking:
		return c.nextMatch()
	case c.one && c.read:
		c.eof = true
		return nil
	}
	c.read = true
	if !c.rows.Next(c.session.ctx) {
		c.eof = true
		if err := c.rows.Err(); err != nil {
			return c.session.fail(failed(c.session.ctx, err))
		}
		return nil
	}
	c.row++
	if c.row%checkEvery == 0 {
		progress.Of(c.session.ctx).Set(c.row, c.Count())
		if sqlite.MemoryUsed() > sqlMemory {
			return c.session.fail(errSQLMemory())
		}
	}
	return nil
}

func (c *cursor) EOF() bool { return c.eof }

func (c *cursor) RowID() (int64, error) { return c.row + 1, nil }

func (c *cursor) Column(i int, _ bool) (zombiezen.Value, error) {
	var v Value
	if c.looking {
		v = c.found[i]
	} else {
		v = c.rows.Value(i)
		if lazy, ok := c.rows.(Lazy); ok {
			if err := lazy.Failed(); err != nil {
				return zombiezen.Value{}, c.session.fail(failed(c.session.ctx, err))
			}
		}
	}
	switch v.kind {
	case integer:
		return zombiezen.IntegerValue(v.whole), nil
	case float:
		return zombiezen.FloatValue(v.float), nil
	case text:
		return zombiezen.TextValue(string(v.bytes)), nil
	case blob:
		return zombiezen.BlobValue(v.bytes), nil
	}
	return zombiezen.Value{}, nil
}
