package sshtunnel

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/MicahParks/dbselect/internal/sshtest"
)

// TestMain lets the test binary stand in for a proxy command: run as "<binary> nc host port" it relays its
// standard input and output to host:port, as nc does, and as "<binary> fail" it fails as a command does.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "nc":
			conn, err := net.Dial("tcp", net.JoinHostPort(os.Args[2], os.Args[3]))
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			go func() {
				_, _ = io.Copy(conn, os.Stdin)
				conn.Close()
			}()
			_, _ = io.Copy(os.Stdout, conn)
			os.Exit(0)
		case "fail":
			fmt.Fprintln(os.Stderr, "the bastion refused the session")
			os.Exit(3)
		}
	}
	os.Exit(m.Run())
}

// keyed is a target that signs in with a key file alone.
func keyed(server *sshtest.Server, knownHosts string, key *Key) Target {
	tgt := target(server, knownHosts)
	tgt.AgentSocket = ""
	tgt.Key = key
	return tgt
}

func TestDialTargetWithAKeyFile(t *testing.T) {
	server := sshtest.NewServer(t)
	knownHosts := server.WriteKnownHosts(t)
	plain := server.WriteKeyFile(t, "")
	encrypted := server.WriteKeyFile(t, "correct horse")
	other := sshtest.NewServer(t).WriteKeyFile(t, "")
	tests := map[string]struct {
		key  Key
		want string
	}{
		"an unencrypted key":               {key: Key{Path: plain}},
		"an encrypted key and its phrase":  {key: Key{Path: encrypted, Passphrase: "correct horse"}},
		"an unencrypted key and a phrase":  {key: Key{Path: plain, Passphrase: "unused"}},
		"an encrypted key and no phrase":   {key: Key{Path: encrypted}, want: "no passphrase"},
		"an encrypted key, a wrong phrase": {key: Key{Path: encrypted, Passphrase: "wrong"}, want: "did not decrypt"},
		"a missing file":                   {key: Key{Path: plain + ".missing"}, want: "no such file"},
		"a key the server refuses":         {key: Key{Path: other}, want: "unable to authenticate"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			c, err := dialTarget(t.Context(), keyed(server, knownHosts, &tc.key), nil)
			if tc.want == "" {
				if err != nil {
					t.Fatalf("Failed to sign in with the key file: %v", err)
				}
				c.Close()
				return
			}
			if err == nil {
				c.Close()
				t.Fatal("Signed in with a key file that should fail.")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Error = %q, want it to say %q.", err, tc.want)
			}
		})
	}
}

func TestDialTargetDoesNotAskTheAgentWithAKeyFile(t *testing.T) {
	server := sshtest.NewServer(t)
	tgt := keyed(server, server.WriteKnownHosts(t), &Key{Path: sshtest.NewServer(t).WriteKeyFile(t, "")})
	// The agent holds the key the server takes; the key file does not.
	tgt.AgentSocket = server.AgentSocket
	if c, err := dialTarget(t.Context(), tgt, nil); err == nil {
		c.Close()
		t.Fatal("Signed in with the agent's key though a key file was named.")
	}
}

// passworded is a target that signs in with a password alone.
func passworded(server *sshtest.Server, knownHosts, password string) Target {
	tgt := target(server, knownHosts)
	tgt.AgentSocket = ""
	tgt.Password = &Password{Secret: password}
	return tgt
}

func TestDialTargetWithAPassword(t *testing.T) {
	hidden := []sshtest.Prompt{{Question: "Password: "}}
	tests := map[string]struct {
		take   func(s *sshtest.Server)
		given  string
		want   string
		prompt bool
	}{
		"the password method": {take: func(s *sshtest.Server) { s.TakePassword("hunter2") }, given: "hunter2"},
		"keyboard-interactive alone": {
			take:  func(s *sshtest.Server) { s.TakeKeyboard("hunter2", hidden) },
			given: "hunter2",
		},
		"keyboard-interactive, a round of no prompts first": {
			take:  func(s *sshtest.Server) { s.TakeKeyboard("hunter2", nil, hidden) },
			given: "hunter2",
		},
		"a wrong password": {
			take:  func(s *sshtest.Server) { s.TakePassword("hunter2") },
			given: "wrong",
			want:  "unable to authenticate",
		},
		"a wrong password by keyboard-interactive": {
			take:  func(s *sshtest.Server) { s.TakeKeyboard("hunter2", hidden) },
			given: "wrong",
			want:  "unable to authenticate",
		},
		"a one-time code after the password": {
			take: func(s *sshtest.Server) {
				s.TakeKeyboard("hunter2", hidden, []sshtest.Prompt{{Question: "Verification code: "}})
			},
			given:  "hunter2",
			want:   `asked "Verification code: "`,
			prompt: true,
		},
		"a prompt that shows its typing": {
			take: func(s *sshtest.Server) {
				s.TakeKeyboard("hunter2", []sshtest.Prompt{{Question: "Username: ", Echo: true}})
			},
			given:  "hunter2",
			want:   `asked "Username: "`,
			prompt: true,
		},
		"a server that takes no password": {take: func(*sshtest.Server) {}, given: "hunter2", want: "unable to authenticate"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			server := sshtest.NewServer(t)
			tc.take(server)
			c, err := dialTarget(t.Context(), passworded(server, server.WriteKnownHosts(t), tc.given), nil)
			if tc.want == "" {
				if err != nil {
					t.Fatalf("Failed to sign in with the password: %v", err)
				}
				c.Close()
				return
			}
			if err == nil {
				c.Close()
				t.Fatal("Signed in with a password that should fail.")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Error = %q, want it to say %q.", err, tc.want)
			}
			if errors.Is(err, ErrPrompt) != tc.prompt {
				t.Errorf("errors.Is(err, ErrPrompt) = %t, want %t: %v", !tc.prompt, tc.prompt, err)
			}
		})
	}
}

func TestDialTargetDoesNotAskTheAgentWithAPassword(t *testing.T) {
	server := sshtest.NewServer(t)
	server.TakePassword("hunter2")
	tgt := passworded(server, server.WriteKnownHosts(t), "wrong")
	// The agent holds the key the server takes; the password is wrong.
	tgt.AgentSocket = server.AgentSocket
	if c, err := dialTarget(t.Context(), tgt, nil); err == nil {
		c.Close()
		t.Fatal("Signed in with the agent's key though a password was given.")
	}
}

func TestDialTargetWithIdentityFiles(t *testing.T) {
	server := sshtest.NewServer(t)
	knownHosts := server.WriteKnownHosts(t)
	plain := server.WriteKeyFile(t, "")
	encrypted := server.WriteKeyFile(t, "phrase")
	tests := map[string]struct {
		agent string
		files []string
		want  string
	}{
		"an unencrypted file, no agent":       {files: []string{encrypted, plain}},
		"the agent, then files":               {agent: server.AgentSocket, files: []string{encrypted}},
		"a missing file is passed over":       {files: []string{plain + ".missing", plain}},
		"only an encrypted file":              {files: []string{encrypted}, want: encrypted + " needs a passphrase"},
		"an unreachable agent and no file":    {agent: "/nonexistent/agent.sock", want: "did not answer"},
		"nothing at all":                      {want: "no ssh key"},
		"an unreachable agent and a good one": {agent: "/nonexistent/agent.sock", files: []string{plain}},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			tgt := target(server, knownHosts)
			tgt.AgentSocket = tc.agent
			tgt.IdentityFiles = tc.files
			c, err := dialTarget(t.Context(), tgt, nil)
			if tc.want == "" {
				if err != nil {
					t.Fatalf("Failed to sign in: %v", err)
				}
				c.Close()
				return
			}
			if err == nil {
				c.Close()
				t.Fatal("Signed in where no key should.")
			}
			if !errors.Is(err, ErrNoKey) {
				t.Errorf("Error = %v, want ErrNoKey.", err)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Error = %q, want it to say %q.", err, tc.want)
			}
		})
	}
}

func TestDialTargetByProxyCommand(t *testing.T) {
	server := sshtest.NewServer(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("Failed to find the test binary: %v", err)
	}
	config := writeSSHConfig(t, fmt.Sprintf("Host bastion\n\tHostName %s\n\tProxyCommand \"%s\" nc %%h %%p\n",
		strings.Split(server.Addr, ":")[0], exe))
	_, port, _ := net.SplitHostPort(server.Addr)
	p, err := strconv.ParseUint(port, 10, 16)
	if err != nil {
		t.Fatalf("Failed to read the server's port: %v", err)
	}
	route, err := resolveWith(Params{Host: "bastion", Port: uint32(p), User: "tester"}, config)
	if err != nil {
		t.Fatalf("Failed to resolve: %v", err)
	}
	tgt := route[0]
	tgt.AgentSocket = server.AgentSocket
	tgt.KnownHostsFiles = []string{server.WriteKnownHosts(t)}

	c, err := dialTarget(t.Context(), tgt, nil)
	if err != nil {
		t.Fatalf("Failed to sign in through the proxy command: %v", err)
	}
	conn, err := c.DialContext(t.Context(), "tcp", sshtest.NewEchoServer(t))
	if err != nil {
		t.Fatalf("Failed to dial through the proxy command's login: %v", err)
	}
	conn.Close()
	c.Close()
	if err := c.ssh.Wait(); err == nil {
		t.Error("The login's transport ended cleanly, want it killed with the login.")
	}
}

func TestDialTargetReportsAFailedProxyCommand(t *testing.T) {
	server := sshtest.NewServer(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("Failed to find the test binary: %v", err)
	}
	tgt := target(server, server.WriteKnownHosts(t))
	tgt.ProxyCommand = []string{exe, "fail"}
	_, err = dialTarget(t.Context(), tgt, nil)
	if !errors.Is(err, ErrProxyCommand) {
		t.Fatalf("Error = %v, want ErrProxyCommand.", err)
	}
	if !strings.Contains(err.Error(), "the bastion refused the session") {
		t.Errorf("Error = %q, want the command's standard error.", err)
	}
}

func TestDialTargetReportsAProxyCommandNotFound(t *testing.T) {
	server := sshtest.NewServer(t)
	tgt := target(server, server.WriteKnownHosts(t))
	tgt.ProxyCommand = []string{"dbselect-no-such-proxy-command"}
	if _, err := dialTarget(t.Context(), tgt, nil); !errors.Is(err, ErrProxyCommand) {
		t.Fatalf("Error = %v, want ErrProxyCommand.", err)
	}
}

// chain is a bastion and a server only the bastion is used to reach, both taking one key, with a known_hosts
// file holding both.
func chain(t *testing.T) (bastion, inner *sshtest.Server, route []Target) {
	t.Helper()
	bastion = sshtest.NewServer(t)
	inner = sshtest.NewServer(t)
	inner.Authorize(bastion)
	knownHosts := sshtest.KnownHosts(t, bastion, inner)
	first := target(bastion, knownHosts)
	second := target(inner, knownHosts)
	second.AgentSocket = bastion.AgentSocket
	return bastion, inner, []Target{first, second}
}

func TestTunnelsLogInThroughEachHop(t *testing.T) {
	bastion, inner, route := chain(t)
	echoAddr := sshtest.NewEchoServer(t)
	tunnels := newTunnels()

	h, err := tunnels.acquire(t.Context(), route)
	if err != nil {
		t.Fatalf("Failed to acquire the route: %v", err)
	}
	if err := echo(t, h, echoAddr); err != nil {
		t.Fatalf("Failed to dial through the route: %v", err)
	}
	if bastion.Logins() != 1 || inner.Logins() != 1 {
		t.Errorf("Logins = %d and %d, want one at each hop.", bastion.Logins(), inner.Logins())
	}
	if bastion.Forwards() != 1 {
		t.Errorf("The bastion forwarded %d channels, want 1: the login to the server behind it.", bastion.Forwards())
	}
	if inner.Forwards() != 1 {
		t.Errorf("The inner server forwarded %d channels, want 1: the database's.", inner.Forwards())
	}

	h.Close()
	if n := len(tunnels.open); n != 0 {
		t.Errorf("The registry holds %d logins after the route closed, want 0.", n)
	}
}

func TestTunnelsSignInEachHopWithOnePassword(t *testing.T) {
	bastion, inner := sshtest.NewServer(t), sshtest.NewServer(t)
	bastion.TakePassword("hunter2")
	inner.TakeKeyboard("hunter2", []sshtest.Prompt{{Question: "Password: "}})
	knownHosts := sshtest.KnownHosts(t, bastion, inner)
	route := []Target{passworded(bastion, knownHosts, "hunter2"), passworded(inner, knownHosts, "hunter2")}
	tunnels := newTunnels()

	h, err := tunnels.acquire(t.Context(), route)
	if err != nil {
		t.Fatalf("Failed to acquire the route: %v", err)
	}
	defer h.Close()
	if err := echo(t, h, sshtest.NewEchoServer(t)); err != nil {
		t.Fatalf("Failed to dial through the route: %v", err)
	}
	if bastion.Logins() != 1 || inner.Logins() != 1 {
		t.Errorf("Logins = %d and %d, want one at each hop.", bastion.Logins(), inner.Logins())
	}
}

func TestTunnelsShareOneLoginPerBastion(t *testing.T) {
	bastion, inner, route := chain(t)
	echoAddr := sshtest.NewEchoServer(t)
	tunnels := newTunnels()

	throughBastion := acquire(t, tunnels, route[0])
	viaRoute, err := tunnels.acquire(t.Context(), route)
	if err != nil {
		t.Fatalf("Failed to acquire the route: %v", err)
	}
	again, err := tunnels.acquire(t.Context(), route)
	if err != nil {
		t.Fatalf("Failed to acquire the route again: %v", err)
	}
	for _, h := range []*Tunnel{throughBastion, viaRoute, again} {
		if err := echo(t, h, echoAddr); err != nil {
			t.Fatalf("Failed to dial: %v", err)
		}
	}
	if bastion.Logins() != 1 || inner.Logins() != 1 {
		t.Errorf("Logins = %d and %d, want one login per bastion.", bastion.Logins(), inner.Logins())
	}

	viaRoute.Close()
	again.Close()
	if n := len(tunnels.open); n != 1 {
		t.Errorf("The registry holds %d logins, want the bastion's alone.", n)
	}
	if err := echo(t, throughBastion, echoAddr); err != nil {
		t.Fatalf("The bastion's own holder failed after the route closed: %v", err)
	}
}

func TestTunnelsLogInAgainAfterTheFirstHopDrops(t *testing.T) {
	bastion, inner, route := chain(t)
	echoAddr := sshtest.NewEchoServer(t)
	tunnels := newTunnels()
	h := acquire(t, tunnels, route[0])
	h.Close()
	h, err := tunnels.acquire(t.Context(), route)
	if err != nil {
		t.Fatalf("Failed to acquire the route: %v", err)
	}
	t.Cleanup(h.Close)
	dropped := h.shared.login

	bastion.Drop()
	deadline := time.Now().Add(5 * time.Second)
	for dropped.alive() {
		if time.Now().After(deadline) {
			t.Fatal("The inner login did not notice the bastion's transport ended.")
		}
		time.Sleep(10 * time.Millisecond)
	}

	if err := echo(t, h, echoAddr); err != nil {
		t.Fatalf("Failed to dial after the bastion dropped: %v", err)
	}
	if bastion.Logins() != 3 || inner.Logins() != 2 {
		t.Errorf("Logins = %d and %d, want 3 and 2: each hop logged in again after the drop.", bastion.Logins(), inner.Logins())
	}
}

// A dial right after a drop finds both logins still open, neither having heard of it yet.
func TestTunnelsLogInAgainAsTheFirstHopDrops(t *testing.T) {
	bastion, _, route := chain(t)
	echoAddr := sshtest.NewEchoServer(t)
	h, err := newTunnels().acquire(t.Context(), route)
	if err != nil {
		t.Fatalf("Failed to acquire the route: %v", err)
	}
	t.Cleanup(h.Close)
	for range 20 {
		bastion.Drop()
		if err := echo(t, h, echoAddr); err != nil {
			t.Fatalf("Failed to dial as the bastion dropped: %v", err)
		}
	}
}

func TestTunnelsRefuseAnUnknownInnerHostKey(t *testing.T) {
	bastion, inner, route := chain(t)
	route[1].KnownHostsFiles = []string{bastion.WriteKnownHosts(t)}
	tunnels := newTunnels()
	_, err := tunnels.acquire(t.Context(), route)
	var hostKeyErr *HostKeyError
	if !errors.As(err, &hostKeyErr) {
		t.Fatalf("Error = %v, want a HostKeyError.", err)
	}
	if hostKeyErr.Host != inner.Addr {
		t.Errorf("Host = %q, want the inner server's %q.", hostKeyErr.Host, inner.Addr)
	}
	if n := len(tunnels.open); n != 0 {
		t.Errorf("The registry holds %d logins after a failed route, want 0.", n)
	}
}
