package sshtunnel

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"

	"golang.org/x/crypto/ssh"

	"github.com/MicahParks/dbselect/internal/crash"
)

// Process is a command running on a tunnel's server, in an SSH session of its own. The server gives the command to
// the user's login shell, whichever it is, so a command must hold nothing one of them would read differently, and
// never a customer's text: that goes over Stdin.
type Process struct {
	Stdin  io.WriteCloser
	Stdout io.Reader
	Stderr io.Reader

	session *ssh.Session
	claim   *Tunnel
	exited  chan struct{}
	err     error
	once    sync.Once
}

// stdin closes while a write is under way, which an SSH channel's own may not: the write closes it as it ends.
type stdin struct {
	io.WriteCloser
	mu      sync.Mutex
	closing atomic.Bool
	closed  bool
}

func (s *stdin) Write(b []byte) (int, error) {
	s.mu.Lock()
	n, err := s.WriteCloser.Write(b)
	s.mu.Unlock()
	if s.closing.Load() {
		_ = s.Close()
	}
	return n, err
}

func (s *stdin) Close() error {
	s.closing.Store(true)
	if !s.mu.TryLock() {
		return nil
	}
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	return s.WriteCloser.Close()
}

// Start runs command on the server, logging in again first when the login dropped. The process holds a claim on the
// login of its own. ctx bounds the start alone.
func (h *Tunnel) Start(ctx context.Context, command string) (*Process, error) {
	claim := h.claim()
	if claim == nil {
		return nil, errClosed
	}
	p, err := claim.start(ctx, command)
	if err != nil {
		claim.Close()
		return nil, err
	}
	return p, nil
}

func (h *Tunnel) start(ctx context.Context, command string) (*Process, error) {
	c, err := h.tunnels.live(ctx, h.shared)
	if err != nil {
		return nil, err
	}
	session, err := c.session(ctx)
	var refused *ssh.OpenChannelError
	if err != nil && !errors.As(err, &refused) && ctx.Err() == nil {
		// The login dropped, which its own watch may not have seen yet.
		c.Close()
		if c, err = h.tunnels.live(ctx, h.shared); err != nil {
			return nil, err
		}
		session, err = c.session(ctx)
	}
	if err != nil {
		return nil, fmt.Errorf("the SSH server %s opened no session to run a command in: it may allow no more on one login (sshd's MaxSessions), or none to this user: %w", h.shared.target.Addr, err)
	}
	p := &Process{session: session, claim: h, exited: make(chan struct{})}
	in, err := session.StdinPipe()
	p.Stdin = &stdin{WriteCloser: in}
	if err == nil {
		if p.Stdout, err = session.StdoutPipe(); err == nil {
			p.Stderr, err = session.StderrPipe()
		}
	}
	if err == nil {
		// The server's answer to the request is waited for with no context.
		stop := context.AfterFunc(ctx, func() { _ = session.Close() })
		if err = session.Start(command); !stop() {
			err = context.Cause(ctx)
		}
	}
	if err != nil {
		_ = session.Close()
		return nil, fmt.Errorf("the SSH server %s did not run a command: %w", h.shared.target.Addr, err)
	}
	crash.Go(func() {
		defer close(p.exited)
		defer crash.Reported(&p.err)
		p.err = session.Wait()
	})
	return p, nil
}

// session opens a session channel, or gives up when ctx ends.
func (c *login) session(ctx context.Context) (*ssh.Session, error) {
	type opened struct {
		session *ssh.Session
		err     error
	}
	done := make(chan opened, 1)
	crash.Go(func() {
		var o opened
		defer func() { done <- o }()
		defer crash.Reported(&o.err)
		o.session, o.err = c.ssh.NewSession()
	})
	select {
	case o := <-done:
		return o.session, o.err
	case <-ctx.Done():
		crash.Go(func() {
			if o := <-done; o.err == nil {
				_ = o.session.Close()
			}
		})
		return nil, context.Cause(ctx)
	}
}

// Exited is closed when the process has ended, or the login with it.
func (p *Process) Exited() <-chan struct{} {
	return p.exited
}

// Signal asks the server to signal the process, which one older than OpenSSH 7.9, or one that forces a command, does
// not do, and does not say.
func (p *Process) Signal(name string) {
	_ = p.session.Signal(ssh.Signal(name))
}

// Beside runs a command to its end on the same login, in another session.
func (p *Process) Beside(ctx context.Context, command string) error {
	other, err := p.claim.Start(ctx, command)
	if err != nil {
		return err
	}
	defer other.Close()
	select {
	case <-other.Exited():
		return other.err
	case <-ctx.Done():
		return context.Cause(ctx)
	}
}

// Close ends the session, which closes the process's streams and leaves the process itself to notice.
func (p *Process) Close() {
	p.once.Do(func() {
		_ = p.session.Close()
		p.claim.Close()
	})
}
