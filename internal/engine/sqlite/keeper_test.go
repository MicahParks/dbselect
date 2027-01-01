package sqlite

import (
	"bytes"
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MicahParks/dbselect/internal/engine"
)

// deadNet is a session of a network that dies without a word: what is written is taken, and neither it nor the end of
// the session arrives.
type deadNet struct {
	process
	dead  atomic.Bool
	beats atomic.Int32
}

func (n *deadNet) Write(b []byte) (int, error) {
	if n.dead.Load() {
		return len(b), nil
	}
	n.beats.Add(int32(bytes.Count(b, []byte("\n"))))
	return n.process.Write(b)
}

func (n *deadNet) End() {
	if !n.dead.Load() {
		n.process.End()
	}
}

func (n *deadNet) Close() {
	if !n.dead.Load() {
		n.process.Close()
	}
}

// A transaction stays while the app is there, however long, and ends soon after the network to it died.
func TestShellKeeper(t *testing.T) {
	shell := shellHere(t)
	near, file := made(t, []string{"CREATE TABLE t (v)"})
	start, sessions := startHere(t, shell, "/bin/sh"), make(chan *deadNet, 1)
	db, err := openFar(t.Context(), engine.Params{File: file}, file, func(ctx context.Context, command string) (process, error) {
		p, err := start(ctx, command)
		if err != nil || command != keeperCommand {
			return p, err
		}
		net := &deadNet{process: p}
		sessions <- net
		return net, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.db.Driver().(farConnector).keeper.limit = 3 * time.Second

	tx, err := db.db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec("INSERT INTO t VALUES ('ours')"); err != nil {
		t.Fatal(err)
	}
	var net *deadNet
	select {
	case net = <-sessions:
	case <-time.After(10 * time.Second):
		t.Fatal("nothing on the server watches the transaction")
	}
	defer net.process.Close()
	// The script, and beats for longer than the limit.
	for deadline := time.Now().Add(30 * time.Second); net.beats.Load() < 7; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%d beats", net.beats.Load())
		}
	}
	if _, err := tx.Exec("INSERT INTO t VALUES ('ours too')"); err != nil {
		t.Fatalf("the transaction ended while the app was there: %v", err)
	}

	net.dead.Store(true)
	for deadline := time.Now().Add(20 * time.Second); ; {
		_, err := near.db.ExecContext(t.Context(), "INSERT INTO t VALUES ('theirs')")
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the file is still held: %v", err)
		}
	}
	if err := tx.Commit(); err == nil || !strings.Contains(err.Error(), "lost") {
		t.Errorf("the commit of a transaction that was ended: %v", err)
	}
	if n, err := near.Count(t.Context(), Schema, "t", nil, ""); err != nil || n != 1 {
		t.Errorf("%d rows, of the other program's one: %v", n, err)
	}
}
