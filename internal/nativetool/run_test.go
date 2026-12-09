//go:build !windows

package nativetool

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// script writes a program of body, run by sh, and returns its path.
func script(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tool")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// recorder keeps a run's events.
type recorder struct {
	mu     sync.Mutex
	events []*dbselectv1.ToolRunEvent
}

func (r *recorder) add(e *dbselectv1.ToolRunEvent) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, e)
}

func (r *recorder) outputs() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, e := range r.events {
		if e.HasOutput() {
			out = append(out, e.GetOutput())
		}
	}
	return out
}

func (r *recorder) end() *dbselectv1.ToolRunEnd {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, e := range r.events {
		if e.HasEnd() {
			return e.GetEnd()
		}
	}
	return nil
}

func TestRun(t *testing.T) {
	t.Setenv("PGSERVICE", "elsewhere")
	t.Setenv("MYSQL_HOST", "elsewhere")
	t.Setenv("ISC_PASSWORD", "inherited")
	t.Setenv("KRB5CCNAME", "/tmp/inherited")
	t.Setenv("DBSELECT_KEPT", "kept")
	tests := map[string]struct {
		tool  string
		inv   func(tool string) engine.Invocation
		stdin string
		// check reads the run: its events, the file, and Run's error.
		check func(t *testing.T, r *recorder, file string, err error)
	}{
		"the dump on stdout goes to the file and messages are lines": {
			tool: `printf 'line one\nline two\r\n' >&2; printf 'dump bytes'; printf 'last' >&2`,
			inv:  func(tool string) engine.Invocation { return engine.Invocation{Tool: tool, Stdout: true} },
			check: func(t *testing.T, r *recorder, file string, err error) {
				if err != nil {
					t.Fatalf("Run failed: %v", err)
				}
				if got, _ := os.ReadFile(file); string(got) != "dump bytes" {
					t.Errorf("The file holds %q, want the tool's stdout.", got)
				}
				if got := r.outputs(); !slices.Equal(got, []string{"line one", "line two", "last"}) {
					t.Errorf("Output lines %q.", got)
				}
				if end := r.end(); end.GetExitCode() != 0 || end.GetBytes() != uint64(len("dump bytes")) {
					t.Errorf("End = %v, want exit 0 and the file's bytes.", end)
				}
				if !r.events[0].HasCommand() {
					t.Errorf("The first event is %v, want the command line.", r.events[0])
				}
			},
		},
		"the restore is read from the file on stdin": {
			tool:  `wc -c >&2`,
			stdin: "twelve bytes",
			inv:   func(tool string) engine.Invocation { return engine.Invocation{Tool: tool, Stdin: true} },
			check: func(t *testing.T, r *recorder, _ string, err error) {
				if err != nil {
					t.Fatalf("Run failed: %v", err)
				}
				if got := r.outputs(); len(got) != 1 || strings.TrimSpace(got[0]) != "12" {
					t.Errorf("The tool read %q from stdin, want 12 bytes.", got)
				}
				if end := r.end(); end.GetBytes() != 12 {
					t.Errorf("End's bytes = %d, want 12.", end.GetBytes())
				}
			},
		},
		"a file is written 0600, named in an argument and a variable, and deleted": {
			tool: `stat -c %a "$1" >&2; cat "$1" >&2; printf '%s\n' "$SECRET_FILE" >&2; printf '%s\n' "$1" >&2`,
			inv: func(tool string) engine.Invocation {
				return engine.Invocation{
					Tool:  tool,
					Args:  []string{"{my.cnf}"},
					Env:   []string{"SECRET_FILE={my.cnf}"},
					Files: map[string]string{"my.cnf": "password=hunter2\n"},
				}
			},
			check: func(t *testing.T, r *recorder, _ string, err error) {
				if err != nil {
					t.Fatalf("Run failed: %v", err)
				}
				got := r.outputs()
				if len(got) != 4 || got[0] != "600" || got[1] != "password=hunter2" || got[2] != got[3] {
					t.Fatalf("The tool saw %q, want mode 600, the content, and one path twice.", got)
				}
				if _, err := os.Stat(got[3]); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("The run's file %s is left after it: %v", got[3], err)
				}
				if strings.Contains(r.events[0].GetCommand(), "hunter2") {
					t.Errorf("The command line %q holds the file's secret.", r.events[0].GetCommand())
				}
			},
		},
		"the connection's variables are not inherited": {
			tool: `env >&2`,
			inv: func(tool string) engine.Invocation {
				return engine.Invocation{Tool: tool, Env: []string{"PGPASSWORD=given"}}
			},
			check: func(t *testing.T, r *recorder, _ string, err error) {
				if err != nil {
					t.Fatalf("Run failed: %v", err)
				}
				env := r.outputs()
				for _, gone := range []string{"PGSERVICE=", "MYSQL_HOST=", "ISC_PASSWORD=", "KRB5CCNAME="} {
					if slices.ContainsFunc(env, func(kv string) bool { return strings.HasPrefix(kv, gone) }) {
						t.Errorf("The tool inherited %s.", gone)
					}
				}
				for _, kept := range []string{"PGPASSWORD=given", "DBSELECT_KEPT=kept"} {
					if !slices.Contains(env, kept) {
						t.Errorf("The tool lacks %s.", kept)
					}
				}
			},
		},
		"an exit code other than 0 is the end and the error": {
			tool: `printf 'one\ntwo\n' >&2; exit 3`,
			inv: func(tool string) engine.Invocation {
				return engine.Invocation{Tool: tool, ServerFile: "DATA_PUMP_DIR:x.dmp"}
			},
			check: func(t *testing.T, r *recorder, _ string, err error) {
				exit, ok := errors.AsType[*ExitError](err)
				if !ok || exit.Code != 3 || !slices.Equal(exit.Lines, []string{"one", "two"}) {
					t.Fatalf("Run = %v, want an ExitError of 3 with its lines.", err)
				}
				if end := r.end(); end.GetExitCode() != 3 || end.GetServerFile() != "DATA_PUMP_DIR:x.dmp" {
					t.Errorf("End = %v, want exit 3 and the server's file.", end)
				}
			},
		},
		"a line without end is cut": {
			tool: `head -c 10000 /dev/zero | tr '\0' x >&2`,
			inv:  func(tool string) engine.Invocation { return engine.Invocation{Tool: tool} },
			check: func(t *testing.T, r *recorder, _ string, err error) {
				if err != nil {
					t.Fatalf("Run failed: %v", err)
				}
				got := r.outputs()
				if len(got) != 1 || len(got[0]) != lineLimit+len("…") {
					t.Errorf("Lines of %d, want one cut at %d.", len(got), lineLimit)
				}
			},
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "file")
			if err := os.WriteFile(file, []byte(tc.stdin), 0o600); err != nil {
				t.Fatal(err)
			}
			f, err := os.OpenFile(file, os.O_RDWR, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			inv := tc.inv(script(t, tc.tool))
			if inv.Stdout {
				if err := f.Truncate(0); err != nil {
					t.Fatal(err)
				}
			}
			r := &recorder{}
			err = Run(t.Context(), inv, f, r.add)
			tc.check(t, r, file, err)
		})
	}
}

func TestRunCancel(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "child")
	// The tool starts a child of its own, which a kill of the tool alone would leave running.
	tool := script(t, `sh -c 'sleep 30; touch `+marker+`' & printf 'started\n' >&2; wait`)
	ctx, cancel := context.WithCancel(t.Context())
	r := &recorder{}
	done := make(chan error, 1)
	go func() { done <- Run(ctx, engine.Invocation{Tool: tool}, nil, r.add) }()
	deadline := time.Now().Add(5 * time.Second)
	for len(r.outputs()) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("Run = %v, want context.Canceled.", err)
		}
	case <-time.After(grace + 5*time.Second):
		t.Fatal("Run went on after its context ended.")
	}
	if r.end() != nil {
		t.Error("A cancelled run sent an end.")
	}
	out, _ := exec.Command("pgrep", "-f", "sleep 30; touch "+marker).Output()
	if strings.TrimSpace(string(out)) != "" {
		t.Errorf("The tool's child runs on after the cancel: %s", out)
	}
}

func TestCommandLine(t *testing.T) {
	got := CommandLine("/usr/bin/pg_dump", []string{"--host=db.example.com", "--table=\"public\".\"my table\"", "it's", ""})
	want := `/usr/bin/pg_dump --host=db.example.com '--table="public"."my table"' 'it'\''s' ''`
	if got != want {
		t.Errorf("CommandLine = %s, want %s.", got, want)
	}
}
