// Package sshtest runs an in-process SSH server for tests, so tunneling can
// be exercised end to end without an external sshd or any real credentials.
package sshtest

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
	"golang.org/x/crypto/ssh/knownhosts"
)

// Server is an SSH server that accepts its own client key, any it is told to authorize, and a password it is told
// to take, forwards direct-tcpip channels, and runs commands where it is told to, paired with an agent holding its
// client key.
type Server struct {
	// Addr is the "host:port" the SSH server listens on.
	Addr string
	// HostKey is the server's public host key.
	HostKey ssh.PublicKey
	// AgentSocket is the path to an agent holding an authorized key.
	AgentSocket string

	clientKey ed25519.PrivateKey

	hostSigner ssh.Signer

	mu         sync.Mutex
	authorized map[string]bool
	password   string
	// rounds, set, takes the password by keyboard-interactive alone, asking each round's prompts in turn.
	rounds   [][]Prompt
	logins   int
	forwards int
	conns    []net.Conn
	// login is the shell a command is given to, nil for a server that opens no session.
	login    []string
	env      []string
	sessions int
	most     int
}

// Run lets a client run commands, each given to login as sshd gives one to a user's login shell, with env, no more than
// most of them at a time.
func (s *Server) Run(most int, env []string, login ...string) {
	s.mu.Lock()
	s.most, s.env, s.login = most, env, login
	s.mu.Unlock()
}

// NewServer starts an SSH server and its agent, both stopped on cleanup.
func NewServer(t *testing.T) *Server {
	t.Helper()

	hostSigner := NewSigner(t)
	clientKey, clientSigner := newKeyPair(t)
	socket := ServeAgent(t, clientKey)

	s := &Server{
		HostKey:     hostSigner.PublicKey(),
		AgentSocket: socket,
		clientKey:   clientKey,
		hostSigner:  hostSigner,
		authorized:  map[string]bool{string(clientSigner.PublicKey().Marshal()): true},
	}

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Failed to listen for ssh: %v", err)
	}
	t.Cleanup(func() { listener.Close() })
	s.Addr = listener.Addr().String()
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			// Kept before the handshake, so a Drop right after a client's login ends finds it.
			s.mu.Lock()
			s.conns = append(s.conns, conn)
			s.mu.Unlock()
			go s.serve(conn, s.config())
		}
	}()
	return s
}

// Authorize lets other's client key sign in here too, as one key signs in at every hop of a route.
func (s *Server) Authorize(other *Server) {
	signer, err := ssh.NewSignerFromKey(other.clientKey)
	if err != nil {
		panic(err)
	}
	s.mu.Lock()
	s.authorized[string(signer.PublicKey().Marshal())] = true
	s.mu.Unlock()
}

// Prompt is one question of a keyboard-interactive round, and whether the client shows what is typed.
type Prompt struct {
	Question string
	Echo     bool
}

// TakePassword lets password sign in by the password method.
func (s *Server) TakePassword(password string) {
	s.mu.Lock()
	s.password, s.rounds = password, nil
	s.mu.Unlock()
}

// TakeKeyboard lets password sign in by keyboard-interactive alone, as a server whose PAM asks for it does, asking
// each round in turn: every answer to the first round must be the password, a later round's anything.
func (s *Server) TakeKeyboard(password string, rounds ...[]Prompt) {
	s.mu.Lock()
	s.password, s.rounds = password, rounds
	s.mu.Unlock()
}

// config is the server's configuration for a connection: its client keys, and the password by the method it is
// told to take it by.
func (s *Server) config() *ssh.ServerConfig {
	s.mu.Lock()
	password, rounds := s.password, s.rounds
	s.mu.Unlock()
	cfg := &ssh.ServerConfig{
		PublicKeyCallback: func(_ ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			s.mu.Lock()
			ok := s.authorized[string(key.Marshal())]
			s.mu.Unlock()
			if !ok {
				return nil, errors.New("unauthorized key")
			}
			return new(ssh.Permissions), nil
		},
		// A login counts here, before the client is told it succeeded: counted once the server's handshake
		// returns, a test reading Logins as its own returns could miss it.
		AuthLogCallback: func(_ ssh.ConnMetadata, _ string, err error) {
			if err == nil {
				s.mu.Lock()
				s.logins++
				s.mu.Unlock()
			}
		},
	}
	switch {
	case password != "" && rounds != nil:
		cfg.KeyboardInteractiveCallback = func(_ ssh.ConnMetadata, client ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
			for i, round := range rounds {
				questions := make([]string, len(round))
				echos := make([]bool, len(round))
				for j, p := range round {
					questions[j], echos[j] = p.Question, p.Echo
				}
				answers, err := client("", "", questions, echos)
				if err != nil {
					return nil, err
				}
				if i == 0 && slices.ContainsFunc(answers, func(a string) bool { return a != password }) {
					return nil, errors.New("wrong password")
				}
			}
			return new(ssh.Permissions), nil
		}
	case password != "":
		cfg.PasswordCallback = func(_ ssh.ConnMetadata, given []byte) (*ssh.Permissions, error) {
			if string(given) != password {
				return nil, errors.New("wrong password")
			}
			return new(ssh.Permissions), nil
		}
	}
	cfg.AddHostKey(s.hostSigner)
	return cfg
}

// WriteKeyFile writes the server's client key to a temporary OpenSSH private key file, encrypted with passphrase
// unless it is empty, and returns the path.
func (s *Server) WriteKeyFile(t *testing.T, passphrase string) string {
	t.Helper()
	var block *pem.Block
	var err error
	if passphrase == "" {
		block, err = ssh.MarshalPrivateKey(s.clientKey, "")
	} else {
		block, err = ssh.MarshalPrivateKeyWithPassphrase(s.clientKey, "", []byte(passphrase))
	}
	if err != nil {
		t.Fatalf("Failed to marshal the client key: %v", err)
	}
	path := filepath.Join(t.TempDir(), "id_ed25519")
	if err := os.WriteFile(path, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatalf("Failed to write the key file: %v", err)
	}
	return path
}

// Logins is how many SSH sessions the server has accepted.
func (s *Server) Logins() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.logins
}

// Forwards is how many channels the server has forwarded to their targets.
func (s *Server) Forwards() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.forwards
}

// Use points the process's SSH client settings at the server for the test, as a customer's own would be: a home
// whose known_hosts holds its host key, and SSH_AUTH_SOCK its agent. It returns the host and the port to tunnel
// through.
func (s *Server) Use(t *testing.T) (string, uint32) {
	t.Helper()
	home := t.TempDir()
	if err := os.Mkdir(filepath.Join(home, ".ssh"), 0o700); err != nil {
		t.Fatalf("Failed to make the home's .ssh: %v", err)
	}
	writeKnownHosts(t, filepath.Join(home, ".ssh", "known_hosts"), s.Addr, s.HostKey)
	t.Setenv("HOME", home)
	t.Setenv("SSH_AUTH_SOCK", s.AgentSocket)
	host, port, err := net.SplitHostPort(s.Addr)
	if err != nil {
		t.Fatalf("Failed to split %q: %v", s.Addr, err)
	}
	n, err := strconv.ParseUint(port, 10, 16)
	if err != nil {
		t.Fatalf("Failed to read the port of %q: %v", s.Addr, err)
	}
	return host, uint32(n)
}

// Drop ends every SSH session, as a network failure would.
func (s *Server) Drop() {
	s.mu.Lock()
	conns := s.conns
	s.conns = nil
	s.mu.Unlock()
	for _, c := range conns {
		c.Close()
	}
}

// WriteKnownHosts records the server's host key for its address in a
// temporary known_hosts file and returns the path.
func (s *Server) WriteKnownHosts(t *testing.T) string {
	t.Helper()
	return WriteKnownHosts(t, s.Addr, s.HostKey)
}

// WriteKnownHosts records key for addr in a temporary known_hosts file.
func WriteKnownHosts(t *testing.T, addr string, key ssh.PublicKey) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "known_hosts")
	writeKnownHosts(t, path, addr, key)
	return path
}

// KnownHosts records every server's host key in one temporary known_hosts file, as a route through them needs.
func KnownHosts(t *testing.T, servers ...*Server) string {
	t.Helper()
	var lines strings.Builder
	for _, s := range servers {
		lines.WriteString(knownhosts.Line([]string{knownhosts.Normalize(s.Addr)}, s.HostKey) + "\n")
	}
	path := filepath.Join(t.TempDir(), "known_hosts")
	if err := os.WriteFile(path, []byte(lines.String()), 0o600); err != nil {
		t.Fatalf("Failed to write known_hosts: %v", err)
	}
	return path
}

func writeKnownHosts(t *testing.T, path, addr string, key ssh.PublicKey) {
	t.Helper()
	line := knownhosts.Line([]string{knownhosts.Normalize(addr)}, key)
	if err := os.WriteFile(path, []byte(line+"\n"), 0o600); err != nil {
		t.Fatalf("Failed to write known_hosts: %v", err)
	}
}

// ServeAgent serves an agent holding key, a private key as ssh.ParseRawPrivateKey returns one, until cleanup, and
// returns its socket's path.
func ServeAgent(t *testing.T, key any) string {
	t.Helper()
	// Unix socket paths are length limited, so avoid t.TempDir, whose name
	// embeds the test name.
	dir, err := os.MkdirTemp("", "pgc")
	if err != nil {
		t.Fatalf("Failed to create a temporary directory: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	keyring := agent.NewKeyring()
	if err := keyring.Add(agent.AddedKey{PrivateKey: key}); err != nil {
		t.Fatalf("Failed to add the test key to the agent: %v", err)
	}
	socket := filepath.Join(dir, "agent.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatalf("Failed to listen on the agent socket: %v", err)
	}
	t.Cleanup(func() { listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() { _ = agent.ServeAgent(keyring, conn) }()
		}
	}()
	return socket
}

// NewSigner generates a throwaway SSH signer.
func NewSigner(t *testing.T) ssh.Signer {
	t.Helper()
	_, signer := newKeyPair(t)
	return signer
}

// NewEchoServer starts a TCP server that echoes what it reads and returns its
// address.
func NewEchoServer(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Failed to listen for echo: %v", err)
	}
	t.Cleanup(func() { listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				_, _ = io.Copy(conn, conn)
				conn.Close()
			}()
		}
	}()
	return listener.Addr().String()
}

// newKeyPair generates an ed25519 key and its SSH signer.
func newKeyPair(t *testing.T) (ed25519.PrivateKey, ssh.Signer) {
	t.Helper()
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("Failed to generate a key: %v", err)
	}
	signer, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatalf("Failed to build a signer: %v", err)
	}
	return private, signer
}

// serve handles one SSH connection, forwarding direct-tcpip channels.
func (s *Server) serve(conn net.Conn, cfg *ssh.ServerConfig) {
	sshConn, chans, reqs, err := ssh.NewServerConn(conn, cfg)
	if err != nil {
		conn.Close()
		return
	}
	defer sshConn.Close()
	go ssh.DiscardRequests(reqs)

	for newChan := range chans {
		if newChan.ChannelType() == "session" {
			s.session(newChan)
			continue
		}
		if newChan.ChannelType() != "direct-tcpip" {
			_ = newChan.Reject(ssh.UnknownChannelType, "only direct-tcpip and session are supported")
			continue
		}
		var payload struct {
			DestAddr string
			DestPort uint32
			SrcAddr  string
			SrcPort  uint32
		}
		if err := ssh.Unmarshal(newChan.ExtraData(), &payload); err != nil {
			_ = newChan.Reject(ssh.ConnectionFailed, "bad payload")
			continue
		}
		target, err := net.Dial("tcp", net.JoinHostPort(payload.DestAddr, strconv.FormatUint(uint64(payload.DestPort), 10)))
		if err != nil {
			_ = newChan.Reject(ssh.ConnectionFailed, err.Error())
			continue
		}
		channel, chanReqs, err := newChan.Accept()
		if err != nil {
			target.Close()
			continue
		}
		s.mu.Lock()
		s.forwards++
		s.mu.Unlock()
		go ssh.DiscardRequests(chanReqs)
		go func() {
			_, _ = io.Copy(channel, target)
			channel.Close()
		}()
		go func() {
			_, _ = io.Copy(target, channel)
			target.Close()
		}()
	}
}

// session runs a channel's one command.
func (s *Server) session(newChan ssh.NewChannel) {
	s.mu.Lock()
	login, env, open := s.login, s.env, s.login != nil && s.sessions < s.most
	if open {
		s.sessions++
	}
	s.mu.Unlock()
	if !open {
		_ = newChan.Reject(ssh.Prohibited, "open failed")
		return
	}
	channel, reqs, err := newChan.Accept()
	if err != nil {
		return
	}
	go func() {
		var cmd *exec.Cmd
		ended := make(chan struct{})
		for req := range reqs {
			var payload struct{ Text string }
			_ = ssh.Unmarshal(req.Payload, &payload)
			if req.Type != "exec" || cmd != nil {
				if req.Type == "signal" && cmd != nil && payload.Text == "KILL" {
					_ = cmd.Process.Kill()
				} else if req.Type == "signal" && cmd != nil {
					_ = cmd.Process.Signal(os.Interrupt)
				}
				_ = req.Reply(req.Type == "signal", nil)
				continue
			}
			cmd = exec.Command(login[0], append(slices.Clone(login[1:]), "-c", payload.Text)...)
			cmd.Env, cmd.Stdout, cmd.Stderr = env, channel, channel.Stderr()
			in, _ := cmd.StdinPipe()
			if err := cmd.Start(); err != nil {
				_ = req.Reply(false, nil)
				break
			}
			_ = req.Reply(true, nil)
			go func() {
				_, _ = io.Copy(in, channel)
				_ = in.Close()
			}()
			go func() {
				defer close(ended)
				_ = cmd.Wait()
				status := struct{ Code uint32 }{uint32(max(cmd.ProcessState.ExitCode(), 0))}
				_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(&status))
				_ = channel.Close()
			}()
		}
		if cmd != nil && cmd.Process != nil {
			<-ended
		}
		_ = channel.Close()
		s.mu.Lock()
		s.sessions--
		s.mu.Unlock()
	}()
}
