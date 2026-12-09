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

// ServePipe serves h over HTTP/2 on in and out: the one connection the desktop shell holds to the binary it
// spawned, its stdin and stdout, which no other process can open. It returns when the shell closes it, or when ctx
// ends and the calls under way have had grace to finish.
func ServePipe(ctx context.Context, h http.Handler, in io.ReadCloser, out io.WriteCloser, grace func() time.Duration) error {
	conn := &pipeConn{in: in, out: out, gone: make(chan struct{})}
	protocols := new(http.Protocols)
	protocols.SetUnencryptedHTTP2(true)
	srv := &http.Server{Handler: h, Protocols: protocols}
	listener := &pipeListener{conn: conn, closed: make(chan struct{})}
	served := make(chan error, 1)
	go func() { served <- srv.Serve(listener) }()
	select {
	case err := <-served:
		return err
	case <-conn.gone:
		return srv.Close()
	case <-ctx.Done():
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), grace())
	defer cancel()
	return errors.Join(srv.Shutdown(shutdownCtx), conn.Close())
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
