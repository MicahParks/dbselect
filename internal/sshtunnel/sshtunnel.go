// Package sshtunnel opens TCP connections through an SSH server, so a database that is only reachable from a
// bastion can be used as if it were local. Every database dialing through one bastion shares one login (Tunnels).
//
// A route may pass through jump hosts, each logged in through the one before it, or start with a ProxyCommand.
// Every hop signs in alike: with a key file alone, with a password alone, or with the agent's keys and then the key
// files ssh would offer. Host keys are always verified against known_hosts, at every hop, so no trust decision
// passes through this process.
package sshtunnel

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/MicahParks/dbselect/internal/crash"
)

// keepaliveInterval is how often a global keepalive request is sent, so that
// an idle tunnel is not silently dropped by a firewall or NAT device.
const keepaliveInterval = 30 * time.Second

// login is a live SSH connection that TCP connections can be opened through.
// It is safe for concurrent use, and multiplexes every connection over the
// single underlying SSH transport. It closes itself when the transport ends.
type login struct {
	target    Target
	ssh       *ssh.Client
	authClose io.Closer

	closeOnce sync.Once
	done      chan struct{}
}

// dialTarget logs in to a resolved target: through via, the login to the hop before it, when it has one.
func dialTarget(ctx context.Context, target Target, via *login) (*login, error) {
	methods, closeAuth, err := signIn(target)
	if err != nil {
		return nil, err
	}
	hostKeys, err := newHostKeys(target.KnownHostsFiles)
	if err != nil {
		_ = closeAuth.Close()
		return nil, err
	}

	conn, err := transport(ctx, target, via)
	if err != nil {
		_ = closeAuth.Close()
		return nil, err
	}
	// The SSH handshake is not context aware: the context ending closes the
	// transport, which fails the handshake.
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	sshConn, chans, reqs, err := ssh.NewClientConn(conn, target.Addr, &ssh.ClientConfig{
		User:              target.User,
		Auth:              methods,
		HostKeyCallback:   hostKeys.check,
		HostKeyAlgorithms: hostKeys.algorithms(target.Addr, conn.RemoteAddr()),
	})
	if !stop() {
		err = context.Cause(ctx)
	}
	if err != nil {
		err = fmt.Errorf("failed to establish an ssh session with %s as %s: %w", target.Addr, target.User, err)
		if command, ok := conn.(*commandConn); ok {
			err = command.failure(err)
		}
		conn.Close()
		_ = closeAuth.Close()
		return nil, err
	}

	c := &login{
		target:    target,
		ssh:       ssh.NewClient(sshConn, chans, reqs),
		authClose: closeAuth,
		done:      make(chan struct{}),
	}
	crash.Go(func() { c.keepalive(keepaliveInterval) })
	crash.Go(func() {
		_ = c.ssh.Wait()
		c.Close()
	})
	return c, nil
}

// DialContext opens a connection to addr from the SSH server. The returned
// connection supports deadlines, which SSH channels do not.
func (c *login) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	remote, err := c.ssh.DialContext(ctx, network, addr)
	if err != nil {
		return nil, fmt.Errorf("failed to open a connection to %s through ssh server %s: %w", addr, c.target.Addr, err)
	}
	// An SSH channel rejects SetDeadline, and pgx cancels in-flight queries by
	// setting a deadline on the connection it was given. Hand back a pipe,
	// which implements deadlines, and shuttle bytes across.
	local, bridge := net.Pipe()
	crash.Go(func() { bridgeConns(remote, bridge) })
	return local, nil
}

// Close tears down the login and every connection opened through it.
func (c *login) Close() {
	c.closeOnce.Do(func() {
		close(c.done)
		_ = c.ssh.Close()
		_ = c.authClose.Close()
	})
}

func (c *login) alive() bool {
	select {
	case <-c.done:
		return false
	default:
		return true
	}
}

// dropped reports whether the login's transport ended under a dial that failed with err, and closes the login if so.
// The dial can fail before what waits on the transport has closed it.
func (c *login) dropped(ctx context.Context, err error) bool {
	var refused *ssh.OpenChannelError
	switch {
	case !c.alive():
		return true
	case ctx.Err() != nil || errors.As(err, &refused):
		return false
	}
	if !c.answers() {
		c.Close()
		return true
	}
	return false
}

func (c *login) answers() bool {
	_, _, err := c.ssh.SendRequest("keepalive@openssh.com", true, nil)
	return err == nil
}

// keepalive sends a global request on an interval until the login is closed.
// A failed request means the transport is gone, so the login is closed to
// make pending and future database connections fail promptly rather than
// block until TCP gives up.
func (c *login) keepalive(interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-c.done:
			return
		case <-ticker.C:
			if !c.answers() {
				c.Close()
				return
			}
		}
	}
}

// bridgeConns copies bytes in both directions until either side ends, then
// closes both. io.Copy is sequential per direction, so a write in flight
// always completes before that direction's next read observes the close.
func bridgeConns(remote, bridge net.Conn) {
	done := make(chan struct{}, 2)
	crash.Go(func() {
		defer func() { done <- struct{}{} }()
		_, _ = io.Copy(remote, bridge)
	})
	crash.Go(func() {
		defer func() { done <- struct{}{} }()
		_, _ = io.Copy(bridge, remote)
	})
	<-done
	remote.Close()
	bridge.Close()
}
