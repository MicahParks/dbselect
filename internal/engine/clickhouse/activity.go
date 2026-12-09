package clickhouse

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// activitySQL lists the running queries, which ClickHouse lists in place of sessions: an idle connection is in no
// list. A query a distributed one sent to this server is the server's own. An HTTP client's name is its User-Agent.
const activitySQL = `
SELECT query_id, user, toString(address), elapsed, query, if(client_name = '', http_user_agent, client_name),
       current_database, is_initial_query,
       is_cancelled, query_kind
FROM system.processes
ORDER BY elapsed DESC`

func (d *DB) Activity(ctx context.Context) (engine.Activity, error) {
	now := time.Now()
	var out []*dbselectv1.BackendActivity
	err := d.each(ctx, activitySQL, nil, func(rows *sql.Rows) error {
		var id, user, address, query, clientName, database, kind string
		var elapsed float64
		var initial, cancelled bool
		if err := rows.Scan(&id, &user, &address, &elapsed, &query, &clientName, &database, &initial, &cancelled, &kind); err != nil {
			return err
		}
		state := "active"
		if cancelled {
			state = "cancelling"
		}
		application, _, _ := strings.Cut(clientName, " ")
		out = append(out, dbselectv1.BackendActivity_builder{
			QueryId:         proto.String(id),
			Database:        proto.String(database),
			Username:        proto.String(user),
			ApplicationName: proto.String(application),
			ClientAddress:   proto.String(strings.TrimPrefix(address, "::ffff:")),
			BackendType:     proto.String(kind),
			State:           proto.String(state),
			Query:           proto.String(query),
			QueryStartTime:  timestamppb.New(now.Add(-time.Duration(elapsed * float64(time.Second)))),
			IsSelf:          proto.Bool(d.connector.running.Has(id)),
			Client:          proto.Bool(initial),
		}.Build())
		return nil
	})
	if err != nil {
		return engine.Activity{}, fmt.Errorf("failed to list the running queries: %w", err)
	}
	return engine.Activity{Backends: out, ReadTime: now}, nil
}

var errNotRunning = errors.New("the query is not running")

// CancelQuery stops a running query by its id: KILL QUERY, which needs SELECT on system.processes and, for
// another login's query, KILL QUERY.
func (d *DB) CancelQuery(ctx context.Context, s engine.Session) error {
	if s.QueryID == "" {
		return errors.New("a query to cancel needs its id")
	}
	found := false
	err := d.each(ctx, "KILL QUERY WHERE query_id = ? ASYNC", []any{s.QueryID}, func(*sql.Rows) error {
		found = true
		return nil
	})
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("%w: %s", errNotRunning, s.QueryID)
	}
	return nil
}
