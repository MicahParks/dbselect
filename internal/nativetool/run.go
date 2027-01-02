package nativetool

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/crash"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/hostcmd"
)

const (
	// lineLimit cuts a line of the tool's messages: they are read by a person, and a tool may print without end.
	lineLimit = 4 << 10
	// complaintLines are the last lines of its messages an ExitError keeps.
	complaintLines = 5
	// tick is how often the bytes moved so far are sent.
	tick = 250 * time.Millisecond
	// grace is how long a tool stopped by its context's end has to end before it is killed.
	grace = 2 * time.Second
)

// ExitError is a tool that ran and ended with a code other than 0. Its last lines are what it wrote last.
type ExitError struct {
	Tool  string
	Code  int
	Lines []string
}

func (e *ExitError) Error() string {
	msg := fmt.Sprintf("%s ended with exit code %d", e.Tool, e.Code)
	if len(e.Lines) > 0 {
		msg += ": " + strings.Join(e.Lines, " ")
	}
	return msg
}

// Run runs inv, whose Tool is the program's full path, with no shell: its Files written 0600 in a directory of the
// run's own, an argument's or a variable's {name} replaced by a file's path, and the directory deleted when it
// ends. A dump the tool writes on its standard output goes to file, and a restore is read from file on its
// standard input; a tool that writes file itself is watched for its size. Its messages, standard error and a
// standard output that is not the dump, are sent a line at a time, after the command line, and the bytes moved as
// they move; the end is sent once it has run, whatever its exit code. events is called from one goroutine at a
// time. ctx's end stops the tool, the whole process group on Unix and the process on Windows, and is the error. In
// a Flatpak sandbox the tool runs on its host, and the run's directory is one the host sees.
func Run(ctx context.Context, inv engine.Invocation, file *os.File, events func(*dbselectv1.ToolRunEvent)) error {
	host := hostcmd.Detect()
	var mu sync.Mutex
	send := func(e *dbselectv1.ToolRunEvent) {
		mu.Lock()
		defer mu.Unlock()
		events(e)
	}
	dir, err := os.MkdirTemp(host.TempDir(), "dbselect-tool-")
	if err != nil {
		return fmt.Errorf("failed to make the run's directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	paths := make(map[string]string, len(inv.Files))
	for name, content := range inv.Files {
		if name == "" || name != filepath.Base(name) || strings.ContainsAny(name, "{}") {
			return fmt.Errorf("the run's file %q is not a plain name", name)
		}
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			return fmt.Errorf("failed to write the run's file %s: %w", name, err)
		}
		paths[name] = path
	}
	replace := func(s string) string {
		for name, path := range paths {
			s = strings.ReplaceAll(s, "{"+name+"}", path)
		}
		return s
	}
	args := make([]string, len(inv.Args))
	for i, a := range inv.Args {
		args[i] = replace(a)
	}
	env := make([]string, len(inv.Env))
	for i, e := range inv.Env {
		env[i] = replace(e)
	}

	cmd, err := host.Command(ctx, inv.Tool, args, hostcmd.Env{Drop: stripped, Set: env})
	if err != nil {
		return fmt.Errorf("failed to start %s: %w", filepath.Base(inv.Tool), err)
	}
	exited := make(chan struct{})
	group(cmd.Cmd, exited)
	cmd.WaitDelay = grace

	var moved atomic.Uint64
	var tail tailLines
	message := func(line string) {
		tail.add(line)
		send(dbselectv1.ToolRunEvent_builder{Output: &line}.Build())
	}
	stderr := &lineWriter{emit: message}
	cmd.Stderr = stderr
	var stdout *lineWriter
	switch {
	case inv.Stdout && file != nil:
		cmd.Stdout = &countingWriter{w: file, n: &moved}
	default:
		stdout = &lineWriter{emit: message}
		cmd.Stdout = stdout
	}
	if inv.Stdin && file != nil {
		cmd.Stdin = &countingReader{r: file, n: &moved}
	}
	watch := func() {}
	if !inv.Stdout && !inv.Stdin && file != nil {
		watch = func() {
			if info, err := os.Stat(file.Name()); err == nil {
				moved.Store(uint64(info.Size()))
			}
		}
	}

	command := CommandLine(inv.Tool, args)
	send(dbselectv1.ToolRunEvent_builder{Command: &command}.Build())
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("failed to start %s: %w", filepath.Base(inv.Tool), err)
	}
	ticker := time.NewTicker(tick)
	defer ticker.Stop()
	var last uint64
	done := make(chan error, 1)
	crash.Go(func() {
		var err error
		defer func() { done <- err }()
		defer crash.Reported(&err)
		err = cmd.Wait()
	})
	var waitErr error
	for running := true; running; {
		select {
		case waitErr = <-done:
			running = false
		case <-ticker.C:
			watch()
			if n := moved.Load(); n != last {
				last = n
				send(dbselectv1.ToolRunEvent_builder{Bytes: &n}.Build())
			}
		}
	}
	close(exited)
	stderr.flush()
	if stdout != nil {
		stdout.flush()
	}
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	if waitErr != nil && !errors.Is(waitErr, exec.ErrWaitDelay) {
		if _, ok := errors.AsType[*exec.ExitError](waitErr); !ok {
			return fmt.Errorf("%s did not run to its end: %w", filepath.Base(inv.Tool), waitErr)
		}
	}
	watch()
	code := cmd.ProcessState.ExitCode()
	end := dbselectv1.ToolRunEnd_builder{ExitCode: new(int32(code)), Bytes: new(moved.Load())}
	if inv.ServerFile != "" {
		end.ServerFile = &inv.ServerFile
	}
	send(dbselectv1.ToolRunEvent_builder{End: end.Build()}.Build())
	if code != 0 {
		return &ExitError{Tool: filepath.Base(inv.Tool), Code: code, Lines: tail.lines()}
	}
	return nil
}

// stripped are the prefixes of the variables a tool reads its connection from, which the host's environment never
// passes on: a stray PGSERVICE would send a restore elsewhere.
var stripped = []string{"PG", "MYSQL_", "ISC_", "KRB5"}

// CommandLine is a program and its arguments as a POSIX shell would read them back.
func CommandLine(program string, args []string) string {
	words := make([]string, 0, len(args)+1)
	for _, w := range append([]string{program}, args...) {
		words = append(words, quote(w))
	}
	return strings.Join(words, " ")
}

// plain is a character a shell reads as itself.
func plain(r rune) bool {
	return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-_./=:,@+%", r)
}

func quote(word string) string {
	if word != "" && !strings.ContainsFunc(word, func(r rune) bool { return !plain(r) }) {
		return word
	}
	return "'" + strings.ReplaceAll(word, "'", `'\''`) + "'"
}

type countingWriter struct {
	w io.Writer
	n *atomic.Uint64
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n.Add(uint64(n))
	return n, err
}

type countingReader struct {
	r io.Reader
	n *atomic.Uint64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n.Add(uint64(n))
	return n, err
}

// lineWriter sends what is written to it a line at a time, a line ending at a newline or a carriage return and cut
// at lineLimit, so a tool that prints without a newline is neither held up nor held in memory.
type lineWriter struct {
	emit func(string)

	mu      sync.Mutex
	line    bytes.Buffer
	cut     bool
	written bool
}

func (w *lineWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, b := range p {
		if b == '\n' || b == '\r' {
			w.end()
			continue
		}
		if w.line.Len() < lineLimit {
			w.line.WriteByte(b)
		} else {
			w.cut = true
		}
		w.written = true
	}
	return len(p), nil
}

// end sends the line so far, unless it is empty: a carriage return before a newline ends none.
func (w *lineWriter) end() {
	if w.written {
		line := w.line.String()
		if w.cut {
			line += "…"
		}
		w.emit(line)
	}
	w.line.Reset()
	w.cut, w.written = false, false
}

func (w *lineWriter) flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.end()
}

// tailLines keeps the last lines a tool wrote, for its exit's error.
type tailLines struct {
	mu   sync.Mutex
	kept []string
}

func (t *tailLines) add(line string) {
	if strings.TrimSpace(line) == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.kept = append(t.kept, line)
	if len(t.kept) > complaintLines {
		t.kept = t.kept[1:]
	}
}

func (t *tailLines) lines() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return slices.Clone(t.kept)
}
