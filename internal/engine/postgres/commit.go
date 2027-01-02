package postgres

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/MicahParks/dbselect/internal/engine"
)

// commitTx ends tx by engine.Commit: pgx closes the connection of a commit that it sent as the commit's context ends.
func commitTx(ctx context.Context, tx pgx.Tx) error { return engine.Commit(ctx, tx.Commit, answered) }

// endsBefore are the codes that PostgreSQL itself ends a session by before it has kept the commit: one that it ends while
// the commit waits for a standby hears nothing.
var endsBefore = []string{"25P03", "25P04", "57P01", "57P05"}

// answered reports an error that says what became of a commit. A pooler that lost the server ends the session by an
// error of its own, of whatever code, a server that fails at its log by a PANIC, and CockroachDB answers 40003 where it
// does not know.
func answered(err error) bool {
	if errors.Is(err, pgx.ErrTxCommitRollback) || pgconn.SafeToRetry(err) {
		return true
	}
	refused, ok := errors.AsType[*pgconn.PgError](err)
	switch {
	case !ok, refused.Code == "40003", strings.HasPrefix(refused.Code, "08"):
		return false
	case refused.SeverityUnlocalized == "FATAL", refused.SeverityUnlocalized == "PANIC":
		return slices.Contains(endsBefore, refused.Code)
	}
	return true
}
