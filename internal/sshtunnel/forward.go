package sshtunnel

import (
	"context"
	"io"
	"net"
	"sync"

	"github.com/MicahParks/dbselect/internal/crash"
)

// Forward listens on a loopback port of its own and carries each connection made to it to addr from the SSH
// server, for a program of another process to dial: a database's own tool. The forward holds a claim on the login
// of its own, so it outlives h's close, and stop ends it: the listener, then every connection through it.
func (h *Tunnel) Forward(ctx context.Context, addr string) (string, func(), error) {
	claim := h.claim()
	if claim == nil {
		return "", nil, errClosed
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		claim.Close()
		return "", nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	var mu sync.Mutex
	open := make(map[net.Conn]struct{})
	track := func(c net.Conn) bool {
		mu.Lock()
		defer mu.Unlock()
		if ctx.Err() != nil {
			return false
		}
		open[c] = struct{}{}
		return true
	}
	var wg crash.WaitGroup
	wg.Go(func() {
		for {
			client, err := l.Accept()
			if err != nil {
				return
			}
			if !track(client) {
				_ = client.Close()
				return
			}
			wg.Go(func() {
				defer func() {
					mu.Lock()
					delete(open, client)
					mu.Unlock()
					_ = client.Close()
				}()
				server, err := claim.DialContext(ctx, "tcp", addr)
				if err != nil {
					return
				}
				if !track(server) {
					_ = server.Close()
					return
				}
				defer func() {
					mu.Lock()
					delete(open, server)
					mu.Unlock()
				}()
				pipe(client, server)
			})
		}
	})
	var once sync.Once
	stop := func() {
		once.Do(func() {
			_ = l.Close()
			mu.Lock()
			cancel()
			for c := range open {
				_ = c.Close()
			}
			mu.Unlock()
			wg.Wait()
			claim.Close()
		})
	}
	return l.Addr().String(), stop, nil
}

// claim is another holder's claim on h's login, nil once h is closed.
func (h *Tunnel) claim() *Tunnel {
	if h.closed.Load() {
		return nil
	}
	h.tunnels.mu.Lock()
	defer h.tunnels.mu.Unlock()
	if h.tunnels.open[h.shared.key] != h.shared {
		return nil
	}
	h.shared.holders++
	return &Tunnel{tunnels: h.tunnels, shared: h.shared}
}

// pipe copies each way between a and b until either ends, then closes both.
func pipe(a, b net.Conn) {
	done := make(chan struct{}, 2)
	crash.Go(func() {
		defer func() { done <- struct{}{} }()
		_, _ = io.Copy(a, b)
	})
	crash.Go(func() {
		defer func() { done <- struct{}{} }()
		_, _ = io.Copy(b, a)
	})
	<-done
	_ = a.Close()
	_ = b.Close()
	<-done
}

// SplitWords splits a line into words as a POSIX shell would, with no shell to run it, as a ProxyCommand is split:
// a database tool's extra arguments.
func SplitWords(line string) ([]string, error) {
	return splitWords(line)
}
