package sqldb

import (
	"context"
	"database/sql"
	"time"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

const analyzeSavepoint = "dbselect_analyze"

// runExplain sends the statement's plan as its end, in place of its rows.
func (r *Runner) runExplain(ctx context.Context, conn *sql.Conn, run *engine.Running, index uint32, query string, args []any, p engine.ExecParams, send engine.Send) error {
	start := time.Now()
	plan, err := r.kit.Explain(ctx, conn, query, args, p.Explain == dbselectv1.ExplainMode_EXPLAIN_MODE_ANALYZE)
	if err != nil {
		return r.failer(ctx, run, index, query, send)(err)
	}
	return sendPlan(index, plan, start, send)
}

// runTyped runs a statement typed as an EXPLAIN the engine draws as a tree, as it was written, and sends its plan
// as runExplain does: convert reads the one value it returns.
func (r *Runner) runTyped(ctx context.Context, conn *sql.Conn, run *engine.Running, index uint32, query string, args []any, convert PlanReader, send engine.Send) error {
	start := time.Now()
	var text string
	err := Query(ctx, conn, r.kit.Prepares, query, args, OneText(&text))
	if err != nil {
		return r.failer(ctx, run, index, query, send)(err)
	}
	plan, err := convert(ctx, conn, text)
	if err != nil {
		return r.failer(ctx, run, index, query, send)(err)
	}
	return sendPlan(index, plan, start, send)
}

func sendPlan(index uint32, plan *dbselectv1.Plan, start time.Time, send engine.Send) error {
	return send(dbselectv1.ExecuteQueryResponse_builder{
		Done: dbselectv1.StatementDone_builder{
			Index:          proto.Uint32(index),
			CommandTag:     proto.String("EXPLAIN"),
			Plan:           plan,
			DurationMillis: proto.Uint64(uint64(time.Since(start).Milliseconds())),
		}.Build(),
	}.Build())
}

// RolledBack runs fn on conn in a transaction it rolls back after: a savepoint inside the customer's own, so only
// what fn did is taken back.
func (r *Runner) RolledBack(ctx context.Context, conn *sql.Conn, fn func() error) error {
	state, err := r.kit.Transaction(ctx, conn)
	if err != nil {
		return err
	}
	begin, end := r.kit.Begin, []string{"ROLLBACK"}
	if begin == "" {
		begin = "BEGIN"
	}
	if state != dbselectv1.TransactionState_TRANSACTION_STATE_NONE {
		save := r.savepoint(analyzeSavepoint)
		begin, end = save.Set, []string{save.RollbackTo}
		if save.Release != "" {
			end = append(end, save.Release)
		}
	}
	if _, err := conn.ExecContext(ctx, begin); err != nil {
		return err
	}
	defer func() {
		for _, statement := range end {
			_, _ = conn.ExecContext(context.WithoutCancel(ctx), statement)
		}
	}()
	return fn()
}
