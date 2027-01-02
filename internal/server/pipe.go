package server

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"sync"
	"time"
)

// callsEnd is how long the calls cut off have to end: one that runs a tool stops it and deletes its files.
const callsEnd = 5 * time.Second

// ServePipe serves h over HTTP/2 on in and out: the one connection the desktop shell holds to the binary it
// spawned, its stdin and stdout, which no other process can open. It serves until the shell closes it, which ends
// the calls under way and is told to left, or until ctx ends, which gives them grace to finish first.
func ServePipe(ctx context.Context, h http.Handler, in io.ReadCloser, out io.WriteCloser, left func(), grace func() time.Duration) error {
	conn := &pipeConn{in: in, out: out, gone: make(chan struct{})}
	protocols := new(http.Protocols)
	protocols.SetUnencryptedHTTP2(true)
	// A call holds it to read, so a lock waits for the calls under way and lets no other begin.
	var calls sync.RWMutex
	srv := &http.Server{Protocols: protocols, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.RLock()
		defer calls.RUnlock()
		h.ServeHTTP(w, r)
	})}
	listener := &pipeListener{conn: conn, closed: make(chan struct{})}
	served := make(chan error, 1)
	go func() { served <- srv.Serve(listener) }()
	select {
	case err := <-served:
		return err
	case <-conn.gone:
		left()
	case <-ctx.Done():
	}
	// Shutdown waits for the connection, which a call may outlast.
	graceCtx, cancel := context.WithTimeout(context.Background(), grace())
	defer cancel()
	_ = srv.Shutdown(graceCtx)
	_ = conn.Close()
	ended := make(chan struct{})
	go func() {
		calls.Lock()
		close(ended)
	}()
	select {
	case <-ended:
	case <-time.After(callsEnd):
	}
	return nil
}

// pipeConn is stdin and stdout as one connection. Neither takes a deadline: the connection lasts as long as the
// shell, and the shell's leaving ends it.
type pipeConn struct {
	in   io.ReadCloser
	out  io.WriteCloser
	once sync.Once
	gone chan struct{}
}

func (c *pipeConn) Read(b []byte) (int, error) {
	n, err := c.in.Read(b)
	if err != nil {
		c.once.Do(func() { close(c.gone) })
	}
	return n, err
}

func (c *pipeConn) Write(b []byte) (int, error) {
	return c.out.Write(b)
}

func (c *pipeConn) Close() error {
	c.once.Do(func() { close(c.gone) })
	return errors.Join(c.in.Close(), c.out.Close())
}

func (*pipeConn) LocalAddr() net.Addr              { return pipeAddr{} }
func (*pipeConn) RemoteAddr() net.Addr             { return pipeAddr{} }
func (*pipeConn) SetDeadline(time.Time) error      { return nil }
func (*pipeConn) SetReadDeadline(time.Time) error  { return nil }
func (*pipeConn) SetWriteDeadline(time.Time) error { return nil }

type pipeAddr struct{}

func (pipeAddr) Network() string { return "pipe" }
func (pipeAddr) String() string  { return "the desktop shell" }

// pipeListener hands out its one connection, then waits to be closed.
type pipeListener struct {
	mu     sync.Mutex
	conn   net.Conn
	once   sync.Once
	closed chan struct{}
}

func (l *pipeListener) Accept() (net.Conn, error) {
	l.mu.Lock()
	conn := l.conn
	l.conn = nil
	l.mu.Unlock()
	if conn != nil {
		return conn, nil
	}
	<-l.closed
	return nil, net.ErrClosed
}

func (l *pipeListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}

func (*pipeListener) Addr() net.Addr { return pipeAddr{} }
