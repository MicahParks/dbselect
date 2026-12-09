package trino

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/trinodb/trino-go-client/trino"
	"google.golang.org/protobuf/types/known/timestamppb"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// activitySQL lists the queries that have not ended, which Trino lists in place of sessions: its protocol holds
// no connection, and a finished query stays listed for a while.
const activitySQL = `
SELECT query_id, state, "user", coalesce(source, ''), query, created
FROM system.runtime.queries
WHERE state NOT IN ('FINISHED', 'FAILED')
ORDER BY created`

func (d *DB) Activity(ctx context.Context) (engine.Activity, error) {
	var out []*dbselectv1.BackendActivity
	err := d.each(ctx, activitySQL, nil, func(rows *sql.Rows) error {
		var id, state, user, source, query string
		var created time.Time
		if err := rows.Scan(&id, &state, &user, &source, &query, &created); err != nil {
			return err
		}
		// The listing lists itself, and another's listing, which are no one's to watch or to cancel.
		if query == activitySQL {
			return nil
		}
		out = append(out, dbselectv1.BackendActivity_builder{
			QueryId:         new(id),
			Database:        new(""),
			Username:        new(user),
			ApplicationName: new(source),
			BackendType:     new("query"),
			State:           new(stateOf(state)),
			Query:           new(query),
			QueryStartTime:  timestamppb.New(created),
			IsSelf:          new(source == d.source && user == d.info.Username),
			Client:          new(true),
		}.Build())
		return nil
	})
	if err != nil {
		return engine.Activity{}, fmt.Errorf("failed to list the running queries: %w", err)
	}
	return engine.Activity{Backends: out}, nil
}

// stateOf is a query's state as the activity view words one: active while it runs, else Trino's own word.
func stateOf(state string) string {
	if state == "RUNNING" {
		return "active"
	}
	return strings.ToLower(strings.ReplaceAll(state, "_", " "))
}

var errNotRunning = errors.New("the query is not running")

// CancelQuery stops a query by its id: system.runtime.kill_query, another user's where the server's access
// control allows it.
func (d *DB) CancelQuery(ctx context.Context, s engine.Session) error {
	if s.QueryID == "" {
		return errors.New("a query to cancel needs its id")
	}
	_, err := d.db.ExecContext(ctx, "CALL system.runtime.kill_query(query_id => ?, message => 'Cancelled from dbSelect')", s.QueryID)
	var refused *trino.ErrTrino
	if errors.As(err, &refused) && (refused.ErrorName == "NOT_FOUND" || strings.HasPrefix(refused.Message, "Target query is not running")) {
		return fmt.Errorf("%w: %s", errNotRunning, s.QueryID)
	}
	return err
}
