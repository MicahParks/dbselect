package sqlite

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/MicahParks/dbselect/internal/crash"
)

// keeper ends the open transactions of a server's sqlite3 when the network to it dies without closing the connection,
// as a laptop's does when it sleeps. sshd learns that from TCP alone, after two hours and more by its own settings and
// the kernel's, and until then sqlite3 would hold the file's one write lock against the programs that live there.
//
// It is a command in a session of its own, for as long as a transaction is open: each beat names the processes that
// have one, and those are killed once no beat has come for beatLimit. SQLite rolls back what a killed process left.
type keeper struct {
	start starter
	limit time.Duration

	mu      sync.Mutex
	open    []*shell
	changed chan struct{}
	running bool
}

const (
	beatLimit = 45 * time.Second
	// keeperStart bounds the opening of the session, and is the pause before another try.
	keeperStart = 10 * time.Second
	// keeperCommand holds nothing a login shell reads its own way: the script, whose $! csh would, comes after it.
	keeperCommand = `exec /bin/sh -c 'read -r script; eval "$script"'`
	// keeperScript reads a beat a line: the seconds to wait for the next, and the processes.
	keeperScript = `s=; while read -r t p; do [ -z "$s" ] || kill "$s" 2>/dev/null; s=; ` +
		`[ -z "$p" ] || { (sleep "$t"; kill -9 $p) </dev/null >/dev/null 2>&1 & s=$!; }; done; ` +
		`[ -z "$s" ] || kill "$s" 2>/dev/null` + "\n"
)

func newKeeper(start starter) *keeper {
	return &keeper{start: start, limit: beatLimit, changed: make(chan struct{}, 1)}
}

// hold tells the keeper whether s has a transaction open. It waits for nothing.
func (k *keeper) hold(s *shell, open bool) {
	if k == nil || s.pid <= 0 {
		return
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	at := slices.Index(k.open, s)
	switch {
	case open == (at >= 0):
		return
	case open:
		k.open = append(k.open, s)
	default:
		k.open = slices.Delete(k.open, at, at+1)
	}
	if !k.running {
		k.running = true
		crash.Go(k.run)
		return
	}
	select {
	case k.changed <- struct{}{}:
	default:
	}
}

// run beats until no transaction is open. Where the server opens no session more, or ends this one, it tries again.
func (k *keeper) run() {
	for k.beat() && len(k.held()) > 0 {
		time.Sleep(keeperStart)
	}
}

// held are the processes to name: one that left by itself is not, since its number may be another's by now. With none,
// this run is over, and the next transaction starts another.
func (k *keeper) held() []string {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.open = slices.DeleteFunc(k.open, func(s *shell) bool {
		select {
		case <-s.p.Exited():
			return true
		default:
			return false
		}
	})
	pids := make([]string, len(k.open))
	for i, s := range k.open {
		pids[i] = strconv.Itoa(s.pid)
	}
	k.running = len(pids) > 0
	return pids
}

// beat names the processes to a session of its own, and reports whether that session ended before they did.
func (k *keeper) beat() bool {
	ctx, cancel := context.WithTimeout(context.Background(), keeperStart)
	defer cancel()
	p, err := k.start(ctx, keeperCommand)
	if err != nil {
		return true
	}
	defer p.Close()
	defer p.End()
	if _, err := io.WriteString(p, keeperScript); err != nil {
		return true
	}
	ticker := time.NewTicker(k.limit / 4)
	defer ticker.Stop()
	for {
		pids := k.held()
		if len(pids) == 0 {
			return false
		}
		if _, err := fmt.Fprintln(p, int(k.limit/time.Second), strings.Join(pids, " ")); err != nil {
			return true
		}
		select {
		case <-k.changed:
		case <-ticker.C:
		case <-p.Exited():
			return true
		}
	}
}
