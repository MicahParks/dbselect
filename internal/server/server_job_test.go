package server

import (
	"context"
	"testing"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlite"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// scheduling is SQLite with jobs, to hold what every engine's calls pass through: which of them reached the server.
type scheduling struct {
	engine.Driver
	done *[]string
}

func (s scheduling) Open(ctx context.Context, p engine.Params) (engine.DB, error) {
	db, err := s.Driver.Open(ctx, p)
	if err != nil {
		return nil, err
	}
	return schedulingDB{db, s.done}, nil
}

type schedulingDB struct {
	engine.DB
	done *[]string
}

func (schedulingDB) Jobs(context.Context) (engine.Jobs, error) {
	return engine.Jobs{
		Scheduler: dbselectv1.JobScheduler_builder{Name: proto.String("a scheduler")}.Build(),
		Jobs:      []*dbselectv1.ServerJob{{}},
	}, nil
}

func (schedulingDB) JobRuns(_ context.Context, _ *dbselectv1.ServerJobKey, limit int) (engine.JobRuns, error) {
	return engine.Newest(make([]*dbselectv1.ServerJobRun, limit+1), limit), nil
}

func (s schedulingDB) SetJobEnabled(_ context.Context, job *dbselectv1.ServerJobKey, enabled bool) (string, error) {
	return s.change(job, map[bool]string{true: "enabled", false: "disabled"}[enabled])
}

func (s schedulingDB) RunJob(_ context.Context, job *dbselectv1.ServerJobKey) (string, error) {
	return s.change(job, "ran")
}

func (s schedulingDB) change(job *dbselectv1.ServerJobKey, what string) (string, error) {
	if job.GetName() == "gone" {
		return "", engine.ErrJobNotFound
	}
	*s.done = append(*s.done, what+" "+job.GetName())
	return "the server's words", nil
}

func jobsServer(t *testing.T) (*testServer, *[]string) {
	t.Helper()
	file := newFile(t)
	cfg := sqliteConfig(file)
	cfg.Connections = append(cfg.Connections, config.Connection{Name: "notes-guarded", Engine: "sqlite", File: file, ConfirmWrites: true})
	var done []string
	return startWith(t, cfg, engine.Drivers{dbselectv1.Engine_ENGINE_SQLITE: scheduling{sqlite.Driver{}, &done}}), &done
}

func TestServerJobs(t *testing.T) {
	s, done := jobsServer(t)
	b := s.browser(t)
	job := dbselectv1.ServerJobKey_builder{Name: proto.String("nightly")}.Build()
	tests := map[string]struct {
		connection string
		confirmed  bool
		want       connect.Code
	}{
		"a connection that writes":              {connection: "notes"},
		"a read-only session":                   {connection: "notes-locked", want: connect.CodeFailedPrecondition},
		"a read-only session, confirmed":        {connection: "notes-locked", confirmed: true, want: connect.CodeFailedPrecondition},
		"a connection that confirms writes":     {connection: "notes-guarded", want: connect.CodeFailedPrecondition},
		"a connection whose write is confirmed": {connection: "notes-guarded", confirmed: true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			id := proto.String(b.connect(t, saved(tt.connection)).GetId())
			calls := map[string]func(key *dbselectv1.ServerJobKey) (string, error){
				"ran": func(key *dbselectv1.ServerJobKey) (string, error) {
					got, err := b.db.RunServerJob(t.Context(), dbselectv1.RunServerJobRequest_builder{ConnectionId: id, Job: key, WritesConfirmed: &tt.confirmed}.Build())
					return got.GetMessage(), err
				},
				"enabled": func(key *dbselectv1.ServerJobKey) (string, error) {
					got, err := b.db.SetServerJobEnabled(t.Context(), dbselectv1.SetServerJobEnabledRequest_builder{ConnectionId: id, Job: key, Enabled: proto.Bool(true), WritesConfirmed: &tt.confirmed}.Build())
					return got.GetMessage(), err
				},
				"disabled": func(key *dbselectv1.ServerJobKey) (string, error) {
					got, err := b.db.SetServerJobEnabled(t.Context(), dbselectv1.SetServerJobEnabledRequest_builder{ConnectionId: id, Job: key, Enabled: proto.Bool(false), WritesConfirmed: &tt.confirmed}.Build())
					return got.GetMessage(), err
				},
			}
			for what, call := range calls {
				*done = nil
				said, err := call(job)
				if tt.want != 0 {
					wantCode(t, err, tt.want)
					if len(*done) != 0 {
						t.Errorf("refused, and the server was still asked: %q", *done)
					}
					continue
				}
				if err != nil || said != "the server's words" || len(*done) != 1 || (*done)[0] != what+" nightly" {
					t.Errorf("%s: %q, %v, and the server was asked %q", what, said, err, *done)
				}
				_, err = call(dbselectv1.ServerJobKey_builder{Name: proto.String("gone")}.Build())
				wantCode(t, err, connect.CodeNotFound)
			}
			listed, err := b.db.ListServerJobs(t.Context(), dbselectv1.ListServerJobsRequest_builder{ConnectionId: id}.Build())
			if err != nil || len(listed.GetJobs()) != 1 || listed.GetScheduler().GetName() != "a scheduler" {
				t.Errorf("listed %v, %v", listed, err)
			}
		})
	}
	t.Run("runs", func(t *testing.T) {
		id := proto.String(b.connect(t, saved("notes")).GetId())
		for asked, want := range map[uint32]struct {
			runs int
			more bool
		}{0: {50, true}, 7: {7, true}, 5000: {1000, false}} {
			got, err := b.db.ListServerJobRuns(t.Context(), dbselectv1.ListServerJobRunsRequest_builder{ConnectionId: id, Job: job, PageSize: &asked}.Build())
			if err != nil || len(got.GetRuns()) != want.runs || got.GetMore() != want.more {
				t.Errorf("a page of %d is %d runs, more %v, %v", asked, len(got.GetRuns()), got.GetMore(), err)
			}
		}
	})
}
