package service

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"connectrpc.com/connect/v2"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/drivers"
	"github.com/MicahParks/dbselect/internal/nativetool"
	"github.com/MicahParks/dbselect/internal/session"
)

// toolSession is a service over a config of one saved SQLite file, and a browser session holding it opened from
// the saved connection, opened once, and opened read-only.
func toolSession(t *testing.T) (*Service, context.Context, map[string]string) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "notes.db")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Connections = []config.Connection{{Name: "notes", Engine: "sqlite", File: file}}
	cfg.ToolPaths = map[string]string{"sqlite3": "/opt/sqlite/bin/sqlite3"}
	s := New(config.New(filepath.Join(t.TempDir(), "config.json"), cfg), nil, drivers.All(nil), slog.New(slog.DiscardHandler))
	sess := session.NewManager(session.Idle{}).Create()
	ids := make(map[string]string)
	driver, _ := drivers.All(nil).For(dbselectv1.Engine_ENGINE_SQLITE)
	for name, saved := range map[string]string{"saved": "notes", "once": "", "read-only": "notes"} {
		opened, err := driver.Open(t.Context(), engine.Params{File: file, ReadOnly: name == "read-only"})
		if err != nil {
			t.Fatal(err)
		}
		ids[name] = session.NewID()
		marks := session.Marks{Aim: aimOf(cfg.Connections[0].Params(cfg))}
		conn := sess.Add(ids[name], opened, saved, marks)
		t.Cleanup(conn.Close)
	}
	return s, session.NewContext(t.Context(), sess), ids
}

func TestToolRun(t *testing.T) {
	s, ctx, ids := toolSession(t)
	tests := map[string]struct {
		connection string
		runID      string
		// run is the run's work, given its job; err is what it ends with.
		run  func(t *testing.T, job nativetool.Job) error
		code connect.Code
	}{
		"a saved connection's job": {
			connection: ids["saved"],
			runID:      "r1",
			run: func(t *testing.T, job nativetool.Job) error {
				if job.Params.File == "" || job.Traits.Dump == nil || job.Locator.Overrides["sqlite3"] != "/opt/sqlite/bin/sqlite3" || job.Tunnel != nil {
					t.Errorf("The job is %+v.", job)
				}
				return nil
			},
		},
		"a read-only session's job says so": {
			connection: ids["read-only"],
			runID:      "r2",
			run: func(t *testing.T, job nativetool.Job) error {
				if !job.Params.ReadOnly {
					t.Error("The job of a read-only session may write.")
				}
				return nil
			},
		},
		"a connection opened once is refused": {connection: ids["once"], runID: "r3", code: connect.CodeFailedPrecondition},
		"a run with no id is refused":         {connection: ids["saved"], code: connect.CodeInvalidArgument},
		"a tool that exited badly ends the stream well": {
			connection: ids["saved"],
			runID:      "r4",
			run:        func(*testing.T, nativetool.Job) error { return &nativetool.ExitError{Tool: "sqlite3", Code: 1} },
		},
		"a missing tool": {
			connection: ids["saved"],
			runID:      "r5",
			run: func(*testing.T, nativetool.Job) error {
				return &nativetool.Missing{Tool: "sqlite3", Problem: "sqlite3 isn't installed"}
			},
			code: connect.CodeFailedPrecondition,
		},
		"a file that exists": {
			connection: ids["saved"],
			runID:      "r6",
			run:        func(*testing.T, nativetool.Job) error { return fmt.Errorf("%w: /x", nativetool.ErrExists) },
			code:       connect.CodeAlreadyExists,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			err := s.toolRun(ctx, tc.connection, tc.runID, func(_ context.Context, job nativetool.Job) error {
				return tc.run(t, job)
			})
			if got := connect.CodeOf(err); err != nil && got != tc.code || err == nil && tc.code != 0 {
				t.Errorf("toolRun = %v, want code %v.", err, tc.code)
			}
		})
	}
}

// A saved connection that now names another database gives the open one's dialog no tool: it would write there.
func TestToolRunOfAnEditedConnection(t *testing.T) {
	for name, tt := range map[string]struct {
		edit func(*config.Connection)
		code connect.Code
	}{
		"another file": {edit: func(c *config.Connection) { c.File += "x" }, code: connect.CodeFailedPrecondition},
		"another server": {edit: func(c *config.Connection) {
			c.Engine, c.File, c.Host, c.Database, c.Username = "postgresql", "", "db", "notes", "app"
		}, code: connect.CodeFailedPrecondition},
		"a new color": {edit: func(c *config.Connection) { c.Color = "#112233" }},
	} {
		t.Run(name, func(t *testing.T) {
			s, ctx, ids := toolSession(t)
			if _, err := s.store.Update(func(c *config.Config) error {
				tt.edit(&c.Connections[0])
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			ran := false
			err := s.toolRun(ctx, ids["saved"], "r", func(context.Context, nativetool.Job) error {
				ran = true
				return nil
			})
			if err != nil && connect.CodeOf(err) != tt.code || ran != (tt.code == 0) {
				t.Errorf("toolRun = %v, and ran = %t", err, ran)
			}
		})
	}
}

func TestCancelToolRun(t *testing.T) {
	s, ctx, ids := toolSession(t)
	started := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- s.toolRun(ctx, ids["saved"], "long", func(ctx context.Context, _ nativetool.Job) error {
			close(started)
			<-ctx.Done()
			return ctx.Err()
		})
	}()
	<-started
	err := s.toolRun(ctx, ids["saved"], "second", func(context.Context, nativetool.Job) error { return nil })
	if connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Errorf("A second run beside one = %v, want failed_precondition.", err)
	}
	if _, err := s.CancelToolRun(ctx, dbselectv1.CancelToolRunRequest_builder{ConnectionId: new(ids["saved"]), RunId: new("other")}.Build()); connect.CodeOf(err) != connect.CodeNotFound {
		t.Errorf("Cancelling another run = %v, want not_found.", err)
	}
	if _, err := s.CancelToolRun(ctx, dbselectv1.CancelToolRunRequest_builder{ConnectionId: new(ids["saved"]), RunId: new("long")}.Build()); err != nil {
		t.Fatalf("Failed to cancel: %v", err)
	}
	select {
	case err := <-done:
		if connect.CodeOf(err) != connect.CodeCanceled {
			t.Errorf("The cancelled run = %v, want canceled.", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("The run went on after its cancel.")
	}
	if err := s.toolRun(ctx, ids["saved"], "after", func(context.Context, nativetool.Job) error { return nil }); err != nil {
		t.Errorf("A run after the cancelled one was refused: %v", err)
	}
}
