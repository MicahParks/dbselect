package elasticsearch

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// activityActions are the tasks the activity view lists, in place of sessions: SQL statements and searches, each
// its own request.
const activityActions = "indices:data/read/sql*,indices:data/read/search,cluster:admin/opensearch/sql*,cluster:admin/opensearch/ppl*"

const (
	// lateFor bounds the looks for the tasks of a statement that was still on its way as its run ended.
	lateFor = 15 * time.Second
	// cancelAgain is the time to the first of them, twice as long to each after it up to cancelSlow.
	cancelAgain = 50 * time.Millisecond
	cancelSlow  = time.Second
)

// task is one of the task API's, flat (group_by=none).
type task struct {
	Node            string            `json:"node"`
	ID              int64             `json:"id"`
	Action          string            `json:"action"`
	Description     string            `json:"description"`
	StartTimeMillis int64             `json:"start_time_in_millis"`
	Cancellable     bool              `json:"cancellable"`
	Cancelled       bool              `json:"cancelled"`
	ParentTaskID    string            `json:"parent_task_id"`
	Headers         map[string]string `json:"headers"`
}

// id is the task's in the task API's paths, node:number.
func (t task) id() string {
	return fmt.Sprintf("%s:%d", t.Node, t.ID)
}

// tasks are the running SQL statements and searches that are no other task's child, oldest first. Listing takes
// the cluster's monitor privilege.
func (d *DB) tasks(ctx context.Context) ([]task, error) {
	var answer struct {
		Tasks []task `json:"tasks"`
	}
	path := "/_tasks?detailed=true&group_by=none&actions=" + url.QueryEscape(activityActions)
	if _, err := d.client.do(ctx, request{method: http.MethodGet, path: path}, &answer); err != nil {
		return nil, fmt.Errorf("failed to list the running tasks: %w", err)
	}
	slices.SortFunc(answer.Tasks, func(a, b task) int { return int(a.StartTimeMillis - b.StartTimeMillis) })
	return slices.DeleteFunc(answer.Tasks, func(t task) bool { return t.ParentTaskID != "" }), nil
}

// Activity lists the running SQL statements and searches: a run's own, which carries its query id as X-Opaque-Id,
// is the connection's own, and its query is the statement the run is on, where OpenSearch's SQL plugin describes
// its searches by their query DSL.
func (d *DB) Activity(ctx context.Context) (engine.Activity, error) {
	tasks, err := d.tasks(ctx)
	if err != nil {
		return engine.Activity{}, err
	}
	own := map[string]string{}
	for id, r := range d.runs.All() {
		own[id] = r.on()
	}
	out := make([]*dbselectv1.BackendActivity, 0, len(tasks))
	for _, t := range tasks {
		state := "active"
		if t.Cancelled {
			state = "cancelling"
		}
		opaque := t.Headers["X-Opaque-Id"]
		statement, self := own[opaque]
		if !self || statement == "" {
			statement = strings.TrimSpace(t.Description)
		}
		out = append(out, dbselectv1.BackendActivity_builder{
			QueryId:         proto.String(t.id()),
			Database:        proto.String(d.info.Database),
			ApplicationName: proto.String(opaque),
			BackendType:     proto.String(t.Action),
			State:           proto.String(state),
			Query:           proto.String(statement),
			QueryStartTime:  timestamppb.New(time.UnixMilli(t.StartTimeMillis)),
			IsSelf:          proto.Bool(self),
			Client:          proto.Bool(t.Cancellable),
		}.Build())
	}
	return engine.Activity{Backends: out}, nil
}

// CancelQuery cancels a task, which the server stops at its next check: a search between its shards' phases.
func (d *DB) CancelQuery(ctx context.Context, s engine.Session) error {
	if s.QueryID == "" {
		return fmt.Errorf("%w: a task is cancelled by its id, node:number", errSettings)
	}
	var answer struct {
		NodeFailures []failure `json:"node_failures"`
		TaskFailures []failure `json:"task_failures"`
	}
	path := "/_tasks/" + url.PathEscape(s.QueryID) + "/_cancel"
	if _, err := d.client.do(ctx, request{method: http.MethodPost, path: path}, &answer); err != nil {
		return err
	}
	// A task that is gone, or a node that is, is a failure in a successful answer.
	failures := append(answer.NodeFailures, answer.TaskFailures...)
	if len(failures) == 0 {
		return nil
	}
	f := failures[0]
	e := &httpError{status: http.StatusNotFound, kind: f.Type, message: f.Reason}
	if f.CausedBy != nil {
		e.kind, e.message = f.CausedBy.Type, f.CausedBy.Reason
	}
	return e
}

// cancelTasks cancels the tasks of a run ended before its statement, and reports whether there were any: OpenSearch's SQL
// plugin runs a statement's searches on after its request is closed. It outlives the run's context, which is what ended,
// and does what the sign-in may: listing takes monitor, cancelling manage.
func (d *DB) cancelTasks(ctx context.Context, opaqueID string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, closeTimeout)
	defer cancel()
	tasks, err := d.tasks(ctx)
	if err != nil {
		return false, err
	}
	found := false
	for _, t := range tasks {
		if t.Headers["X-Opaque-Id"] == opaqueID {
			found = true
			_ = d.CancelQuery(ctx, engine.Session{QueryID: t.id()})
		}
	}
	return found, nil
}

// cancelLate cancels a run's tasks once the server has them: a statement still on its way to it has none yet, and runs
// there though its request was closed behind it. It stops at the first refusal, since a sign-in that may not list tasks
// never will.
func (d *DB) cancelLate(opaqueID string) {
	ctx, cancel := context.WithTimeout(context.Background(), lateFor)
	defer cancel()
	for wait := cancelAgain; ; wait = min(2*wait, cancelSlow) {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		if found, err := d.cancelTasks(ctx, opaqueID); found || err != nil {
			return
		}
	}
}

// failure is a node's or a task's in the task API's answer.
type failure struct {
	Type     string `json:"type"`
	Reason   string `json:"reason"`
	CausedBy *struct {
		Type   string `json:"type"`
		Reason string `json:"reason"`
	} `json:"caused_by"`
}
