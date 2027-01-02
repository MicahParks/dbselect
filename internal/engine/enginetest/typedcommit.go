package enginetest

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf16"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// TypedCommits is a server on which a customer types statements that commit.
type TypedCommits struct {
	Driver engine.Driver
	// URL is the server's, whose connections are not encrypted.
	URL string
	// Ways are the scripts run on a console of their own, one after another, by name. A %d is an id of the test's own, the
	// last script's last statement commits it, and %s stands in it for a comment that marks what the proxy is to see.
	Ways map[string][]string
	// Kept is a query of one row where the id %d was kept, and of none where it was not.
	Kept string
	// UTF16 is a server that is sent its text so.
	UTF16 bool
	// Told is a driver that sends a COMMIT as no text, in which engine.Commit tells it.
	Told func(script string) bool
	// Hides are the ways whose statement is stopped as the server answers it, and which cannot be told to have ended.
	Hides []string
	// Call opens a console as one call has it, in place of a tab's.
	Call bool
}

// TypedCommitHeard checks that a typed statement which commits, and is canceled as the server answers it, is done where
// the answer comes, and is said to be unknown where none does. A time limit is a canceled context.
func TypedCommitHeard(t *testing.T, c TypedCommits) {
	direct := OpenURL(t, c.Driver, c.URL)
	var ids atomic.Int64
	ids.Store(time.Now().UnixMilli() % 1_000_000 * 1000)
	// A server may take few sessions at once.
	var reads sync.Mutex
	reader := openTyped(t, direct, c.Call)
	kept := func(t *testing.T, id int64) bool {
		t.Helper()
		reads.Lock()
		defer reads.Unlock()
		run := runTyped(t, t.Context(), reader, fmt.Sprintf(c.Kept, id), nil)
		if run.failed != nil {
			t.Fatal(run.failed)
		}
		return run.rows > 0
	}
	for name, scripts := range c.Ways {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for what, held := range map[string]heldAnswer{"answered late": late, "whose connection is lost": lost, "never answered": silent} {
				for by, limit := range map[string]bool{"canceled": false, "past its time": true} {
					if limit && held == lost {
						continue
					}
					t.Run(what+", "+by, func(t *testing.T) {
						t.Parallel()
						id := ids.Add(1)
						marker := "held_" + rand.Text()
						h := &holding{sent: markedBy(marker, c.UTF16)}
						last := scripts[len(scripts)-1]
						if c.Told != nil && c.Told(last) {
							h.sent = nil
						}
						console := openTyped(t, OpenURL(t, c.Driver, h.before(t, c.URL)), c.Call)
						for _, script := range scripts[:len(scripts)-1] {
							if run := runTyped(t, t.Context(), console, filledIn(script, id, ""), nil); run.failed != nil {
								t.Fatal(run.failed)
							}
						}
						ctx, over := context.WithCancel(t.Context())
						defer over()
						var queryID string
						cancel := over
						if !limit {
							queryID = rand.Text()
							cancel = func() { console.cancel(queryID) }
						}
						if held == lost {
							cancel = func() {}
						}
						var seen atomic.Bool
						h.answered = cancel
						h.hold(held, 0, func() { seen.Store(true) })
						through := ctx
						if h.sent == nil {
							through = toldCommit{ctx, h}
						}
						run := runTyped(t, through, console, filledIn(last, id, "/* "+marker+" */"), &queryID)
						if !seen.Load() {
							t.Fatalf("no commit was seen, and the run is %+v", run)
						}
						hidden := held == late && slices.Contains(c.Hides, name)
						if run.cancelled != hidden {
							t.Errorf("the run is said to be cancelled: %t", run.cancelled)
						}
						switch unheard := run.failed != nil && strings.Contains(run.failed.Error(), engine.ErrCommitUnheard.Error()); {
						case hidden:
							if run.failed == nil || !strings.HasSuffix(run.failed.Error(), engine.KeptByThen) {
								t.Errorf("one that was stopped as it was answered: %v", run.failed)
							}
						case held == late && run.failed != nil:
							t.Errorf("one that was answered: %v", run.failed)
						case held != late && !unheard:
							t.Errorf("one without an answer: %v", run.failed)
						}
						if teller, ok := console.Console.(engine.CommitTeller); !ok || teller.RunCommits().Unheard != (held != late) {
							t.Errorf("the console tells %v, %t", teller, ok)
						}
						if !kept(t, id) {
							t.Error("what was committed is not there")
						}
					})
				}
			}
		})
	}
}

func filledIn(script string, id int64, mark string) string {
	return strings.ReplaceAll(strings.ReplaceAll(script, "%d", fmt.Sprint(id)), "%s", mark)
}

func markedBy(marker string, wide bool) func([]byte) bool {
	text := []byte(marker)
	if wide {
		text = nil
		for _, unit := range utf16.Encode([]rune(marker)) {
			text = append(text, byte(unit), byte(unit>>8))
		}
	}
	return func(sent []byte) bool { return bytes.Contains(sent, text) }
}

// typedConsole is a console and what cancels its run.
type typedConsole struct {
	engine.Console
	cancel func(queryID string) bool
}

func openTyped(t *testing.T, db engine.DB, call bool) typedConsole {
	t.Helper()
	open := db.Console
	if caller, ok := db.(engine.CallConsoler); ok && call {
		open = caller.CallConsole
	}
	console, err := open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(console.Close)
	return typedConsole{console, db.Cancel}
}

// typedRun is what a run said of itself.
type typedRun struct {
	failed    error
	rows      int
	cancelled bool
	took      time.Duration
}

func runTyped(t *testing.T, ctx context.Context, console typedConsole, sql string, queryID *string) typedRun {
	t.Helper()
	p := engine.ExecParams{SQL: sql, MaxRows: 10}
	if queryID != nil {
		p.QueryID = *queryID
	}
	var out typedRun
	start := time.Now()
	err := console.Execute(ctx, p, func(event *dbselectv1.ExecuteQueryResponse) error {
		switch {
		case event.HasFailed():
			out.failed = errors.New(event.GetFailed().GetError().GetMessage())
		case event.HasRows():
			out.rows += len(event.GetRows().GetRows())
		case event.HasFinished():
			out.cancelled = event.GetFinished().GetCancelled()
		}
		return nil
	})
	out.took = time.Since(start)
	if err != nil {
		t.Errorf("the run: %v", err)
	}
	return out
}

// TypedStop checks that one which runs for long is stopped as soon as it is canceled, whether it may commit or not, and
// that its console lives on. saying is what each script's run then says.
func TypedStop(t *testing.T, db engine.DB, saying map[string]string) {
	const soon = 8 * time.Second
	for script, saying := range saying {
		t.Run(script, func(t *testing.T) {
			t.Parallel()
			console := openTyped(t, db, false)
			queryID := rand.Text()
			time.AfterFunc(time.Second, func() { console.cancel(queryID) })
			run := runTyped(t, t.Context(), console, script, &queryID)
			if !run.cancelled || run.failed == nil || run.failed.Error() != saying || run.took > soon || console.Lost() {
				t.Errorf("after %s it says %v, lost %t: %+v", run.took, run.failed, console.Lost(), run)
			}
		})
	}
}
