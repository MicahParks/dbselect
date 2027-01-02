package dynamodb

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// partiql is what PartiQL may hold a semicolon inside of: single-quoted strings, double-quoted names, and SQL's
// comments.
var partiql = sqlsplit.Syntax{}

// Cancel ends the run for queryID, whose request DynamoDB then stops answering. It reports whether such a run was
// going.
func (d *DB) Cancel(queryID string) bool {
	cancel, ok := d.runs.Get(queryID)
	if ok {
		cancel()
	}
	return ok
}

// Console runs the customer's PartiQL on the database's own client: DynamoDB keeps no session.
func (d *DB) Console(context.Context) (engine.Console, error) {
	return engine.Sessionless(d.execute), nil
}

// execute runs p.SQL statement by statement, each one ExecuteStatement and the pages after it.
func (d *DB) execute(ctx context.Context, p engine.ExecParams, send engine.Send) error {
	stmts, err := p.Statements(partiql)
	if err != nil {
		return err
	}
	qctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer d.runs.Add(p.QueryID, cancel)()
	start := time.Now()
	stopped, err := engine.EachStatement(stmts, send, func(index uint32, statement string) error {
		return d.runStatement(qctx, index, statement, p, send)
	})
	if err != nil {
		return err
	}
	return send(engine.Finished(start, stopped && qctx.Err() != nil, len(stmts), dbselectv1.TransactionState_TRANSACTION_STATE_NONE))
}

// fail reports an error as the statement's event, and stops the statements after it.
func fail(ctx context.Context, index uint32, err error, send engine.Send) error {
	qe := describe(err)
	switch {
	case ctx.Err() != nil:
		qe = dbselectv1.QueryError_builder{Message: proto.String("the statement was cancelled")}.Build()
	case qe == nil:
		qe = dbselectv1.QueryError_builder{Message: proto.String(err.Error())}.Build()
	}
	return engine.Fail(send, index, qe)
}

// runStatement runs one statement and reads its pages until it has the rows a run keeps: no more is read, so a
// SELECT of a whole table costs what its rows shown cost, and its count stops there. With p.CountAll every page is
// read, at the cost of a scan of the table, and the rows past the ones kept are counted alone.
func (d *DB) runStatement(ctx context.Context, index uint32, statement string, p engine.ExecParams, send engine.Send) error {
	if p.Explain != dbselectv1.ExplainMode_EXPLAIN_MODE_UNSPECIFIED {
		return fail(ctx, index, fmt.Errorf("%w: DynamoDB shows no plan", errInvalid), send)
	}
	keep := p.MaxRows
	if p.CountLimit > 0 && (keep <= 0 || p.CountLimit < keep) {
		keep = p.CountLimit
	}
	all := p.CountAll && p.CountLimit == 0
	start := time.Now()
	in := &dynamodb.ExecuteStatementInput{Statement: &statement}
	var items []map[string]types.AttributeValue
	total, more := 0, false
	for {
		out, err := d.client.ExecuteStatement(ctx, in)
		if err != nil {
			return fail(ctx, index, err, send)
		}
		total += len(out.Items)
		items = append(items, out.Items...)
		next := deref(out.NextToken)
		if keep > 0 && len(items) >= keep {
			more = len(items) > keep || next != ""
			items = items[:keep]
			if !all {
				total = keep
				break
			}
		}
		if next == "" {
			break
		}
		in.NextToken = &next
	}
	capped := more && !all
	verb := sqldb.Verb(statement)
	done := dbselectv1.StatementDone_builder{
		Index:          proto.Uint32(index),
		RowCount:       proto.Uint64(uint64(total)),
		Truncated:      proto.Bool(total > len(items) || capped),
		DurationMillis: proto.Uint64(uint64(time.Since(start).Milliseconds())),
	}
	if capped {
		done.RowCountCapped = proto.Bool(true)
	} else {
		done.CommandTag = proto.String(verb)
		if verb == "SELECT" {
			done.CommandTag = proto.String(fmt.Sprintf("SELECT %d", total))
		}
	}
	if verb == "SELECT" || len(items) > 0 {
		if err := d.sendRows(index, statement, items, send); err != nil {
			return err
		}
	}
	return send(dbselectv1.ExecuteQueryResponse_builder{Done: done.Build()}.Build())
}

// sendRows sends a statement's columns and then its rows in batches.
func (d *DB) sendRows(index uint32, statement string, items []map[string]types.AttributeValue, send engine.Send) error {
	columns, t := d.columnsOf(statement, items)
	err := send(dbselectv1.ExecuteQueryResponse_builder{
		Columns: dbselectv1.ResultColumns_builder{Index: proto.Uint32(index), Columns: t.resultColumns(columns)}.Build(),
	}.Build())
	if err != nil {
		return err
	}
	kinds := t.kindsIn(columns)
	for batch := range slices.Chunk(items, engine.RowBatchSize) {
		rows := make([]*dbselectv1.Row, len(batch))
		for i, item := range batch {
			cells := make([]*dbselectv1.Cell, len(columns))
			for j, name := range columns {
				cells[j] = cellIn(kinds[j], item[name])
			}
			rows[i] = dbselectv1.Row_builder{Cells: cells}.Build()
		}
		err := send(dbselectv1.ExecuteQueryResponse_builder{
			Rows: dbselectv1.RowBatch_builder{Index: proto.Uint32(index), Rows: rows}.Build(),
		}.Build())
		if err != nil {
			return err
		}
	}
	return nil
}

// columnsOf are a result's columns, and a table typing them by the result's items: the SELECT list's names in
// its order where it names them, since DynamoDB returns each item as a map, then the key of a table described
// before, then the rest by name.
func (d *DB) columnsOf(statement string, items []map[string]types.AttributeValue) ([]string, *table) {
	projected, from := projection(statement)
	typed := &table{description: &types.TableDescription{}, kinds: map[string]map[string]int{}}
	typed.read(items)
	seen := map[string]bool{}
	var columns []string
	add := func(name string) {
		if name != "" && !seen[name] {
			seen[name] = true
			columns = append(columns, name)
		}
	}
	for _, name := range projected {
		add(name)
	}
	if t := d.known(from); t != nil {
		for _, name := range t.key() {
			if _, ok := typed.kinds[name]; ok || len(projected) == 0 {
				add(name)
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(typed.kinds)) {
		add(name)
	}
	return columns, typed
}

// projection reads a SELECT's list of plain names, in order, and the table it reads; a list of anything else,
// a path or *, names none.
func projection(statement string) ([]string, string) {
	tokens := tokenize(statement)
	if len(tokens) == 0 || !strings.EqualFold(tokens[0], "SELECT") {
		return nil, ""
	}
	var names []string
	plain := true
	i := 1
	for ; i < len(tokens) && !strings.EqualFold(tokens[i], "FROM"); i++ {
		tok := tokens[i]
		switch {
		case tok == ",":
		case isName(tok):
			names = append(names, nameOf(tok))
			if i+1 < len(tokens) && tokens[i+1] != "," && !strings.EqualFold(tokens[i+1], "FROM") {
				plain = false
			}
		default:
			plain = false
		}
	}
	from := ""
	if i+1 < len(tokens) && isName(tokens[i+1]) {
		from = nameOf(tokens[i+1])
	}
	if !plain {
		names = nil
	}
	return names, from
}

func isName(tok string) bool {
	if strings.HasPrefix(tok, `"`) {
		return true
	}
	first, _ := firstRune(tok)
	return unicode.IsLetter(first) || first == '_'
}

func nameOf(tok string) string {
	if strings.HasPrefix(tok, `"`) {
		return strings.ReplaceAll(strings.TrimSuffix(strings.TrimPrefix(tok, `"`), `"`), `""`, `"`)
	}
	return tok
}

func firstRune(s string) (rune, bool) {
	for _, r := range s {
		return r, true
	}
	return 0, false
}

// tokenize splits a statement into names, quoted names and strings, and single characters, without its comments.
func tokenize(s string) []string {
	var out []string
	r := []rune(s)
	for i := 0; i < len(r); {
		c := r[i]
		switch {
		case unicode.IsSpace(c):
			i++
		case c == '-' && i+1 < len(r) && r[i+1] == '-':
			for i < len(r) && r[i] != '\n' {
				i++
			}
		case c == '/' && i+1 < len(r) && r[i+1] == '*':
			i += 2
			for i+1 < len(r) && (r[i] != '*' || r[i+1] != '/') {
				i++
			}
			i += 2
		case c == '"' || c == '\'':
			j := i + 1
			for j < len(r) {
				if r[j] == c {
					if j+1 < len(r) && r[j+1] == c {
						j += 2
						continue
					}
					break
				}
				j++
			}
			j = min(j+1, len(r))
			out = append(out, string(r[i:j]))
			i = j
		case unicode.IsLetter(c) || c == '_' || unicode.IsDigit(c):
			j := i
			for j < len(r) && (unicode.IsLetter(r[j]) || unicode.IsDigit(r[j]) || r[j] == '_') {
				j++
			}
			out = append(out, string(r[i:j]))
			i = j
		default:
			out = append(out, string(c))
			i++
		}
	}
	return out
}
