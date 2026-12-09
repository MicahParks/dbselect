package secret

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/MicahParks/dbselect/internal/hostcmd"
)

// The texts of these errors end a sentence the customer reads: "… from its command: <text>".
var (
	// ErrCommandTime is a command still running when its context ended, as one whose password manager waits on a
	// prompt is. Killing the command takes 1Password's prompt down with it, so the answer is the next connect's.
	ErrCommandTime = errors.New("it had not finished when the connect timeout ended. If a password manager asked you to unlock or approve, connect again and answer sooner, or raise the connect timeout")
	// ErrCommandSilent is a command that ended well and printed no first line.
	ErrCommandSilent = errors.New("it printed nothing on the first line of its standard output")
)

const (
	// commandOutput and commandComplaint cap what is kept of a command's two streams: a secret is one line, and
	// a complaint is read by a person.
	commandOutput    = 64 << 10
	commandComplaint = 2 << 10
	// commandWait is how long a command that has ended may hold its streams open, as one that started a daemon
	// does.
	commandWait = time.Second
)

// Command is the secret a command prints: the first line of its standard output. argv is the program and its
// arguments, run as they are: no shell reads them, standard input is empty, and the environment is the app's. In a
// Flatpak sandbox the command is the host's, run in the host session's environment, where a password manager finds
// its own settings. The command is killed when ctx ends. A failure's text is what the command wrote to standard
// error.
func Command(ctx context.Context, argv []string) (string, error) {
	if len(argv) == 0 || argv[0] == "" {
		return "", errors.New("it names no program")
	}
	cmd, err := hostcmd.Detect().Command(ctx, argv[0], argv[1:], hostcmd.Env{})
	if err != nil {
		return "", commandError(ctx, argv[0], err, "")
	}
	stdout, stderr := &capped{left: commandOutput}, &capped{left: commandComplaint}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	cmd.WaitDelay = commandWait
	err = cmd.Run()
	if errors.Is(err, exec.ErrWaitDelay) && cmd.ProcessState.Success() {
		err = nil
	}
	if err != nil {
		return "", commandError(ctx, argv[0], err, stderr.String())
	}
	line, _, _ := strings.Cut(stdout.String(), "\n")
	line = strings.TrimSuffix(line, "\r")
	if line == "" {
		return "", ErrCommandSilent
	}
	return line, nil
}

func commandError(ctx context.Context, program string, err error, complaint string) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return ErrCommandTime
	}
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	if errors.Is(err, exec.ErrNotFound) {
		return fmt.Errorf("the program %q was not found on the PATH dbSelect was started with: name it by its full path", program)
	}
	exit, ran := errors.AsType[*exec.ExitError](err)
	if !ran {
		return fmt.Errorf("the program %q could not be started: %w", program, err)
	}
	if complaint = strings.TrimSpace(complaint); complaint != "" {
		return errors.New(complaint)
	}
	return fmt.Errorf("it ended with %s and wrote nothing to standard error", exit.ProcessState)
}

// capped keeps the first bytes written to it and lets the rest go, so a command that prints without end is
// neither held up nor held in memory.
type capped struct {
	buf  bytes.Buffer
	left int
}

func (c *capped) Write(p []byte) (int, error) {
	keep := min(len(p), c.left)
	c.buf.Write(p[:keep])
	c.left -= keep
	return len(p), nil
}

func (c *capped) String() string {
	return c.buf.String()
}
