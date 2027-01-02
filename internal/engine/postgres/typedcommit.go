package postgres

import (
	"context"
	"errors"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// schemaLeads begin a schema change, before which CockroachDB commits the open transaction.
var schemaLeads = []string{"CREATE", "ALTER", "DROP", "TRUNCATE", "COMMENT", "GRANT", "REVOKE", "REASSIGN", "REFRESH", "IMPORT", "RESTORE"}

// commits is what sql commits in a session whose transaction is status, as ReadyForQuery has it. A transaction that
// PREPARE TRANSACTION leaves to another session outlives its connection as a commit does.
func (d *DB) commits(sql string, syntax sqlsplit.Syntax, status byte) engine.Commits {
	const idle, open = 'I', 'T'
	words := sqlsplit.Words(sql, syntax, math.MaxInt)
	for i := range words {
		words[i] = strings.ToUpper(words[i])
	}
	word := func(i int) string {
		if i < len(words) {
			return words[i]
		}
		return ""
	}
	switch first := word(0); {
	case first == "COMMIT" && word(1) == "PREPARED":
		return engine.IsCommit
	case status != idle && status != open:
		// A failed transaction's COMMIT rolls it back.
		return engine.CommitsNothing
	case first == "COMMIT", first == "END", first == "PREPARE" && word(1) == "TRANSACTION",
		d.cockroach && first == "RELEASE" && words[len(words)-1] == "COCKROACH_RESTART":
		if status == open {
			return engine.IsCommit
		}
		return engine.CommitsNothing
	case status == open:
		if d.cockroach && slices.Contains(schemaLeads, first) {
			return engine.MayCommit
		}
		return engine.CommitsNothing
	case !engine.MayWrite(sql, syntax):
		return engine.CommitsNothing
	case first == "CALL", first == "DO":
		return engine.MayCommit
	}
	return engine.CommitsItself
}

// committing is ctx for the statement sql of a console's run.
func (d *DB) committing(ctx context.Context, kept *engine.RunCommits, pc *pgconn.PgConn, sql string, p engine.ExecParams) context.Context {
	if p.ReadOnly || p.Explain != dbselectv1.ExplainMode_EXPLAIN_MODE_UNSPECIFIED {
		return ctx
	}
	return kept.Typed(ctx, d.commits(sql, syntaxOf(pc), pc.TxStatus()))
}

// heard is the error of ctx's statement, or ErrCommitUnheard where it may have committed and err is no answer.
func heard(ctx context.Context, err error) error {
	switch engine.CommitsOf(ctx) {
	case engine.CommitsItself, engine.MayCommit:
		if !answered(err) {
			return engine.Unheard(ctx, err)
		}
	case engine.IsCommit:
		if errors.Is(err, engine.ErrCommitUnheard) {
			return engine.Unheard(ctx, err)
		}
	}
	return err
}

// commitTyped sends a commit the customer typed as Commit sends its own.
func (d *DB) commitTyped(ctx context.Context, pc *pgconn.PgConn, index uint32, sql string, send engine.Send) error {
	start := time.Now()
	var tag string
	err := engine.Commit(ctx, func(ctx context.Context) error {
		results, err := pc.Exec(ctx, sql).ReadAll()
		if len(results) > 0 {
			tag = results[len(results)-1].CommandTag.String()
		}
		return err
	}, answered)
	if err != nil {
		return failer(ctx, index, send)(err)
	}
	return send(dbselectv1.ExecuteQueryResponse_builder{
		Done: dbselectv1.StatementDone_builder{
			Index:          proto.Uint32(index),
			CommandTag:     proto.String(tag),
			RowsAffected:   proto.Uint64(0),
			RowCount:       proto.Uint64(0),
			Truncated:      proto.Bool(false),
			DurationMillis: proto.Uint64(uint64(time.Since(start).Milliseconds())),
		}.Build(),
	}.Build())
}

// routineCommits is what the call of a routine commits in no transaction: a procedure may commit as it goes.
func routineCommits(r *dbselectv1.RoutineDetails) engine.Commits {
	if r.GetKind() == dbselectv1.RoutineKind_ROUTINE_KIND_PROCEDURE {
		return engine.MayCommit
	}
	return engine.CommitsItself
}
