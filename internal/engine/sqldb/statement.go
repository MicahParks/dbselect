package sqldb

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// failer reports an error the database gave as the statement's event, and stops the statements after it.
func (r *Runner) failer(ctx context.Context, run *engine.Running, index uint32, query string, send engine.Send) func(error) error {
	return func(err error) error {
		qe := r.kit.Describe(err)
		if run.Cancelled(ctx) && !errors.Is(err, engine.ErrCommitUnheard) {
			message := engine.StoppedText(ctx)
			if errors.Is(err, engine.ErrConnectionLost) {
				message += ": " + err.Error()
			}
			qe = dbselectv1.QueryError_builder{Message: proto.String(message)}.Build()
		}
		if qe == nil {
			qe = dbselectv1.QueryError_builder{Message: proto.String(err.Error())}.Build()
		}
		if r.kit.Line != nil && qe.GetPosition() == 0 {
			qe.SetPosition(lineStart(query, r.kit.Line(err)))
		}
		if r.kit.At != nil && qe.GetPosition() == 0 {
			line, column := r.kit.At(err)
			qe.SetPosition(charAt(query, line, column))
		}
		if r.kit.Offset != nil && qe.GetPosition() == 0 {
			if at := r.kit.Offset(err); at >= 0 && at <= len(query) {
				qe.SetPosition(uint32(utf8.RuneCountInString(query[:at])) + 1)
			}
		}
		return engine.Fail(send, index, qe)
	}
}

// runReadOnly runs one statement where the engine lets it write nothing, and puts the connection back. The
// drivers send one statement a query, so nothing can follow it out of there.
func (r *Runner) runReadOnly(ctx context.Context, conn *sql.Conn, run *engine.Running, index uint32, query string, args []any, p engine.ExecParams, send engine.Send) error {
	if r.kit.ReadOnly == nil {
		return fmt.Errorf("%w a read-only query", engine.ErrUnsupported)
	}
	guard := r.kit.ReadOnly
	if p.Vouched && r.kit.Vouched != nil {
		guard = r.kit.Vouched
	}
	restore, err := guard(ctx, conn, query)
	defer func() {
		if err := restore(context.WithoutCancel(ctx)); err != nil {
			// A connection that may still be read-only is closed rather than handed on.
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		}
	}()
	var unheld *engine.NotHeldError
	switch {
	case errors.As(err, &unheld):
		return err
	case err != nil:
		return r.failer(ctx, run, index, query, send)(err)
	}
	return r.runStatement(ctx, conn, run, index, query, args, p, true, send)
}

// Bracket is a read-only query's guard of statements: begin before the query, end after it.
func Bracket(begin, end []string) func(context.Context, *sql.Conn) (func(context.Context) error, error) {
	return func(ctx context.Context, conn *sql.Conn) (func(context.Context) error, error) {
		restore := func(ctx context.Context) error {
			for _, statement := range end {
				if _, err := conn.ExecContext(ctx, statement); err != nil {
					return err
				}
			}
			return nil
		}
		for _, statement := range begin {
			if _, err := conn.ExecContext(ctx, statement); err != nil {
				return restore, err
			}
		}
		return restore, nil
	}
}

// runStatement runs one statement and sends its result sets. held is a connection that may hold a transaction,
// which Kit.CanStop is told.
func (r *Runner) runStatement(ctx context.Context, conn *sql.Conn, run *engine.Running, index uint32, query string, args []any, p engine.ExecParams, held bool, send engine.Send) error {
	if p.Explain != dbselectv1.ExplainMode_EXPLAIN_MODE_UNSPECIFIED {
		return r.runExplain(ctx, conn, run, index, query, args, p, send)
	}
	if p.Plans && r.kit.PlanOf != nil {
		if convert := r.kit.PlanOf(query); convert != nil {
			return r.runTyped(ctx, conn, run, index, query, args, convert, send)
		}
	}
	start := time.Now()
	fail := r.settled(ctx, conn, run, index, Verb(query), start, send, r.failer(ctx, run, index, query, send))
	if engine.CommitsOf(ctx) == engine.IsCommit {
		return r.commitTyped(ctx, conn, index, query, start, fail, send)
	}
	if verb := Verb(query); slices.Contains(r.kit.ExecVerbs, verb) && (r.kit.Returns == nil || !r.kit.Returns(query)) {
		return r.runExec(ctx, conn, index, query, args, verb, start, fail, send)
	}
	p = p.Counted(query, r.kit.Syntax)
	// limit ends the statement's read. p.CountLimit counts every result set's rows and stops the statement on the
	// server. Without it a statement that only reads has each result set end at the rows a run keeps: its cursor is
	// closed, or the statement stopped where the driver would read a cursor to its end to close it.
	limit := stopAt{rows: p.WithSyntax(r.kit.Syntax).StopAt(query), each: p.CountLimit == 0}
	if limit.each && limit.rows > 0 && r.kit.Drains && r.kit.CanStop != nil {
		can, err := r.kit.CanStop(ctx, conn, query, held)
		if err != nil {
			return fail(err)
		}
		if !can {
			limit.rows = 0
		}
	}
	// stop ends the statement on the server and keeps the connection.
	sctx, stop := context.WithCancel(ctx)
	defer stop()
	rows, done, err := open(r.sent(context.WithValue(sctx, rowsReadKey{}, limit.rows)), conn, r.kit.Prepares, query, args)
	if err != nil && r.kit.Empty != nil && r.kit.Empty(err) {
		return send(dbselectv1.ExecuteQueryResponse_builder{Done: dbselectv1.StatementDone_builder{Index: proto.Uint32(index), CommandTag: proto.String(""), DurationMillis: proto.Uint64(uint64(time.Since(start).Milliseconds()))}.Build()}.Build())
	}
	if err != nil {
		return fail(err)
	}
	defer done()
	defer rows.Close()
	// total counts the rows of every result set, which the count limit and the tag take. ended is the last result
	// set read to its end or passed at its limit, which the next one's start or the statement's failure ends with a
	// ResultDone, and the statement's StatementDone otherwise. passed is a result set left at its limit: the
	// statement's rows were not all counted, so it has no tag.
	var total uint64
	var sets uint32
	var ended *resultCount
	passed := false
	endResult := func() error {
		if ended == nil {
			return nil
		}
		count := *ended
		ended = nil
		return send(dbselectv1.ExecuteQueryResponse_builder{
			ResultDone: dbselectv1.ResultDone_builder{
				Index:          proto.Uint32(index),
				Result:         proto.Uint32(sets - 1),
				RowCount:       proto.Uint64(count.rows),
				Truncated:      proto.Bool(count.truncated),
				RowCountCapped: proto.Bool(count.capped),
			}.Build(),
		}.Build())
	}
	failed := func(err error) error {
		if sendErr := endResult(); sendErr != nil {
			return sendErr
		}
		return fail(err)
	}
	for {
		reader, err := r.reader(rows)
		if err != nil {
			return failed(err)
		}
		// A result set of no columns is a count or a status between the ones that hold rows: MySQL's CALL ends
		// with one, and a SQL Server batch's UPDATE is one.
		if len(reader.columns) > 0 {
			if err := endResult(); err != nil {
				return err
			}
			count, err := r.stream(rows, reader, index, sets, p, limit, &total, fail, send)
			if err != nil {
				return err
			}
			sets++
			if count.capped && r.kit.Checks {
				if err := rows.Close(); err != nil {
					return failed(err)
				}
			}
			// A cursor that closes without reading its rows is passed for the next result set, where there is one.
			if count.capped && (!limit.each || r.kit.Drains || !rows.NextResultSet()) {
				// The rows past the limit are not read: the statement ends where it is, and so has no tag.
				if !limit.each || r.kit.Drains {
					stop()
				}
				_ = rows.Close()
				return send(dbselectv1.ExecuteQueryResponse_builder{
					Done: dbselectv1.StatementDone_builder{
						Index:          proto.Uint32(index),
						RowCount:       proto.Uint64(count.rows),
						Truncated:      proto.Bool(true),
						RowCountCapped: proto.Bool(true),
						DurationMillis: proto.Uint64(uint64(time.Since(start).Milliseconds())),
					}.Build(),
				}.Build())
			}
			ended = &count
			if count.capped {
				passed = true
				continue
			}
		}
		if !rows.NextResultSet() {
			break
		}
	}
	if err := rows.Err(); err != nil {
		return failed(err)
	}
	if err := rows.Close(); err != nil {
		return failed(err)
	}

	var last resultCount
	if ended != nil {
		last = *ended
	}
	verb := Verb(query)
	tag := verb
	var affected uint64
	if sets > 0 {
		tag = fmt.Sprintf("%s %d", verb, total)
	} else {
		n, err := r.kit.Affected(context.WithoutCancel(ctx), conn, verb)
		if err != nil && engine.CommitsOf(ctx) == engine.CommitsNothing {
			return fail(err)
		}
		if n > 0 {
			affected = uint64(n)
			tag = fmt.Sprintf("%s %d", verb, n)
		}
	}
	end := dbselectv1.StatementDone_builder{
		Index:          proto.Uint32(index),
		RowsAffected:   proto.Uint64(affected),
		RowCount:       proto.Uint64(last.rows),
		Truncated:      proto.Bool(last.truncated),
		DurationMillis: proto.Uint64(uint64(time.Since(start).Milliseconds())),
	}
	if !passed {
		end.CommandTag = proto.String(tag)
	}
	return send(dbselectv1.ExecuteQueryResponse_builder{Done: end.Build()}.Build())
}

// resultCount is a result set's end: the rows it produced, whether some of them were not sent, and whether its
// read ended at its limit, the rows past it neither read nor counted.
type resultCount struct {
	rows      uint64
	truncated bool
	capped    bool
}

// stopAt is where a statement's read ends: at rows, counted across its result sets or, with each, in each one.
// No rows is no limit.
type stopAt struct {
	rows int
	each bool
}

type rowsReadKey struct{}

// RowsRead is the most rows of a statement's result its caller reads, or 0 for all of them: for a driver that cannot
// stop a result it has begun to read.
func RowsRead(ctx context.Context) int {
	rows, _ := ctx.Value(rowsReadKey{}).(int)
	return rows
}

type exactlyKey struct{}

// Exactly marks a read of a table's own values, for a driver that has a cheaper way to read what it need not carry to
// the last byte.
func Exactly(ctx context.Context) context.Context { return context.WithValue(ctx, exactlyKey{}, true) }

// IsExact reports a ctx of Exactly.
func IsExact(ctx context.Context) bool { return ctx.Value(exactlyKey{}) != nil }

type withinKey struct{}

// Within has ReadAll stop after the row whose values make the result's this many bytes: its caller sees that there
// are fewer rows than it asked for.
func Within(ctx context.Context, bytes int) context.Context {
	return context.WithValue(ctx, withinKey{}, bytes)
}

// stream sends one result set's columns and its rows, p.MaxRows of them. total counts the statement's rows across
// its result sets; a count that is capped reached limit, the rows past it not read.
func (r *Runner) stream(rows *sql.Rows, reader *reader, index, result uint32, p engine.ExecParams, limit stopAt, total *uint64, fail func(error) error, send engine.Send) (count resultCount, err error) {
	err = send(dbselectv1.ExecuteQueryResponse_builder{
		Columns: dbselectv1.ResultColumns_builder{Index: proto.Uint32(index), Result: proto.Uint32(result), Columns: reader.columns}.Build(),
	}.Build())
	if err != nil {
		return count, err
	}
	var batch []*dbselectv1.Row
	size := 0
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		err := send(dbselectv1.ExecuteQueryResponse_builder{
			Rows: dbselectv1.RowBatch_builder{Index: proto.Uint32(index), Result: proto.Uint32(result), Rows: batch}.Build(),
		}.Build())
		batch, size = nil, 0
		return err
	}
	for rows.Next() {
		reached := *total
		if limit.each {
			reached = count.rows
		}
		if limit.rows > 0 && reached == uint64(limit.rows) {
			count.truncated, count.capped = true, true
			return count, flush()
		}
		*total++
		count.rows++
		if count.rows > uint64(p.MaxRows) {
			count.truncated = true
			continue
		}
		row, err := reader.row(rows)
		if err != nil {
			return count, fail(err)
		}
		batch = append(batch, row)
		if size += engine.SizeOf(row); len(batch) == engine.RowBatchSize || size >= engine.RowBatchBytes {
			if err := flush(); err != nil {
				return count, err
			}
		}
	}
	if err := flush(); err != nil {
		return count, err
	}
	if err := rows.Err(); err != nil {
		return count, fail(err)
	}
	return count, nil
}

// runExec runs a statement that returns no rows through Exec, whose result counts the rows it changed.
func (r *Runner) runExec(ctx context.Context, conn *sql.Conn, index uint32, query string, args []any, verb string, start time.Time, fail func(error) error, send engine.Send) error {
	result, err := conn.ExecContext(r.sent(ctx), query, args...)
	if err != nil {
		return fail(err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return fail(err)
	}
	return send(dbselectv1.ExecuteQueryResponse_builder{
		Done: dbselectv1.StatementDone_builder{
			Index:          proto.Uint32(index),
			CommandTag:     proto.String(fmt.Sprintf("%s %d", verb, n)),
			RowsAffected:   proto.Uint64(uint64(max(n, 0))),
			DurationMillis: proto.Uint64(uint64(time.Since(start).Milliseconds())),
		}.Build(),
	}.Build())
}

// lineStart is the 1-based character of the first word on the statement's line, from 1; zero for a line it lacks.
func lineStart(query string, line int) uint32 {
	if line < 1 {
		return 0
	}
	offset := 0
	for range line - 1 {
		i := strings.IndexByte(query[offset:], '\n')
		if i < 0 {
			return 0
		}
		offset += i + 1
	}
	rest := query[offset:]
	offset += len(rest) - len(strings.TrimLeftFunc(rest, unicode.IsSpace))
	return uint32(utf8.RuneCountInString(query[:offset])) + 1
}

// charAt is the 1-based character of the statement at a line and a character on it, each from 1; zero for a place
// it lacks.
func charAt(query string, line, column int) uint32 {
	if line < 1 || column < 1 {
		return 0
	}
	lines := strings.Split(query, "\n")
	if line > len(lines) || column > utf8.RuneCountInString(lines[line-1])+1 {
		return 0
	}
	before := 0
	for _, l := range lines[:line-1] {
		before += utf8.RuneCountInString(l) + 1
	}
	return uint32(before + column)
}

// Verb is a statement's first word in upper case, past any comments: SELECT, INSERT, CREATE.
func Verb(query string) string {
	s := query
	for {
		s = strings.TrimLeftFunc(s, unicode.IsSpace)
		switch {
		case strings.HasPrefix(s, "--"), strings.HasPrefix(s, "#"):
			_, s, _ = strings.Cut(s, "\n")
		case strings.HasPrefix(s, "/*"):
			_, after, found := strings.Cut(s, "*/")
			if !found {
				return "OK"
			}
			s = after
		default:
			end := strings.IndexFunc(s, func(c rune) bool { return !unicode.IsLetter(c) })
			if end < 0 {
				end = len(s)
			}
			if end == 0 {
				return "OK"
			}
			return strings.ToUpper(s[:end])
		}
	}
}
