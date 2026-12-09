//go:build !windows

package hostcmd

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestSandbox runs inside the Flatpak, with DBSELECT_TEST_FLATPAK naming a directory of the host's that the sandbox
// does not see, holding an executable file named tool.
func TestSandbox(t *testing.T) {
	hostDir := os.Getenv("DBSELECT_TEST_FLATPAK")
	if hostDir == "" {
		t.Skip("DBSELECT_TEST_FLATPAK names no directory of the host's: run the test inside the Flatpak")
	}
	h := Detect()
	if !h.Sandboxed() {
		t.Fatal("DBSELECT_TEST_FLATPAK is set outside a Flatpak sandbox.")
	}
	if _, err := os.Stat(hostDir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("The sandbox sees %s: %v", hostDir, err)
	}
	shared := func(t *testing.T) string {
		dir, err := os.MkdirTemp(h.TempDir(), "hostcmd-test-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(dir) })
		return dir
	}
	output := func(t *testing.T, program string, args []string, env Env) string {
		cmd, err := h.Command(t.Context(), program, args, env)
		if err != nil {
			t.Fatal(err)
		}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s failed: %v: %s", program, err, out)
		}
		return string(out)
	}
	tests := map[string]struct {
		run func(t *testing.T)
	}{
		"a program runs on the host, found on its PATH": {
			run: func(t *testing.T) {
				if got := output(t, "sh", []string{"-c", "test -e /.flatpak-info && echo sandbox || echo host"}, Env{}); got != "host\n" {
					t.Errorf("The program ran in the %s.", strings.TrimSpace(got))
				}
			},
		},
		"a program not on the host's PATH": {
			run: func(t *testing.T) {
				cmd, err := h.Command(t.Context(), "dbselect-test-no-such-program", nil, Env{})
				if err != nil {
					t.Fatal(err)
				}
				if err := cmd.Run(); !errors.Is(err, exec.ErrNotFound) {
					t.Errorf("Run() = %v, want exec.ErrNotFound", err)
				}
			},
		},
		"a path that is no program to run": {
			run: func(t *testing.T) {
				for path, want := range map[string]error{"/dev/null": fs.ErrPermission, hostDir: fs.ErrPermission, filepath.Join(hostDir, "missing"): fs.ErrNotExist} {
					cmd, err := h.Command(t.Context(), path, nil, Env{})
					if err != nil {
						t.Fatal(err)
					}
					if err := cmd.Run(); !errors.Is(err, want) {
						t.Errorf("Run(%s) = %v, want %v", path, err, want)
					}
				}
			},
		},
		"files the sandbox does not see": {
			run: func(t *testing.T) {
				found, err := h.Files(t.Context(), []Lookup{{Path: filepath.Join(hostDir, "tool")}, {Path: filepath.Join(hostDir, "*"), Glob: true}, {Path: filepath.Join(hostDir, "missing")}})
				if err != nil {
					t.Fatal(err)
				}
				if len(found[0]) != 1 || found[0][0].Mode&0o111 == 0 || !slices.ContainsFunc(found[1], func(f File) bool { return f.Path == found[0][0].Path }) || len(found[2]) != 0 {
					t.Errorf("Files() = %v", found)
				}
			},
		},
		"the environment comes through a pipe, never the command line": {
			run: func(t *testing.T) {
				cmd, err := h.Command(t.Context(), "sh", []string{"-c", `printf '%s\n' "$PGPASSWORD" "$DBSELECT_SECRET" "$HOME"; env | cut -d = -f 1 | grep '^PG' || true`}, Env{Drop: []string{"PG"}, Set: []string{"PGPASSWORD=hunter2", "DBSELECT_SECRET=two words\nand a line"}})
				if err != nil {
					t.Fatal(err)
				}
				if slices.ContainsFunc(cmd.Args, func(a string) bool { return strings.Contains(a, "hunter2") }) {
					t.Fatalf("flatpak-spawn's command line holds the secret: %q", cmd.Args)
				}
				home, err := h.Getenv(t.Context(), "HOME")
				if err != nil || home == "" {
					t.Fatalf("The host has no HOME (%v).", err)
				}
				out, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatal(err)
				}
				if want := "hunter2\ntwo words\nand a line\n" + home + "\nPGPASSWORD\n"; string(out) != want {
					t.Errorf("The program read %q, want %q: what was set, the host's HOME, and no other PG variable.", out, want)
				}
			},
		},
		"a file the sandbox writes for the program": {
			run: func(t *testing.T) {
				file := filepath.Join(shared(t), "my.cnf")
				if err := os.WriteFile(file, []byte("password=hunter2\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				if got := output(t, "sh", []string{"-c", `stat -c %a "$1"; cat "$1"`, "sh", file}, Env{}); got != "600\npassword=hunter2\n" {
					t.Errorf("The program read %q.", got)
				}
			},
		},
		"standard input and output are the program's": {
			run: func(t *testing.T) {
				cmd, err := h.Command(t.Context(), "wc", []string{"-c"}, Env{})
				if err != nil {
					t.Fatal(err)
				}
				cmd.Stdin = strings.NewReader("twelve bytes")
				out, err := cmd.CombinedOutput()
				if err != nil || strings.TrimSpace(string(out)) != "12" {
					t.Errorf("wc -c read %q (%v), want 12 bytes.", out, err)
				}
			},
		},
		"the program's exit code": {
			run: func(t *testing.T) {
				cmd, err := h.Command(t.Context(), "sh", []string{"-c", "exit 3"}, Env{})
				if err != nil {
					t.Fatal(err)
				}
				if err := cmd.Run(); cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 3 {
					t.Errorf("Run() = %v, want exit code 3", err)
				}
			},
		},
		"a terminate reaches the program's whole group": {
			run: func(t *testing.T) {
				marker := filepath.Join(shared(t), "terminated")
				cmd, err := h.Command(t.Context(), "sh", []string{"-c", `sh -c 'trap "echo child > ` + marker + `; exit 0" TERM; sleep 31 & wait' & wait`}, Env{})
				if err != nil {
					t.Fatal(err)
				}
				if err := cmd.Start(); err != nil {
					t.Fatal(err)
				}
				time.Sleep(time.Second)
				if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
					t.Fatal(err)
				}
				_ = cmd.Wait()
				waitFor(t, func() bool { _, err := os.Stat(marker); return err == nil }, "the program's child was not terminated")
				noneLeft(t, h, "sleep 31")
			},
		},
		"a kill of flatpak-spawn kills the program's whole group": {
			run: func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				cmd, err := h.Command(ctx, "sh", []string{"-c", `sh -c 'trap "" TERM INT; sleep 32' & wait`}, Env{})
				if err != nil {
					t.Fatal(err)
				}
				cmd.WaitDelay = time.Second
				if err := cmd.Start(); err != nil {
					t.Fatal(err)
				}
				time.Sleep(time.Second)
				cancel()
				_ = cmd.Wait()
				noneLeft(t, h, "sleep 32")
			},
		},
	}
	for name, tc := range tests {
		t.Run(name, tc.run)
	}
}

func waitFor(t *testing.T, done func() bool, failure string) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if done() {
			return
		}
	}
	t.Error(failure)
}

// noneLeft fails the test while the host runs a process whose command line is args, for up to 5s.
func noneLeft(t *testing.T, h Host, args string) {
	t.Helper()
	waitFor(t, func() bool {
		cmd, err := h.Command(t.Context(), "sh", []string{"-c", `for p in /proc/[0-9]*; do tr '\0' ' ' < "$p/cmdline" 2>/dev/null; echo; done`}, Env{})
		if err != nil {
			t.Fatal(err)
		}
		out, err := cmd.CombinedOutput()
		return err == nil && !strings.Contains(string(out), args+" ")
	}, "the host still runs "+args)
}
