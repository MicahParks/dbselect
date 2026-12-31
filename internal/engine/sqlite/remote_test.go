package sqlite

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine"
)

// shellEnv names a sqlite3 to run this package's whole suite through, as a file on a server is reached, on a shell of
// this machine in place of a server's.
const shellEnv = "DBSELECT_TEST_SQLITE3"

// here is a process of this machine.
type here struct {
	io.WriteCloser
	out, err io.Reader
	cmd      *exec.Cmd
	exited   chan struct{}
}

func (h *here) Out() io.Reader          { return h.out }
func (h *here) Err() io.Reader          { return h.err }
func (h *here) Exited() <-chan struct{} { return h.exited }
func (h *here) End()                    { _ = h.WriteCloser.Close() }
func (h *here) Close()                  { _ = h.WriteCloser.Close() }

func (h *here) Signal(_ context.Context, name string, pid int) {
	signal := os.Interrupt
	if name == "KILL" {
		signal = os.Kill
	}
	if p, err := os.FindProcess(pid); err == nil {
		_ = p.Signal(signal)
	}
}

// shellHere is the sqlite3 of this machine the transport's own tests run.
func shellHere(t *testing.T) string {
	t.Helper()
	path := os.Getenv(shellEnv)
	if path == "" {
		path, _ = exec.LookPath("sqlite3")
	}
	if path == "" {
		t.Skip("no sqlite3 is installed, and " + shellEnv + " names none")
	}
	return path
}

// startHere runs a command as sshd does, by a login shell, with the sqlite3 at path first on its PATH.
func startHere(t *testing.T, path string, login ...string) starter {
	t.Helper()
	dir := t.TempDir()
	if path != "" {
		path, err := filepath.Abs(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(path, filepath.Join(dir, "sqlite3")); err != nil {
			t.Fatal(err)
		}
	}
	return func(_ context.Context, command string) (process, error) {
		cmd := exec.Command(login[0], append(login[1:], "-c", command)...)
		cmd.Env = []string{"PATH=" + dir + ":/usr/bin:/bin", "HOME=" + dir}
		in, _ := cmd.StdinPipe()
		outRead, outWrite, _ := os.Pipe()
		errRead, errWrite, _ := os.Pipe()
		cmd.Stdout, cmd.Stderr = outWrite, errWrite
		err := cmd.Start()
		_, _ = outWrite.Close(), errWrite.Close()
		if err != nil {
			return nil, err
		}
		h := &here{WriteCloser: in, out: outRead, err: errRead, cmd: cmd, exited: make(chan struct{})}
		go func() {
			_ = cmd.Wait()
			close(h.exited)
		}()
		return h, nil
	}
}

// openShellOn opens p's file through the sqlite3 at path.
func openShellOn(t *testing.T, p engine.Params, path string) *DB {
	t.Helper()
	db, err := openFar(t.Context(), p, p.File, startHere(t, path, "/bin/sh"))
	if err != nil {
		t.Fatal(err)
	}
	// The suite holds as many connections as it asks for.
	db.db.SetMaxOpenConns(int(p.PoolSize))
	t.Cleanup(db.Close)
	return db
}

// uniqueCode is a unique constraint's code: a shell's message does not tell it from a primary key's.
func uniqueCode(db *DB) string {
	if db.far {
		return "SQLITE_CONSTRAINT"
	}
	return "SQLITE_CONSTRAINT_UNIQUE"
}

// needs skips what the server's SQLite has only from a version on.
func needs(t *testing.T, db *DB, minor int, what string) {
	t.Helper()
	if db.minor < minor {
		t.Skipf("SQLite 3.%d %s: 3.%d or later does", db.minor, what, minor)
	}
}

// needsReadOnly skips a query held read-only where the shell cannot hold one, which is refused.
func needsReadOnly(t *testing.T, db *DB) {
	t.Helper()
	if !db.far || db.minor > 40 {
		return
	}
	got := run(t, db, engine.ExecParams{SQL: "SELECT 1", MaxRows: 1, ReadOnly: true})
	if failed := got[1].GetFailed().GetError(); strings.Contains(failed.GetMessage(), "cannot hold a query read-only") {
		t.Skip(failed.GetMessage())
	}
}
