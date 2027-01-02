package sshtunnel

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/MicahParks/dbselect/internal/hostcmd"
)

// ErrProxyCommand reports a ProxyCommand that could not be run: one that needs a shell, or one that failed.
var ErrProxyCommand = errors.New("the ssh ProxyCommand did not run")

// stderrLimit is how much of a proxy command's standard error is kept for the error a failed login reports.
const stderrLimit = 2 << 10

// tokens are the values ssh_config's % tokens stand for in a hop's ProxyCommand and IdentityFile.
type tokens struct {
	host  string
	port  uint32
	user  string
	alias string
	// command is a ProxyCommand's, whose program may be a shell.
	command bool
}

// shellRead are the characters a shell, which a ProxyCommand may name, does not read as themselves.
const shellRead = "'`\"$\\;&<>|(){}"

// plainHost and plainUser refuse the host names and the users OpenSSH refuses, which could run a command of their own
// where a shell reads them or pass for an option: a connection's may come from a link or another's settings.
func plainHost(what, host string) error {
	if strings.HasPrefix(host, "-") || strings.ContainsAny(host, shellRead) || strings.ContainsFunc(host, notPrinted) || strings.Contains(host, " ") {
		return fmt.Errorf("the %s %q holds characters a shell could run, so it is not passed to a command", what, host)
	}
	return nil
}

func plainUser(user string) error {
	if strings.HasPrefix(user, "-") || strings.ContainsAny(user, shellRead) || strings.ContainsFunc(user, notPrinted) || strings.Contains(user, " -") {
		return fmt.Errorf("the user %q holds characters a shell could run, so it is not passed to a command", user)
	}
	return nil
}

func notPrinted(r rune) bool {
	return r != ' ' && (unicode.IsSpace(r) || unicode.IsControl(r))
}

// expand replaces ssh's % tokens in value: %h the host name, %p the port, %r the remote user, %n the alias as
// given, %d the local home directory, %u the local user, and %% a percent sign.
func (tk tokens) expand(value string) (string, error) {
	var b strings.Builder
	for i := 0; i < len(value); i++ {
		c := value[i]
		if c != '%' {
			b.WriteByte(c)
			continue
		}
		i++
		if i == len(value) {
			return "", errors.New("it ends in a lone %")
		}
		switch value[i] {
		case '%':
			b.WriteByte('%')
		case 'h':
			if err := plainHost("host name", tk.host); tk.command && err != nil {
				return "", err
			}
			b.WriteString(tk.host)
		case 'p':
			b.WriteString(strconv.FormatUint(uint64(tk.port), 10))
		case 'r':
			if err := plainUser(tk.user); tk.command && err != nil {
				return "", err
			}
			b.WriteString(tk.user)
		case 'n':
			if err := plainHost("host", tk.alias); tk.command && err != nil {
				return "", err
			}
			b.WriteString(tk.alias)
		case 'd':
			home, err := os.UserHomeDir()
			if err != nil {
				return "", fmt.Errorf("%%d needs the home directory: %w", err)
			}
			b.WriteString(home)
		case 'u':
			b.WriteString(localUser())
		default:
			return "", fmt.Errorf("the token %%%c is not one dbSelect expands", value[i])
		}
	}
	return b.String(), nil
}

// SplitWords splits a command line into words as a POSIX shell would, with no shell to run it: blanks separate
// words; single quotes keep everything; double quotes keep everything but a backslash before ", \, $, or `; a
// backslash outside quotes keeps the next character; a ~ starting a word is the home directory. What only a shell
// does (a pipe, a list, a redirect, a substitution, a variable) is refused, since nothing would do it.
func SplitWords(line string) ([]string, error) {
	var words []string
	var word strings.Builder
	begun := false
	quote := byte(0)
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case quote == '\'':
			if c == '\'' {
				quote = 0
			} else {
				word.WriteByte(c)
			}
		case quote == '"':
			switch {
			case c == '"':
				quote = 0
			case c == '\\' && i+1 < len(line) && strings.IndexByte("\"\\$`", line[i+1]) >= 0:
				i++
				word.WriteByte(line[i])
			case c == '$' || c == '`':
				return nil, fmt.Errorf("%q expands %c inside double quotes, which needs a shell", line, c)
			default:
				word.WriteByte(c)
			}
		case c == ' ' || c == '\t':
			if begun {
				words = append(words, word.String())
				word.Reset()
				begun = false
			}
		case c == '\'' || c == '"':
			quote = c
			begun = true
		case c == '\\':
			if i+1 == len(line) {
				return nil, fmt.Errorf("%q ends in a lone backslash", line)
			}
			i++
			word.WriteByte(line[i])
			begun = true
		case strings.IndexByte("|;&<>()`$", c) >= 0:
			return nil, fmt.Errorf("%q holds %c, which needs a shell: write it as sh -c '…'", line, c)
		case c == '~' && !begun:
			word.WriteString(expandHome("~"))
			begun = true
		default:
			word.WriteByte(c)
			begun = true
		}
	}
	if quote != 0 {
		return nil, fmt.Errorf("%q leaves a %c quote open", line, quote)
	}
	if begun {
		words = append(words, word.String())
	}
	return words, nil
}

// proxyCommand reads a hop's ProxyCommand into the program and arguments to run: split as a shell splits words,
// a leading exec dropped, then each word's tokens expanded.
func proxyCommand(value string, t Target, alias string) ([]string, error) {
	words, err := SplitWords(value)
	if err != nil {
		return nil, fmt.Errorf("%w for %q: %w", ErrProxyCommand, alias, err)
	}
	if len(words) > 0 && words[0] == "exec" {
		words = words[1:]
	}
	if len(words) == 0 {
		return nil, fmt.Errorf("%w for %q: it names no program", ErrProxyCommand, alias)
	}
	host, port, err := net.SplitHostPort(t.Addr)
	if err != nil {
		return nil, err
	}
	n, err := strconv.ParseUint(port, 10, 16)
	if err != nil {
		return nil, err
	}
	tk := tokens{host: host, port: uint32(n), user: t.User, alias: alias, command: true}
	for i, word := range words {
		if words[i], err = tk.expand(word); err != nil {
			return nil, fmt.Errorf("%w for %q: %w", ErrProxyCommand, alias, err)
		}
	}
	return words, nil
}

// commandConn is a running proxy command as a connection: what is written goes to its standard input, and what
// it prints is read. Closing it kills the command.
type commandConn struct {
	// addr is the SSH server the command reaches, which known_hosts checks the address against.
	addr    commandAddr
	program string
	cmd     *hostcmd.Cmd
	stdin   io.WriteCloser
	stdout  io.ReadCloser
	stderr  *limitedBuffer
	once    sync.Once
}

// startCommand runs argv with the app's environment, its standard input and output the returned connection to
// addr. In a Flatpak sandbox it is the host's program, run in the host session's environment, as ssh there would
// run it.
func startCommand(argv []string, addr string) (*commandConn, error) {
	cmd, err := hostcmd.Detect().Command(context.Background(), argv[0], argv[1:], hostcmd.Env{})
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrProxyCommand, argv[0], err)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr := &limitedBuffer{limit: stderrLimit}
	cmd.Stderr = stderr
	cmd.WaitDelay = time.Second
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrProxyCommand, argv[0], err)
	}
	return &commandConn{addr: commandAddr(addr), program: argv[0], cmd: cmd, stdin: stdin, stdout: stdout, stderr: stderr}, nil
}

func (c *commandConn) Read(p []byte) (int, error)  { return c.stdout.Read(p) }
func (c *commandConn) Write(p []byte) (int, error) { return c.stdin.Write(p) }

// Close kills the command and waits for it.
func (c *commandConn) Close() error {
	c.once.Do(func() {
		_ = c.stdin.Close()
		_ = c.cmd.Process.Kill()
		_ = c.cmd.Wait()
	})
	return nil
}

// failure is why a login over the command failed: what it wrote to standard error, else err. It closes the
// command first, so standard error is whole.
func (c *commandConn) failure(err error) error {
	_ = c.Close()
	if text := strings.TrimSpace(c.stderr.String()); text != "" {
		return fmt.Errorf("%w: %s: %s", ErrProxyCommand, c.program, text)
	}
	return err
}

func (c *commandConn) LocalAddr() net.Addr  { return c.addr }
func (c *commandConn) RemoteAddr() net.Addr { return c.addr }

var errNoDeadline = errors.New("a proxy command's connection has no deadline")

func (c *commandConn) SetDeadline(time.Time) error      { return errNoDeadline }
func (c *commandConn) SetReadDeadline(time.Time) error  { return errNoDeadline }
func (c *commandConn) SetWriteDeadline(time.Time) error { return errNoDeadline }

// commandAddr is a "host:port" reached by a proxy command.
type commandAddr string

func (a commandAddr) Network() string { return "proxycommand" }
func (a commandAddr) String() string  { return string(a) }

// limitedBuffer keeps the first limit bytes written to it and drops the rest.
type limitedBuffer struct {
	mu    sync.Mutex
	limit int
	buf   []byte
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if room := b.limit - len(b.buf); room > 0 {
		b.buf = append(b.buf, p[:min(room, len(p))]...)
	}
	return len(p), nil
}

func (b *limitedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.buf)
}

// transport is the connection a target's login runs over: through the hop before it, by its proxy command, or
// over TCP.
func transport(ctx context.Context, t Target, via *login) (net.Conn, error) {
	switch {
	case via != nil:
		conn, err := via.ssh.DialContext(ctx, "tcp", t.Addr)
		if err != nil {
			return nil, fmt.Errorf("failed to reach ssh server %s through %s: %w", t.Addr, via.target.Addr, err)
		}
		return conn, nil
	case len(t.ProxyCommand) > 0:
		return startCommand(t.ProxyCommand, t.Addr)
	default:
		var dialer net.Dialer
		conn, err := dialer.DialContext(ctx, "tcp", t.Addr)
		if err != nil {
			return nil, fmt.Errorf("failed to reach ssh server %s: %w", t.Addr, err)
		}
		return conn, nil
	}
}
