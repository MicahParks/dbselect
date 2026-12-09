//go:build !windows

package nativetool

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/hostcmd"
)

// TestSandbox runs inside the Flatpak, with DBSELECT_TEST_FLATPAK naming a directory of the host's that the sandbox
// does not see, holding a pg_dump that prints "pg_dump (PostgreSQL) 18.4".
func TestSandbox(t *testing.T) {
	hostDir := os.Getenv("DBSELECT_TEST_FLATPAK")
	if hostDir == "" {
		t.Skip("DBSELECT_TEST_FLATPAK names no directory of the host's: run the test inside the Flatpak")
	}
	host := hostcmd.Detect()
	if !host.Sandboxed() {
		t.Fatal("DBSELECT_TEST_FLATPAK is set outside a Flatpak sandbox.")
	}
	hostTool := func(t *testing.T, body string) string {
		dir, err := os.MkdirTemp(host.TempDir(), "nativetool-test-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(dir) })
		path := filepath.Join(dir, "tool")
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		return path
	}
	tests := map[string]struct {
		run func(t *testing.T)
	}{
		"a tool only the host has is found, with its version": {
			run: func(t *testing.T) {
				l := System(nil)
				l.Dirs = append(l.Dirs, hostDir)
				found, err := l.Pick(t.Context(), "pg_dump", dbselectv1.Engine_ENGINE_POSTGRESQL, "17.6")
				if err != nil || found.Path != filepath.Join(hostDir, "pg_dump") || found.Version != "18.4" {
					t.Errorf("Pick = %s %s, %v; want the host's pg_dump 18.4", found.Path, found.Version, err)
				}
			},
		},
		"an override the host has, and one it does not": {
			run: func(t *testing.T) {
				l := System(map[string]string{"pg_dump": filepath.Join(hostDir, "pg_dump"), "psql": filepath.Join(hostDir, "missing")})
				found, err := l.Find(t.Context(), "pg_dump")
				if err != nil || len(found) != 1 || found[0].Version != "18.4" || found[0].Problem != "" {
					t.Errorf("Find(pg_dump) = %+v, %v", found, err)
				}
				found, err = l.Find(t.Context(), "psql")
				if err != nil || len(found) != 1 || !strings.HasSuffix(found[0].Problem, "was not found") {
					t.Errorf("Find(psql) = %+v, %v", found, err)
				}
			},
		},
		"a dump reads its file and variables on the host and writes here": {
			run: func(t *testing.T) {
				tool := hostTool(t, `test -e /.flatpak-info || echo host >&2; stat -c %a "$1" >&2; cat "$1" >&2; printf '%s\n' "$1" >&2; printf '%s' "$SECRET"`)
				path := filepath.Join(t.TempDir(), "dump")
				file, err := os.Create(path)
				if err != nil {
					t.Fatal(err)
				}
				defer file.Close()
				r := &recorder{}
				inv := engine.Invocation{Tool: tool, Args: []string{"{my.cnf}"}, Env: []string{"SECRET=hunter2"}, Files: map[string]string{"my.cnf": "password=hunter2\n"}, Stdout: true}
				if err := Run(t.Context(), inv, file, r.add); err != nil {
					t.Fatalf("Run failed: %v", err)
				}
				out := r.outputs()
				if len(out) != 4 || out[0] != "host" || out[1] != "600" || out[2] != "password=hunter2" {
					t.Fatalf("The tool saw %q, want the host, mode 600, and the file's content.", out)
				}
				if _, err := os.Stat(out[3]); !errors.Is(err, fs.ErrNotExist) {
					t.Errorf("The run's file %s is left after it: %v", out[3], err)
				}
				if got, _ := os.ReadFile(path); string(got) != "hunter2" {
					t.Errorf("The dump holds %q, want the tool's standard output.", got)
				}
				if strings.Contains(r.events[0].GetCommand(), "hunter2") {
					t.Errorf("The command line %q holds the secret.", r.events[0].GetCommand())
				}
			},
		},
		"a restore is read on the host's standard input": {
			run: func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "dump")
				if err := os.WriteFile(path, []byte("twelve bytes"), 0o600); err != nil {
					t.Fatal(err)
				}
				file, err := os.Open(path)
				if err != nil {
					t.Fatal(err)
				}
				defer file.Close()
				r := &recorder{}
				if err := Run(t.Context(), engine.Invocation{Tool: hostTool(t, `wc -c >&2`), Stdin: true}, file, r.add); err != nil {
					t.Fatalf("Run failed: %v", err)
				}
				if got := r.outputs(); len(got) != 1 || strings.TrimSpace(got[0]) != "12" {
					t.Errorf("The tool read %q, want 12 bytes.", got)
				}
			},
		},
		"a cancel stops the tool's whole group on the host": {
			run: func(t *testing.T) {
				tool := hostTool(t, `sh -c 'sleep 33' & printf 'started\n' >&2; wait`)
				ctx, cancel := context.WithCancel(t.Context())
				r := &recorder{}
				done := make(chan error, 1)
				go func() { done <- Run(ctx, engine.Invocation{Tool: tool}, nil, r.add) }()
				for deadline := time.Now().Add(5 * time.Second); len(r.outputs()) == 0 && time.Now().Before(deadline); {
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
				cmd, err := host.Command(t.Context(), "sh", []string{"-c", `for p in /proc/[0-9]*; do tr '\0' ' ' < "$p/cmdline" 2>/dev/null; echo; done`}, hostcmd.Env{})
				if err != nil {
					t.Fatal(err)
				}
				out, err := cmd.CombinedOutput()
				if err != nil || slices.ContainsFunc(strings.Split(string(out), "\n"), func(line string) bool { return line == "sleep 33 " }) {
					t.Errorf("The tool's child runs on after the cancel (%v).", err)
				}
			},
		},
	}
	for name, tc := range tests {
		t.Run(name, tc.run)
	}
}
