package enginetest

import (
	"bytes"
	"cmp"
	"crypto/rand"
	"io"
	"net"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// lateBy is how long a statement is kept on its way to the server.
const lateBy = time.Second

// LateCancel cancels a statement before it has reached the server, which one on its way under load or from far does: the
// cancel finds nothing to stop yet, and the statement must still not run on.
type LateCancel struct {
	// URL is the server's, and Open opens it at another: a proxy's.
	URL  string
	Open func(t *testing.T, raw string) engine.DB
	// SQL runs for half a minute where nothing stops it, and holds Marker.
	SQL, Marker string
	// Keeps is in what is kept back, Marker where empty.
	Keeps string
}

// Run runs it.
func (c LateCancel) Run(t *testing.T) {
	t.Helper()
	way := Late(t, c.URL, cmp.Or(c.Keeps, c.Marker))
	db := c.Open(t, way.URL)
	console, err := db.Console(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer console.Close()
	queryID := rand.Text()
	var finished *dbselectv1.QueryDone
	done := make(chan error, 1)
	way.Keep()
	go func() {
		done <- console.Execute(t.Context(), engine.ExecParams{QueryID: queryID, SQL: c.SQL, MaxRows: 1}, func(event *dbselectv1.ExecuteQueryResponse) error {
			if event.HasFinished() {
				finished = event.GetFinished()
			}
			return nil
		})
	}()
	select {
	case <-way.Held:
	case err := <-done:
		t.Fatalf("the statement never left: %v, %v", finished, err)
	}
	arrives := time.Now().Add(lateBy)
	if !db.Cancel(queryID) {
		t.Fatal("no statement to cancel")
	}
	if time.Now().After(arrives) {
		t.Error("the cancel's answer waited for the statement to arrive")
	}
	if err := <-done; err != nil || !finished.GetCancelled() {
		t.Errorf("the run: %v, %v", finished, err)
	}
	if console.Lost() {
		t.Error("the cancel lost the console")
	}
	Gone(t, c.Open(t, c.URL), c.Marker, queryID)
}

// Gone waits out the time a statement is kept back, and then for the server to run none that holds marker, or that an
// engine which lists no text names by queryID.
func Gone(t *testing.T, db engine.DB, marker, queryID string) {
	t.Helper()
	time.Sleep(lateBy)
	// Gone for a second: one that a busy server has not begun yet is not listed.
	start := time.Now()
	for last, stop := start, start.Add(15*time.Second); time.Since(last) < time.Second; time.Sleep(50 * time.Millisecond) {
		activity, err := db.(engine.ActivityLister).Activity(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range activity.Backends {
			if (strings.Contains(a.GetQuery(), marker) || queryID != "" && a.GetApplicationName() == queryID) && a.GetState() != "cancelling" && a.GetState() != "idle" {
				last = time.Now()
				t.Logf("on the server %s after it arrived: %s %s", last.Sub(start).Round(time.Millisecond), a.GetState(), a.GetBackendType())
			}
		}
		if time.Now().After(stop) {
			t.Fatal("the cancelled statement still runs on the server")
		}
	}
}

// Way is a server through a proxy on this machine, which keeps back one message on its way there.
type Way struct {
	// URL is the server's by the proxy, and Held closes once the message is kept back.
	URL    string
	Held   <-chan struct{}
	held   chan struct{}
	marker []byte
	keep   atomic.Bool
}

// Late is the way to the server at raw, on which the first message that holds marker once Keep is called is kept back for
// lateBy, and what follows it on its connection. What a client sent before it closed its connection still arrives.
func Late(t *testing.T, raw, marker string) *Way {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	w := &Way{held: make(chan struct{}), marker: []byte(marker)}
	w.Held = w.held
	server := u.Host
	go func() {
		for {
			client, err := listener.Accept()
			if err != nil {
				return
			}
			go w.pass(client, server)
		}
	}()
	u.Host = listener.Addr().String()
	w.URL = u.String()
	return w
}

// Keep has the next message that holds the marker kept back.
func (w *Way) Keep() { w.keep.Store(true) }

func (w *Way) pass(client net.Conn, address string) {
	defer func() { _ = client.Close() }()
	server, err := net.Dial("tcp", address)
	if err != nil {
		return
	}
	defer func() { _ = server.Close() }()
	go func() {
		defer func() { _ = server.(*net.TCPConn).CloseWrite() }()
		buf := make([]byte, 64<<10)
		for {
			n, err := client.Read(buf)
			if bytes.Contains(buf[:n], w.marker) && w.keep.CompareAndSwap(true, false) {
				close(w.held)
				time.Sleep(lateBy)
			}
			if _, wrote := server.Write(buf[:n]); wrote != nil || err != nil {
				return
			}
		}
	}()
	_, _ = io.Copy(client, server)
	// A client that has gone reads no answer, and the server's statement runs on all the same.
	_, _ = io.Copy(io.Discard, server)
}
