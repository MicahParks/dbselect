package enginetest

import (
	"net"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
)

// RoundTrips forwards connections to the server rawURL names from a port of its own, until the test ends. It
// returns rawURL naming that port, and how many round trips its connections have made: a client sending after its
// server answered, or first.
func RoundTrips(t *testing.T, rawURL string) (string, func() int) {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	target := u.Host
	u.Host = l.Addr().String()
	var trips atomic.Int64
	var mu sync.Mutex
	var open []net.Conn
	var wg sync.WaitGroup
	t.Cleanup(func() {
		_ = l.Close()
		mu.Lock()
		for _, c := range open {
			_ = c.Close()
		}
		mu.Unlock()
		wg.Wait()
	})
	wg.Go(func() {
		for {
			client, err := l.Accept()
			if err != nil {
				return
			}
			server, err := net.Dial("tcp", target)
			if err != nil {
				_ = client.Close()
				continue
			}
			mu.Lock()
			open = append(open, client, server)
			mu.Unlock()
			var answered atomic.Bool
			answered.Store(true)
			wg.Go(func() {
				forward(server, client, func() {
					if answered.Swap(false) {
						trips.Add(1)
					}
				})
			})
			wg.Go(func() { forward(client, server, func() { answered.Store(true) }) })
		}
	})
	return u.String(), func() int { return int(trips.Load()) }
}

// forward copies src to dst, calling read before it passes on each read, and closes both when either ends.
func forward(dst, src net.Conn, read func()) {
	defer func() {
		_ = dst.Close()
		_ = src.Close()
	}()
	buf := make([]byte, 32<<10)
	for {
		n, err := src.Read(buf)
		if n > 0 {
			read()
			if _, err := dst.Write(buf[:n]); err != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}
