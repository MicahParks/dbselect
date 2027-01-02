// Package hostcmd runs programs on the machine the customer uses, and finds them there: this process's own
// machine, or, inside a Flatpak sandbox, the sandbox's host through flatpak-spawn --host, so a database's tools and
// a password manager are the ones the customer installed and not the sandbox's.
package hostcmd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/MicahParks/dbselect/internal/crash"
)

const (
	spawn = "flatpak-spawn"
	// envFD is the descriptor flatpak-spawn reads the environment from: the first after the standard three.
	envFD = 3
	// supervise runs the program on the host in the background of a shell that passes a terminate on to the
	// whole process group, as the app does to a tool outside a sandbox, and turns the interrupt the session helper
	// sends the group when flatpak-spawn is killed into a kill. flatpak-spawn passes a signal to the shell alone.
	// The program reads the shell's standard input through descriptor 9, since a background job's is /dev/null.
	// A terminate ends the wait with a status of its own, so the program's is waited for again; dash says 127 where
	// the first wait already took it.
	supervise = `ended=
trap 'trap "" TERM; ended=1; kill -TERM 0' TERM
trap 'kill -KILL 0' INT
exec 9<&0
"$@" <&9 9<&- &
p=$!
exec 9<&- </dev/null
wait "$p"
s=$?
if [ -n "$ended" ]; then
	wait "$p"
	again=$?
	[ "$again" = 127 ] || s=$again
fi
exit "$s"`
)

// Host is the machine a program runs on.
type Host struct {
	// AppID is the Flatpak's application ID inside a sandbox, empty outside one.
	AppID      string
	sandboxed  bool
	runtimeDir string
	home       string
}

// Detect is the host of this process: a Flatpak sandbox's, told by FLATPAK_ID or /.flatpak-info, else this
// machine.
func Detect() Host {
	return detect(os.Getenv, os.ReadFile)
}

func detect(getenv func(string) string, readFile func(string) ([]byte, error)) Host {
	id := getenv("FLATPAK_ID")
	sandboxed := id != ""
	if info, err := readFile("/.flatpak-info"); err == nil {
		sandboxed = true
		if id == "" {
			id = infoName(info)
		}
	}
	if !sandboxed {
		return Host{}
	}
	return Host{AppID: id, sandboxed: true, runtimeDir: getenv("XDG_RUNTIME_DIR"), home: getenv("HOME")}
}

// infoName is the application's name in /.flatpak-info, a key file whose [Application] group names it.
func infoName(info []byte) string {
	group := ""
	for line := range strings.Lines(string(info)) {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "["):
			group = line
		case group == "[Application]" && strings.HasPrefix(line, "name="):
			return strings.TrimPrefix(line, "name=")
		}
	}
	return ""
}

// Sandboxed reports a Flatpak sandbox, whose programs are the host's.
func (h Host) Sandboxed() bool {
	return h.sandboxed
}

// TempDir is where a program's files are written for it, at a path the host sees too: inside a sandbox, the
// application's directory under XDG_RUNTIME_DIR, which Flatpak shares with the host.
func (h Host) TempDir() string {
	if h.sandboxed && h.AppID != "" && h.runtimeDir != "" {
		return filepath.Join(h.runtimeDir, "app", h.AppID)
	}
	return os.TempDir()
}

// Env is the environment a program runs with beyond the host's own. The zero Env is the host's own as it is:
// outside a sandbox this process's, inside one the host session's.
type Env struct {
	// Drop are the prefixes of the host's variables the program does not get.
	Drop []string
	// Set are NAME=value pairs it gets.
	Set []string
}

func (e Env) zero() bool {
	return len(e.Drop) == 0 && len(e.Set) == 0
}

// environment is base without the variables env drops or sets, then env's.
func environment(base []string, env Env) []string {
	set := make(map[string]bool, len(env.Set))
	for _, kv := range env.Set {
		name, _, _ := strings.Cut(kv, "=")
		set[name] = true
	}
	kept := slices.DeleteFunc(slices.Clone(base), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return set[name] || slices.ContainsFunc(env.Drop, func(prefix string) bool { return strings.HasPrefix(name, prefix) })
	})
	return append(kept, env.Set...)
}

// Cmd is a program to run on the host. Its streams, WaitDelay, and Cancel are exec.Cmd's; start it through Cmd,
// whose Start hands flatpak-spawn the environment.
type Cmd struct {
	*exec.Cmd
	env []byte
}

// Start starts the program. Inside a sandbox the environment goes to flatpak-spawn through a pipe, never its
// command line, which any process on the machine may read.
func (c *Cmd) Start() error {
	if c.env == nil {
		return c.Cmd.Start()
	}
	r, w, err := os.Pipe()
	if err != nil {
		return fmt.Errorf("failed to make a pipe for the environment: %w", err)
	}
	c.ExtraFiles = append([]*os.File{r}, c.ExtraFiles...)
	err = c.Cmd.Start()
	_ = r.Close()
	if err != nil {
		_ = w.Close()
		return err
	}
	crash.Go(func() {
		_, _ = w.Write(c.env)
		_ = w.Close()
	})
	return nil
}

// Run starts the program and waits for it.
func (c *Cmd) Run() error {
	if err := c.Start(); err != nil {
		return err
	}
	return c.Wait()
}

// CombinedOutput runs the program and returns what it wrote to both its streams.
func (c *Cmd) CombinedOutput() ([]byte, error) {
	var out bytes.Buffer
	c.Stdout, c.Stderr = &out, &out
	err := c.Run()
	return out.Bytes(), err
}

// Command is program run with args on the host, its environment env. A program named without a path is looked
// for on the host's PATH. Inside a sandbox it is flatpak-spawn --host under supervise, its end tied to
// flatpak-spawn's: a terminate sent to flatpak-spawn's process group reaches the program's, and a kill of
// flatpak-spawn kills the program's. A program the host has none of to run fails to start, with the error exec
// gives outside a sandbox.
func (h Host) Command(ctx context.Context, program string, args []string, env Env) (*Cmd, error) {
	if !h.sandboxed {
		cmd := exec.CommandContext(ctx, program, args...)
		if !env.zero() {
			cmd.Env = environment(os.Environ(), env)
		}
		return &Cmd{Cmd: cmd}, nil
	}
	path, startErr, err := h.program(ctx, program)
	if err != nil {
		return nil, err
	}
	c, err := h.spawn(ctx, path, args, env)
	if err != nil {
		return nil, err
	}
	c.Err = startErr
	return c, nil
}

// spawn is the file at path run on the sandbox's host with args, its environment env.
func (h Host) spawn(ctx context.Context, path string, args []string, env Env) (*Cmd, error) {
	c := &Cmd{}
	flags := []string{"--host", "--watch-bus"}
	if h.home != "" {
		flags = append(flags, "--directory="+h.home)
	}
	if !env.zero() {
		base, err := h.environ(ctx)
		if err != nil {
			return nil, err
		}
		c.env = []byte(strings.Join(environment(base, env), "\x00") + "\x00")
		flags = append(flags, "--clear-env", fmt.Sprintf("--env-fd=%d", envFD))
	}
	argv := append(append(flags, "--", "/bin/sh", "-c", supervise, "sh", path), args...)
	c.Cmd = exec.CommandContext(ctx, spawn, argv...)
	return c, nil
}

// program is the host's file program names, and the error starting it gives where it names none to run: an
// *exec.Error where a name is not on the host's PATH, an *fs.PathError where a path is not a program. err is a
// failure to look.
func (h Host) program(ctx context.Context, program string) (string, error, error) {
	if strings.Contains(program, "/") {
		found, err := h.Files(ctx, []Lookup{{Path: program}})
		if err != nil {
			return "", nil, err
		}
		switch {
		case len(found[0]) == 0:
			return program, &fs.PathError{Op: "fork/exec", Path: program, Err: fs.ErrNotExist}, nil
		case !runnable(found[0][0]):
			return program, &fs.PathError{Op: "fork/exec", Path: program, Err: fs.ErrPermission}, nil
		}
		return program, nil, nil
	}
	path, err := h.Getenv(ctx, "PATH")
	if err != nil {
		return "", nil, err
	}
	var lookups []Lookup
	for _, dir := range filepath.SplitList(path) {
		if filepath.IsAbs(dir) {
			lookups = append(lookups, Lookup{Path: filepath.Join(dir, program)})
		}
	}
	found, err := h.Files(ctx, lookups)
	if err != nil {
		return "", nil, err
	}
	for _, files := range found {
		for _, f := range files {
			if runnable(f) {
				return f.Path, nil, nil
			}
		}
	}
	return program, &exec.Error{Name: program, Err: exec.ErrNotFound}, nil
}

// runnable reports a file exec would start: a regular file with an execute bit.
func runnable(f File) bool {
	return f.Mode.IsRegular() && f.Mode&0o111 != 0
}

// Getenv is the value of the host's variable key: this process's outside a sandbox, the host session's inside one.
func (h Host) Getenv(ctx context.Context, key string) (string, error) {
	env, err := h.environ(ctx)
	if err != nil {
		return "", err
	}
	for _, kv := range slices.Backward(env) {
		if name, value, ok := strings.Cut(kv, "="); ok && name == key {
			return value, nil
		}
	}
	return "", nil
}

// hostEnviron is the host session's environment, read once: flatpak-spawn --host runs a program in it.
var hostEnviron struct {
	mu  sync.Mutex
	env []string
}

func (h Host) environ(ctx context.Context) ([]string, error) {
	if !h.sandboxed {
		return os.Environ(), nil
	}
	hostEnviron.mu.Lock()
	defer hostEnviron.mu.Unlock()
	if hostEnviron.env != nil {
		return hostEnviron.env, nil
	}
	cmd := exec.CommandContext(ctx, spawn, "--host", "--watch-bus", "--", "cat", "/proc/self/environ")
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, spawnError(err, stderr.String())
	}
	hostEnviron.env = strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
	return hostEnviron.env, nil
}

// spawnError is a failure to reach the host, worded for the customer: a Flatpak without its permission to run
// programs there is refused by the session bus.
func spawnError(err error, complaint string) error {
	if complaint = strings.TrimSpace(complaint); complaint != "" {
		err = errors.New(complaint)
	}
	return fmt.Errorf("dbSelect could not reach this computer's programs from its Flatpak sandbox (flatpak-spawn --host): %w", err)
}
