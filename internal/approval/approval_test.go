package approval

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

const (
	waits     = dbselectv1.ApprovalState_APPROVAL_STATE_WAITING
	running   = dbselectv1.ApprovalState_APPROVAL_STATE_RUNNING
	done      = dbselectv1.ApprovalState_APPROVAL_STATE_DONE
	failed    = dbselectv1.ApprovalState_APPROVAL_STATE_FAILED
	refused   = dbselectv1.ApprovalState_APPROVAL_STATE_REFUSED
	expired   = dbselectv1.ApprovalState_APPROVAL_STATE_EXPIRED
	withdrawn = dbselectv1.ApprovalState_APPROVAL_STATE_WITHDRAWN
	quit      = dbselectv1.ApprovalState_APPROVAL_STATE_CLOSED
	changed   = dbselectv1.ApprovalState_APPROVAL_STATE_CHANGED
)

// window watches b until it is closed, keeping what it was last shown.
type window struct {
	mu    sync.Mutex
	last  []Approval
	close func()
}

func (w *window) shown() []Approval {
	synctest.Wait()
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.last
}

func open(t *testing.T, b *Broker) *window {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	w := &window{close: cancel}
	go func() {
		_ = b.Watch(ctx, func(all []Approval) error {
			w.mu.Lock()
			defer w.mu.Unlock()
			w.last = all
			return nil
		})
	}()
	synctest.Wait()
	return w
}

// asked is one Ask under way and its answer once it has one.
type asked struct {
	// answered is closed once Ask has returned what follows.
	answered chan struct{}
	granted  Approval
	err      error
}

func (a *asked) over() bool {
	select {
	case <-a.answered:
		return true
	default:
		return false
	}
}

// failure is the error Ask answered with, nil while it waits.
func (a *asked) failure() error {
	synctest.Wait()
	if !a.over() {
		return nil
	}
	return a.err
}

func ask(ctx context.Context, b *Broker, r Request) *asked {
	a := &asked{answered: make(chan struct{})}
	go func() {
		a.granted, a.err = b.Ask(ctx, r)
		close(a.answered)
	}()
	synctest.Wait()
	return a
}

func (w *window) states() []dbselectv1.ApprovalState {
	shown := w.shown()
	states := make([]dbselectv1.ApprovalState, len(shown))
	for i, a := range shown {
		states[i] = a.State
	}
	return states
}

func (w *window) want(t *testing.T, want ...dbselectv1.ApprovalState) {
	t.Helper()
	if got := w.states(); !slices.Equal(got, want) {
		t.Errorf("the window shows %v, want %v", got, want)
	}
}

func TestAnApprovalIsForOneRequest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := New()
		w := open(t, b)
		defer w.close()
		// Two clients ask for the same text: each is a request of its own.
		first := ask(t.Context(), b, Request{Text: "DELETE FROM a"})
		second := ask(t.Context(), b, Request{Text: "DELETE FROM a"})
		w.want(t, waits, waits)
		if first.over() || second.over() {
			t.Fatal("a request did not wait")
		}
		newest, oldest := w.shown()[0], w.shown()[1]
		if err := b.Approve(oldest.ID, "DELETE FROM b"); !errors.Is(err, ErrOtherText) {
			t.Errorf("approving another text = %v, want ErrOtherText", err)
		}
		if err := b.Approve("guess", oldest.Text); !errors.Is(err, ErrNotFound) {
			t.Errorf("approving a made-up id = %v, want ErrNotFound", err)
		}
		w.want(t, waits, waits)
		if err := b.Approve(oldest.ID, oldest.Text); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if !first.over() || first.failure() != nil || first.granted.Text != "DELETE FROM a" || second.over() {
			t.Fatalf("first = %+v, second = %+v: want the first alone granted", first, second)
		}
		w.want(t, waits, running)
		if err := b.Approve(oldest.ID, oldest.Text); !errors.Is(err, ErrNotWaiting) {
			t.Errorf("approving twice = %v, want ErrNotWaiting", err)
		}
		if err := b.Stop(newest.ID); !errors.Is(err, ErrNotRunning) {
			t.Errorf("stopping one that waits = %v, want ErrNotRunning", err)
		}
		for range 2 {
			if err := b.Stop(oldest.ID); err != nil {
				t.Errorf("stopping one that runs = %v", err)
			}
		}
		select {
		case <-first.granted.Stopped:
		default:
			t.Error("the write was not told to stop")
		}
		b.Finish(first.granted.ID, []Outcome{{Statement: 1, Command: "DELETE 2", RowsAffected: 2}}, nil, false)
		if err := b.Refuse(newest.ID, "use the other table"); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		var no *RefusedError
		if !errors.As(second.failure(), &no) || no.Reason != "use the other table" {
			t.Errorf("second = %v, want the refusal and its reason", second.failure())
		}
		w.want(t, refused, done)
		if got := w.shown()[1].Outcomes; len(got) != 1 || got[0].RowsAffected != 2 {
			t.Errorf("outcomes = %+v", got)
		}
	})
}

func TestARequestExpires(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := New()
		w := open(t, b)
		defer w.close()
		a := ask(t.Context(), b, Request{Text: "DROP TABLE a"})
		time.Sleep(Expiry - time.Second)
		synctest.Wait()
		if a.over() {
			t.Fatal("the request ended before its expiry")
		}
		time.Sleep(time.Second)
		w.want(t, expired)
		if !errors.Is(a.failure(), ErrExpired) {
			t.Errorf("err = %v, want ErrExpired", a.failure())
		}
		if err := b.Approve(w.shown()[0].ID, "DROP TABLE a"); !errors.Is(err, ErrNotWaiting) {
			t.Errorf("approving late = %v, want ErrNotWaiting", err)
		}
	})
}

func TestWithNoWindow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := New()
		alone := ask(t.Context(), b, Request{Text: "x"})
		time.Sleep(Expiry)
		if err := alone.failure(); !errors.Is(err, ErrUnseen) {
			t.Fatalf("with no window to the end: %v, want ErrUnseen", err)
		}
		// One asked before a window opens, or as it reloads, waits for it.
		late := ask(t.Context(), b, Request{Text: "y"})
		w := open(t, b)
		w.close()
		synctest.Wait()
		w = open(t, b)
		defer w.close()
		w.want(t, waits, expired)
		if err := b.Approve(w.shown()[0].ID, "y"); err != nil {
			t.Fatal(err)
		}
		if err := late.failure(); err != nil || !late.over() {
			t.Errorf("err = %v, want it granted", err)
		}
	})
}

func TestQuitting(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := New()
		w := open(t, b)
		a := ask(t.Context(), b, Request{Text: "x"})
		watched := make(chan error, 1)
		go func() { watched <- b.Watch(t.Context(), func([]Approval) error { return nil }) }()
		synctest.Wait()
		b.Close()
		b.Close()
		w.want(t, quit)
		if !errors.Is(a.failure(), ErrClosed) {
			t.Errorf("err = %v, want ErrClosed", a.failure())
		}
		if late := ask(t.Context(), b, Request{Text: "y"}); !errors.Is(late.failure(), ErrClosed) {
			t.Errorf("asked after it quit: %v, want ErrClosed", late.failure())
		}
		if err := <-watched; err != nil {
			t.Errorf("Watch = %v, want it ended", err)
		}
	})
}

func TestTheClientLeaves(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := New()
		w := open(t, b)
		defer w.close()
		ctx, cancel := context.WithCancel(t.Context())
		a := ask(ctx, b, Request{Text: "x"})
		cancel()
		w.want(t, withdrawn)
		if !errors.Is(a.failure(), ErrGone) {
			t.Errorf("err = %v, want ErrGone", a.failure())
		}
		if err := b.Approve(w.shown()[0].ID, "x"); !errors.Is(err, ErrNotWaiting) {
			t.Errorf("approving after it left = %v, want ErrNotWaiting", err)
		}
	})
}

func TestApprovedAsTheClientLeaves(t *testing.T) {
	// Which of the two Ask wakes for is chance, so the approval is made on a request whose client has gone already.
	b := New()
	ctx, cancel := context.WithCancel(t.Context())
	watching, stop := context.WithCancel(t.Context())
	defer stop()
	go func() {
		_ = b.Watch(watching, func(all []Approval) error {
			if len(all) == 1 && all[0].State == waits {
				cancel()
				_ = b.Approve(all[0].ID, all[0].Text)
			}
			return nil
		})
	}()
	if _, err := b.Ask(ctx, Request{Text: "x"}); !errors.Is(err, ErrGone) {
		t.Errorf("err = %v, want ErrGone", err)
	}
}

func TestTheConnectionChanges(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := New()
		w := open(t, b)
		defer w.close()
		same := true
		a := ask(t.Context(), b, Request{Text: "x", Unchanged: func() bool { return same }})
		same = false
		if err := b.Approve(w.shown()[0].ID, "x"); !errors.Is(err, ErrChanged) {
			t.Errorf("Approve = %v, want ErrChanged", err)
		}
		w.want(t, changed)
		if !errors.Is(a.failure(), ErrChanged) {
			t.Errorf("err = %v, want ErrChanged", a.failure())
		}
	})
}

func TestLimits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := New()
		w := open(t, b)
		defer w.close()
		if a := ask(t.Context(), b, Request{Text: string(make([]byte, maxText+1))}); !errors.Is(a.failure(), ErrTooLong) {
			t.Errorf("a long text: %v, want ErrTooLong", a.failure())
		}
		ctx, cancel := context.WithCancel(t.Context())
		for range maxWaiting {
			ask(ctx, b, Request{Text: "x"})
		}
		if a := ask(t.Context(), b, Request{Text: "x"}); !errors.Is(a.failure(), ErrFull) {
			t.Errorf("one too many: %v, want ErrFull", a.failure())
		}
		cancel()
		synctest.Wait()
		for range maxDecided {
			left, leave := context.WithCancel(t.Context())
			ask(left, b, Request{Text: "x"})
			leave()
			synctest.Wait()
		}
		last := ask(t.Context(), b, Request{Text: "last"})
		if got := w.states(); len(got) != maxDecided+1 || got[0] != waits {
			t.Errorf("the record holds %d, the newest %v: want %d and one that waits", len(got), got[0], maxDecided+1)
		}
		if err := b.Approve(w.shown()[0].ID, "last"); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		b.Finish(last.granted.ID, []Outcome{{Statement: 1, Error: "the database refused it"}}, nil, false)
		if got := w.states(); len(got) != maxDecided || got[0] != failed {
			t.Errorf("the record holds %d, the newest %v: want %d and one that failed", len(got), got[0], maxDecided)
		}
	})
}
