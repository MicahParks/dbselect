package redis

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	goredis "github.com/redis/go-redis/v9"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// console is one connection of its own for the customer's commands: a pool of one that never dials a second, so
// a SELECT or a MULTI stays on it, and a connection lost is reported, never replaced.
type console struct {
	d      *DB
	client *goredis.Client
	lost   atomic.Bool

	mu  sync.Mutex
	cut bool
}

var _ engine.Console = (*console)(nil)

func (d *DB) Console(ctx context.Context) (engine.Console, error) {
	c := &console{d: d}
	opts := d.opts
	opts.DB = d.index
	opts.PoolSize = 1
	opts.MaxRetries = -1
	var dialed atomic.Int32
	onConnect := opts.OnConnect
	opts.OnConnect = func(ctx context.Context, cn *goredis.Conn) error {
		if dialed.Add(1) > 1 {
			c.lost.Store(true)
			return engine.ErrConnectionLost
		}
		if onConnect != nil {
			return onConnect(ctx, cn)
		}
		return nil
	}
	c.client = goredis.NewClient(&opts)
	if err := c.client.Ping(ctx).Err(); err != nil {
		_ = c.client.Close()
		return nil, err
	}
	return c, nil
}

func (c *console) Lost() bool {
	return c.lost.Load()
}

func (c *console) Close() {
	_ = c.client.Close()
}

// cutOff closes the connection under a command, which is the one way to stop it: Redis stops no client's command.
func (c *console) cutOff() {
	c.mu.Lock()
	c.cut = true
	c.mu.Unlock()
	c.lost.Store(true)
	_ = c.client.Close()
}

// Cancel closes the console running queryID: Redis stops no command, so the connection, and what it held, goes.
func (d *DB) Cancel(queryID string) bool {
	c, ok := d.runs.Get(queryID)
	if ok {
		c.cutOff()
	}
	return ok
}

// takesConnection are the commands that turn a connection to pushed messages or another protocol, which the
// console would not read.
var takesConnection = []string{"SUBSCRIBE", "PSUBSCRIBE", "SSUBSCRIBE", "MONITOR", "SYNC", "PSYNC", "HELLO", "CLIENT"}

// unsent reports a command the console will not send: one of takesConnection, CLIENT for its REPLY alone.
func unsent(args []string) bool {
	verb := strings.ToUpper(args[0])
	return slices.Contains(takesConnection, verb) && (verb != "CLIENT" || len(args) > 1 && strings.EqualFold(args[1], "REPLY"))
}

func (c *console) Execute(ctx context.Context, p engine.ExecParams, send engine.Send) error {
	if c.lost.Load() {
		return engine.ErrConnectionLost
	}
	if p.Explain != dbselectv1.ExplainMode_EXPLAIN_MODE_UNSPECIFIED {
		return fmt.Errorf("%w a plan: Redis plans no command", engine.ErrUnsupported)
	}
	stmts, err := commands(p)
	if err != nil {
		return err
	}
	defer c.d.runs.Add(p.QueryID, c)()
	start := time.Now()
	stopped, err := engine.EachStatement(stmts, send, func(index uint32, line string) error {
		return c.run(ctx, index, line, p, send)
	})
	if err != nil {
		return err
	}
	return send(engine.Finished(start, stopped && c.cancelled(ctx), len(stmts), dbselectv1.TransactionState_TRANSACTION_STATE_NONE))
}

// cancelled reports a run Cancel cut off, or whose context ended.
func (c *console) cancelled(ctx context.Context) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cut || ctx.Err() != nil
}

// run sends one command and its reply as a table. A command that failed is engine.ErrStop, which stops the ones
// after it.
func (c *console) run(ctx context.Context, index uint32, line string, p engine.ExecParams, send engine.Send) error {
	fail := func(qe *dbselectv1.QueryError) error {
		return engine.Fail(send, index, qe)
	}
	args, err := split(line)
	if err != nil {
		return fail(dbselectv1.QueryError_builder{Message: proto.String("Invalid argument(s): " + err.Error())}.Build())
	}
	verb := strings.ToUpper(args[0])
	if unsent(args) {
		return fail(dbselectv1.QueryError_builder{
			Message: proto.String(strings.Join(args[:min(len(args), 2)], " ") + " would turn the console's connection to messages it does not read: use redis-cli"),
		}.Build())
	}
	start := time.Now()
	stop := context.AfterFunc(ctx, c.cutOff)
	reply, err := c.client.Do(ctx, anys(args)...).Result()
	stop()
	if err != nil && !errors.Is(err, goredis.Nil) {
		c.mu.Lock()
		cut := c.cut
		c.mu.Unlock()
		switch qe := describe(err); {
		case cut || ctx.Err() != nil:
			return fail(dbselectv1.QueryError_builder{Message: proto.String("the command was cancelled, which closed the connection")}.Build())
		case qe != nil:
			return fail(qe)
		}
		if errors.Is(err, engine.ErrConnectionLost) || c.lost.Load() {
			c.lost.Store(true)
			return engine.ErrConnectionLost
		}
		c.lost.Store(true)
		return fmt.Errorf("%w: %w", engine.ErrConnectionLost, err)
	}
	cols, rows := tableOf(verb, reply)
	if err := send(dbselectv1.ExecuteQueryResponse_builder{
		Columns: dbselectv1.ResultColumns_builder{Index: proto.Uint32(index), Columns: cols}.Build(),
	}.Build()); err != nil {
		return err
	}
	total := len(rows)
	capped := p.CountLimit > 0 && total > p.CountLimit
	if capped {
		total = p.CountLimit
	}
	kept := rows
	if p.MaxRows > 0 && len(kept) > p.MaxRows {
		kept = kept[:p.MaxRows]
	}
	for len(kept) > 0 {
		n := min(len(kept), engine.RowBatchSize)
		if err := send(dbselectv1.ExecuteQueryResponse_builder{
			Rows: dbselectv1.RowBatch_builder{Index: proto.Uint32(index), Rows: kept[:n]}.Build(),
		}.Build()); err != nil {
			return err
		}
		kept = kept[n:]
	}
	done := dbselectv1.StatementDone_builder{
		Index:          proto.Uint32(index),
		RowCount:       proto.Uint64(uint64(total)),
		Truncated:      proto.Bool(p.MaxRows > 0 && len(rows) > p.MaxRows || capped),
		RowCountCapped: proto.Bool(capped),
		DurationMillis: proto.Uint64(uint64(time.Since(start).Milliseconds())),
	}
	if !capped {
		done.CommandTag = proto.String(verb)
	}
	return send(dbselectv1.ExecuteQueryResponse_builder{Done: done.Build()}.Build())
}

func anys(args []string) []any {
	out := make([]any, len(args))
	for i, a := range args {
		out[i] = a
	}
	return out
}

// tableOf is a reply as a table: INFO's fields by section; a map's fields and values; an array of arrays alike in
// length as a column a position; any other array an item a row; a scalar one cell. A value nested deeper is
// JSON.
func tableOf(verb string, reply any) ([]*dbselectv1.ResultColumn, []*dbselectv1.Row) {
	if s, ok := reply.(string); ok && verb == "INFO" {
		return infoTable(s)
	}
	switch v := reply.(type) {
	case map[any]any:
		kv := pairs(v)
		r := &renderer{}
		slices.SortFunc(kv, func(a, b [2]any) int { return cmp.Compare(r.text(a[0]), r.text(b[0])) })
		names := make([]any, len(kv))
		values := make([]any, len(kv))
		for i, p := range kv {
			names[i], values[i] = p[0], p[1]
		}
		return grid([]string{"field", "value"}, [][]any{names, values})
	case []any:
		if width := sameWidth(v); width > 1 {
			names := make([]string, width)
			cols := make([][]any, width)
			for i := range names {
				names[i] = strconv.Itoa(i + 1)
			}
			for _, item := range v {
				for i, cell := range list(item) {
					cols[i] = append(cols[i], cell)
				}
			}
			return grid(names, cols)
		}
		return grid([]string{"value"}, [][]any{v})
	}
	return grid([]string{"value"}, [][]any{{reply}})
}

// sameWidth is the length every item of v shares as an array, where each is one of two or more items; else zero.
func sameWidth(v []any) int {
	width := 0
	for _, item := range v {
		l, ok := item.([]any)
		if !ok || len(l) < 2 || (width != 0 && len(l) != width) {
			return 0
		}
		width = len(l)
	}
	return width
}

// grid is columns of values as a table, each column a number where every value of it is one.
func grid(names []string, cols [][]any) ([]*dbselectv1.ResultColumn, []*dbselectv1.Row) {
	out := make([]*dbselectv1.ResultColumn, len(names))
	n := 0
	for i, name := range names {
		typeName, category := "integer", dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER
		for _, v := range cols[i] {
			switch v.(type) {
			case int64, *big.Int, nil:
			case float64:
				if typeName == "integer" {
					typeName = "double"
				}
			default:
				typeName, category = "string", dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT
			}
		}
		if len(cols[i]) == 0 {
			typeName, category = "string", dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT
		}
		out[i] = dbselectv1.ResultColumn_builder{Name: proto.String(name), DataType: proto.String(typeName), Category: category.Enum()}.Build()
		n = max(n, len(cols[i]))
	}
	rows := make([]*dbselectv1.Row, n)
	for r := range rows {
		cells := make([]*dbselectv1.Cell, len(names))
		for i := range names {
			cells[i] = cellOf(cols[i][r])
		}
		rows[r] = dbselectv1.Row_builder{Cells: cells}.Build()
	}
	return out, rows
}

// cellOf is one reply's value: nil a NULL, a scalar its text, and an array or a map JSON.
func cellOf(v any) *dbselectv1.Cell {
	r := &renderer{}
	switch v := v.(type) {
	case nil:
		return dbselectv1.Cell_builder{IsNull: proto.Bool(true)}.Build()
	case *big.Int:
		return dbselectv1.Cell_builder{Text: proto.String(v.String())}.Build()
	case []any, map[any]any:
		return dbselectv1.Cell_builder{Text: proto.String(r.nested(v))}.Build()
	}
	return dbselectv1.Cell_builder{Text: proto.String(r.text(v))}.Build()
}

// nested is an array or a map as JSON, a map's names sorted.
func (r *renderer) nested(v any) string {
	switch v := v.(type) {
	case []any:
		parts := make([]string, len(v))
		for i, item := range v {
			parts[i] = r.nested(item)
		}
		return "[" + strings.Join(parts, ",") + "]"
	case map[any]any:
		kv := pairs(v)
		slices.SortFunc(kv, func(a, b [2]any) int { return cmp.Compare(r.text(a[0]), r.text(b[0])) })
		parts := make([]string, len(kv))
		for i, p := range kv {
			parts[i] = r.json(r.text(p[0])) + ":" + r.nested(p[1])
		}
		return "{" + strings.Join(parts, ",") + "}"
	case nil:
		return "null"
	case int64, float64, bool:
		return r.text(v)
	case *big.Int:
		return v.String()
	}
	return r.json(r.text(v))
}

// infoTable is INFO's text as a row a field: its section, its name, and its value.
func infoTable(info string) ([]*dbselectv1.ResultColumn, []*dbselectv1.Row) {
	var sections, names, values []any
	section := ""
	for line := range strings.Lines(info) {
		line = strings.TrimSpace(line)
		if heading, ok := strings.CutPrefix(line, "# "); ok {
			section = heading
			continue
		}
		if name, value, ok := strings.Cut(line, ":"); ok {
			sections, names, values = append(sections, section), append(names, name), append(values, value)
		}
	}
	return grid([]string{"section", "field", "value"}, [][]any{sections, names, values})
}
