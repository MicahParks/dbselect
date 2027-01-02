package across

import (
	"context"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/crash"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlite"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// progressEvery is how often a statement tells how far its reads have come.
const progressEvery = 250 * time.Millisecond

// watchEvery is how often the memory of a statement is looked at, whose rows may be few and long, or of no table.
const watchEvery = 25 * time.Millisecond

// console runs statements. It keeps nothing between them: each has connections of its own, which end with it.
type console struct {
	db *DB
}

func (d *DB) Console(context.Context) (engine.Console, error) { return &console{db: d}, nil }

func (*console) Lost() bool { return false }
func (*console) Close()     {}

func (d *DB) Cancel(queryID string) bool {
	run, ok := d.runs.Get(queryID)
	if ok {
		run.Cancel()
	}
	return ok
}

func (c *console) Execute(ctx context.Context, p engine.ExecParams, send engine.Send) error {
	p.Commands = false
	p = p.WithSyntax(sqlsplit.SQLite)
	items, err := p.Script(sqlsplit.SQLite)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	run := engine.NewRunning(cancel)
	defer c.db.runs.Add(p.QueryID, run)()
	start := time.Now()
	count, stopped, err := engine.EachItem(items, send, func(index uint32, it sqlsplit.Item) error {
		return c.db.run(ctx, run, index, it.SQL, p, send)
	}, nil)
	if err != nil {
		return err
	}
	return send(engine.Finished(start, stopped && run.Cancelled(ctx), count, dbselectv1.TransactionState_TRANSACTION_STATE_NONE))
}

// run runs one statement. What it refuses whole until the customer agrees is its error, and all else an event.
func (d *DB) run(ctx context.Context, run *engine.Running, index uint32, sql string, p engine.ExecParams, send engine.Send) error {
	fail := func(err error) error {
		if run.Cancelled(ctx) {
			return engine.Fail(send, index, dbselectv1.QueryError_builder{Message: proto.String("the statement was cancelled")}.Build())
		}
		if errors.As(err, new(*NotOpen)) || errors.As(err, new(*LargeRead)) {
			return err
		}
		said := d.Describe(err)
		if said == nil {
			said = dbselectv1.QueryError_builder{Message: proto.String(err.Error())}.Build()
		}
		return engine.Fail(send, index, said)
	}
	s, err := d.prepare(ctx, sql)
	if err != nil {
		return fail(err)
	}
	defer s.close()
	if err := checkParameters(s.compared, p.Parameters); err != nil {
		return fail(err)
	}
	s.reading.confirmed = p.LargeReads
	everything := (p.CountAll || int64(p.MaxRows) > unaskedRows) && p.Explain == dbselectv1.ExplainMode_EXPLAIN_MODE_UNSPECIFIED
	planned := p.Explain == dbselectv1.ExplainMode_EXPLAIN_MODE_PLAN || explained(sql) != sql
	if err := s.preflight(everything); err != nil && !planned {
		return fail(err)
	}
	if !planned {
		if err := send(s.event(index)); err != nil {
			return err
		}
	}
	sends := &sender{statement: s, index: index, send: send}
	tell := sends.every(progressEvery)
	err = s.console.Execute(s.ctx, engine.ExecParams{
		SQL: s.sql, MaxRows: p.MaxRows, CountLimit: p.CountLimit, CountAll: p.CountAll, Explain: p.Explain, Plans: p.Plans,
		Parameters: p.Parameters, AskParameters: p.AskParameters,
	}, sends.event)
	tell()
	switch {
	case s.swollen.Load() && (err != nil || sends.failed != nil):
		return fail(errSQLMemory())
	case err != nil:
		return err
	case sends.failed != nil:
		if of := s.reading.failed; of != nil {
			if large, ok := errors.AsType[*LargeRead](of); ok {
				large.Reads, _ = s.reading.progress()
			}
			return fail(of)
		}
		if run.Cancelled(ctx) {
			return fail(ctx.Err())
		}
		return engine.Fail(send, index, sends.failed)
	case !planned:
		return send(s.event(index))
	}
	return nil
}

// preflight finds what the statement will read. Its error is a refusal to read so much alone: any other is the
// statement's own, which it gives again where it is run.
func (s *statement) preflight(everything bool) error {
	err := s.reading.preflight(s.ctx, s.raw, explained(s.sql), everything)
	if large, ok := errors.AsType[*LargeRead](err); ok {
		return large
	}
	s.reading.failed = nil
	return nil
}

// event is what the statement reads, and how far it has come.
func (s *statement) event(index uint32) *dbselectv1.ExecuteQueryResponse {
	reads, notices := s.reading.progress()
	return dbselectv1.ExecuteQueryResponse_builder{
		Reads: dbselectv1.SourceReads_builder{Index: proto.Uint32(index), Reads: ReadsProto(reads), Notices: notices}.Build(),
	}.Build()
}

func ReadsProto(reads []*Read) []*dbselectv1.SourceRead {
	out := make([]*dbselectv1.SourceRead, len(reads))
	for i, r := range reads {
		rows, bytes, times, ended := r.Progress()
		out[i] = dbselectv1.SourceRead_builder{
			ConnectionId: &r.SourceID, Connection: &r.Source, Schema: &r.Schema, Table: &r.Table, Sql: &r.SQL,
			EstimatedRows: &r.Rows, ByKeys: &r.ByKeys, Whole: &r.Whole, Kept: r.Kept,
			Rows: proto.Uint64(uint64(rows)), Bytes: proto.Uint64(uint64(bytes)), Times: proto.Uint64(uint64(times)), Ended: &ended,
		}.Build()
	}
	return out
}

// sender passes on what the connection to SQLite sends of a statement as the statement's own.
type sender struct {
	*statement
	index uint32
	// failed is what SQLite refused the statement with.
	failed *dbselectv1.QueryError

	mu   sync.Mutex
	send engine.Send
}

// every sends the statement's progress so often, until the returned func is called.
func (s *sender) every(d time.Duration) (stop func()) {
	ended, done := make(chan struct{}), make(chan struct{})
	crash.Go(func() {
		defer close(done)
		ticks, watch := time.NewTicker(d), time.NewTicker(watchEvery)
		defer ticks.Stop()
		defer watch.Stop()
		for {
			select {
			case <-ended:
				return
			case <-watch.C:
				if sqlite.MemoryUsed() > sqlMemory && !s.swollen.Swap(true) {
					s.cancel()
				}
			case <-ticks.C:
				s.mu.Lock()
				_ = s.send(s.statement.event(s.index))
				s.mu.Unlock()
			}
		}
	})
	return func() {
		close(ended)
		<-done
	}
}

func (s *sender) event(e *dbselectv1.ExecuteQueryResponse) error {
	switch e.WhichEvent() {
	case dbselectv1.ExecuteQueryResponse_Started_case, dbselectv1.ExecuteQueryResponse_Finished_case:
		return nil
	case dbselectv1.ExecuteQueryResponse_Failed_case:
		s.failed = e.GetFailed().GetError()
		if at := s.failed.GetPosition(); at > 0 {
			s.failed.SetPosition(uint32(s.written(int(at)-1)) + 1)
		}
		return nil
	case dbselectv1.ExecuteQueryResponse_Columns_case:
		// The rows to come are written by the columns sent.
		e = proto.CloneOf(e)
		e.GetColumns().SetIndex(s.index)
		s.typed(e.GetColumns().GetColumns())
	case dbselectv1.ExecuteQueryResponse_Rows_case:
		e.GetRows().SetIndex(s.index)
	case dbselectv1.ExecuteQueryResponse_ResultDone_case:
		e.GetResultDone().SetIndex(s.index)
	case dbselectv1.ExecuteQueryResponse_Done_case:
		e.GetDone().SetIndex(s.index)
		if plan := e.GetDone().GetPlan(); plan != nil {
			s.planned(plan)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.send(e)
}

var virtual = regexp.MustCompile(`VIRTUAL TABLE INDEX \d+:` + planPrefix + `(\d+)`)

// planned writes what a plan's steps ask of each source in place of SQLite's name for the way.
func (s *sender) planned(plan *dbselectv1.Plan) {
	read := func(at string) *Read {
		id, err := strconv.Atoi(at)
		if err != nil || id >= len(s.reading.plans) {
			return nil
		}
		return s.reading.read(s.reading.plans[id])
	}
	var walk func(n *dbselectv1.PlanNode)
	walk = func(n *dbselectv1.PlanNode) {
		if found := virtual.FindStringSubmatch(n.GetDetail()); found != nil {
			if r := read(found[1]); r != nil {
				n.SetDetail(strings.TrimSpace(strings.Replace(n.GetDetail(), found[0], r.how(), 1)))
				n.SetEstimatedRows(max(r.Rows, 0))
				n.SetProperties(append(n.GetProperties(), r.properties()...))
			}
		}
		for _, c := range n.GetChildren() {
			walk(c)
		}
	}
	walk(plan.GetRoot())
	plan.SetRaw(virtual.ReplaceAllStringFunc(plan.GetRaw(), func(found string) string {
		if r := read(virtual.FindStringSubmatch(found)[1]); r != nil {
			if r.SQL != "" {
				return r.how() + ": " + r.SQL
			}
			return r.how()
		}
		return found
	}))
}

func (r *Read) how() string {
	switch {
	case r.ByKeys:
		return "by the values of the tables before it"
	case r.Whole:
		return "whole, into memory"
	}
	return "once, row by row"
}

func (r *Read) properties() []*dbselectv1.PlanProperty {
	property := func(name, value string) *dbselectv1.PlanProperty {
		return dbselectv1.PlanProperty_builder{Name: &name, Value: &value}.Build()
	}
	out := []*dbselectv1.PlanProperty{property("Connection", r.Source), property("Table", r.Table)}
	if r.SQL != "" {
		out = append(out, property("SQL sent", r.SQL))
	}
	return out
}

// Planned is what a statement would ask of each connection.
type Planned struct {
	// Offset and Length are the statement's place in the text.
	Offset, Length int
	Reads          []*Read
	Notices        []string
	// TooLarge is set where the statement asks before it runs.
	TooLarge *LargeRead
}

// Plan reads what the statement at a place of sql would ask of each connection, and runs nothing. The error of a
// statement that could not run is its refusal.
func (d *DB) Plan(ctx context.Context, sql string, cursor *int) (*Planned, error) {
	p := engine.ExecParams{SQL: sql, Cursor: cursor, Single: true}.WithSyntax(sqlsplit.SQLite)
	items, err := p.Script(sqlsplit.SQLite)
	if err != nil {
		return nil, err
	}
	s, err := d.prepare(ctx, items[0].SQL)
	if err != nil {
		return nil, err
	}
	defer s.close()
	out := &Planned{Offset: items[0].Offset, Length: items[0].Length}
	if err := s.preflight(false); err != nil {
		out.TooLarge, _ = errors.AsType[*LargeRead](err)
	}
	out.Reads, out.Notices = s.reading.progress()
	if out.TooLarge != nil {
		return out, nil
	}
	// The plan alone runs nothing, and is refused as the statement would be.
	sends := &sender{statement: s, send: func(*dbselectv1.ExecuteQueryResponse) error { return nil }}
	if err := s.console.Execute(s.ctx, engine.ExecParams{SQL: explained(s.sql), Explain: dbselectv1.ExplainMode_EXPLAIN_MODE_PLAN}, sends.event); err != nil {
		return nil, err
	}
	if of := s.reading.failed; of != nil {
		return nil, of
	}
	if sends.failed != nil {
		return nil, &Refused{Said: sends.failed}
	}
	return out, nil
}

// Refused is SQLite's own refusal of a statement.
type Refused struct {
	Said *dbselectv1.QueryError
}

func (e *Refused) Error() string { return e.Said.GetMessage() }
