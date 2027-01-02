package postgres

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/MicahParks/dbselect/internal/engine"
)

// commitTx ends tx by engine.Commit: pgx closes the connection of a commit that it sent as the commit's context ends.
func commitTx(ctx context.Context, tx pgx.Tx) error { return engine.Commit(ctx, tx.Commit, answered) }

// answered reports an error that says what became of a commit. So does PostgreSQL as it ends a session: one that it ends
// while the commit, which it has kept, waits for a standby hears nothing. A pooler that lost the server says so by an
// error of its own, and CockroachDB answers 40003 where it does not know.
func answered(err error) bool {
	if errors.Is(err, pgx.ErrTxCommitRollback) || pgconn.SafeToRetry(err) {
		return true
	}
	refused, ok := errors.AsType[*pgconn.PgError](err)
	return ok && refused.Code != "40003" && !strings.HasPrefix(refused.Code, "08")
}
