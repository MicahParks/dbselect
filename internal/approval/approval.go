// Package approval holds the writes AI clients ask for until the person at dbSelect's window decides on each, and
// the session's record of them. All of it is in memory alone: nothing here is logged, saved, or sent.
package approval

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

const (
	// Expiry is how long a request waits for a decision.
	Expiry = 5 * time.Minute
	// maxWaiting is how many requests may wait at once: a client that loops cannot bury the one that matters.
	maxWaiting = 20
	// maxText is the longest text a person is asked to read.
	maxText = 64 << 10
	// maxDecided is how many decided requests the record keeps.
	maxDecided = 200
)

// The ways a request ends with nothing run.
var (
	ErrExpired = errors.New("nobody decided in time")
	ErrUnseen  = errors.New("nobody decided in time, with no window open to decide in")
	ErrClosed  = errors.New("dbSelect quit")
	ErrChanged = errors.New("the connection changed since the request was shown")
	ErrGone    = errors.New("the client stopped waiting")
	ErrFull    = errors.New("too many requests are waiting")
	ErrTooLong = fmt.Errorf("the text is longer than %d bytes", maxText)
)

// RefusedError is a request the person refused, with what they said, if anything.
type RefusedError struct {
	Reason string
}

func (e *RefusedError) Error() string { return "refused" }

// The ways a decision is not taken.
var (
	ErrNotFound = errors.New("no request has that id")
	// ErrOtherText is an approval of a text the request does not hold.
	ErrOtherText = errors.New("the text approved is not the request's")
	// ErrNotWaiting is a decision on a request already decided, expired, or withdrawn.
	ErrNotWaiting = errors.New("the request no longer waits")
	ErrNotRunning = errors.New("the request does not run")
)

// Request is a write as it is put to the person. What is approved is Text, on the session these name.
type Request struct {
	Kind       dbselectv1.ApprovalKind
	Connection string
	Engine     dbselectv1.Engine
	Host       string
	Database   string
	Username   string
	Client     string
	Text       string
	// Unchanged reports that the connection is still the one the other fields name, read as the request is approved.
	Unchanged func() bool
}

// Approval is a request and what became of it.
type Approval struct {
	Request
	ID      string
	State   dbselectv1.ApprovalState
	Asked   time.Time
	Expires time.Time
	Decided time.Time
	Reason  string
	// Outcomes are what each statement that ran did, and Failure why the rest did not where none of them says it.
	Outcomes []Outcome
	Failure  string
	// ClientLeft reports a client that stopped waiting while the approved write ran: it was told nothing of it.
	ClientLeft bool
	// Stopped is closed when the person stops an approved write that runs.
	Stopped <-chan struct{}
}

// Outcome is what one statement did. It holds no row of a result.
type Outcome struct {
	Statement    int
	Command      string
	RowsAffected uint64
	Error        string
}

// waiting is a request with the channels that close once it no longer waits, and once it is stopped.
type waiting struct {
	Approval
	settled chan struct{}
	stop    chan struct{}
}

// Broker takes the requests of AI clients to the windows that watch, and the decisions back.
type Broker struct {
	expiry time.Duration

	mu sync.Mutex
	// requests are the session's, the oldest first.
	requests []*waiting
	windows  int
	closed   bool
	// changed is closed, and made anew, at each change of requests.
	changed chan struct{}
}

func New() *Broker {
	return NewExpiring(Expiry)
}

// NewExpiring is a broker whose requests wait for expiry.
func NewExpiring(expiry time.Duration) *Broker {
	return &Broker{expiry: expiry, changed: make(chan struct{})}
}

// Expiry is how long a request waits for a decision.
func (b *Broker) Expiry() time.Duration { return b.expiry }

// Ask puts r to the person and waits for the decision, the expiry, or the end of ctx. Granted, it returns what is
// approved, to be run once and ended by Finish; else the reason nothing may run. It holds nothing but memory.
func (b *Broker) Ask(ctx context.Context, r Request) (Approval, error) {
	if len(r.Text) > maxText {
		return Approval{}, ErrTooLong
	}
	w, err := b.add(r)
	if err != nil {
		return Approval{}, err
	}
	expired := time.NewTimer(b.expiry)
	defer expired.Stop()
	select {
	case <-w.settled:
	case <-expired.C:
		b.settle(w, dbselectv1.ApprovalState_APPROVAL_STATE_EXPIRED)
	case <-ctx.Done():
		b.settle(w, dbselectv1.ApprovalState_APPROVAL_STATE_WITHDRAWN)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	switch w.State {
	case dbselectv1.ApprovalState_APPROVAL_STATE_RUNNING:
		if ctx.Err() != nil {
			// Approved as the client left: nobody is there to hear what the write did, and it may ask again.
			b.mark(w, dbselectv1.ApprovalState_APPROVAL_STATE_WITHDRAWN)
			return Approval{}, ErrGone
		}
		return w.Approval, nil
	case dbselectv1.ApprovalState_APPROVAL_STATE_REFUSED:
		return Approval{}, &RefusedError{Reason: w.Reason}
	case dbselectv1.ApprovalState_APPROVAL_STATE_EXPIRED:
		if b.windows == 0 {
			return Approval{}, ErrUnseen
		}
		return Approval{}, ErrExpired
	case dbselectv1.ApprovalState_APPROVAL_STATE_CHANGED:
		return Approval{}, ErrChanged
	case dbselectv1.ApprovalState_APPROVAL_STATE_WITHDRAWN:
		return Approval{}, ErrGone
	}
	return Approval{}, ErrClosed
}

func (b *Broker) add(r Request) (*waiting, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil, ErrClosed
	}
	pending := 0
	for _, w := range b.requests {
		if w.State == dbselectv1.ApprovalState_APPROVAL_STATE_WAITING {
			pending++
		}
	}
	if pending >= maxWaiting {
		return nil, ErrFull
	}
	now, stop := time.Now(), make(chan struct{})
	w := &waiting{
		Approval: Approval{
			Request: r,
			ID:      rand.Text(),
			State:   dbselectv1.ApprovalState_APPROVAL_STATE_WAITING,
			Asked:   now,
			Expires: now.Add(b.expiry),
			Stopped: stop,
		},
		settled: make(chan struct{}),
		stop:    stop,
	}
	b.requests = append(b.requests, w)
	b.notify()
	return w, nil
}

// settle ends w's wait as state, unless it has ended.
func (b *Broker) settle(w *waiting, state dbselectv1.ApprovalState) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.settleLocked(w, state)
}

func (b *Broker) settleLocked(w *waiting, state dbselectv1.ApprovalState) {
	if w.State != dbselectv1.ApprovalState_APPROVAL_STATE_WAITING {
		return
	}
	w.Decided = time.Now()
	b.mark(w, state)
	close(w.settled)
}

// mark moves w to state and forgets the oldest of the record past what it keeps. b.mu must be held.
func (b *Broker) mark(w *waiting, state dbselectv1.ApprovalState) {
	w.State = state
	over := -maxDecided
	for _, w := range b.requests {
		if !live(w.State) {
			over++
		}
	}
	b.requests = slices.DeleteFunc(b.requests, func(w *waiting) bool {
		if over <= 0 || live(w.State) {
			return false
		}
		over--
		return true
	})
	b.notify()
}

// live reports a request that waits or runs, which the record never forgets.
func live(state dbselectv1.ApprovalState) bool {
	return state == dbselectv1.ApprovalState_APPROVAL_STATE_WAITING || state == dbselectv1.ApprovalState_APPROVAL_STATE_RUNNING
}

// notify wakes every window. b.mu must be held.
func (b *Broker) notify() {
	close(b.changed)
	b.changed = make(chan struct{})
}

// Finish says what became of a write Ask granted: what each statement did, in err why it did not run to its end, and
// whether the client left while it ran.
func (b *Broker) Finish(id string, outcomes []Outcome, err error, clientLeft bool) {
	state := dbselectv1.ApprovalState_APPROVAL_STATE_DONE
	switch {
	case errors.Is(err, ErrChanged):
		state, err = dbselectv1.ApprovalState_APPROVAL_STATE_CHANGED, nil
	case err != nil || slices.ContainsFunc(outcomes, func(o Outcome) bool { return o.Error != "" }):
		state = dbselectv1.ApprovalState_APPROVAL_STATE_FAILED
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	w := b.find(id)
	if w == nil || w.State != dbselectv1.ApprovalState_APPROVAL_STATE_RUNNING {
		return
	}
	w.Outcomes, w.ClientLeft = outcomes, clientLeft
	if err != nil {
		w.Failure = err.Error()
	}
	b.mark(w, state)
}

// Stop asks the approved write called id to stop, if it runs.
func (b *Broker) Stop(id string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	w := b.find(id)
	switch {
	case w == nil:
		return ErrNotFound
	case w.State != dbselectv1.ApprovalState_APPROVAL_STATE_RUNNING:
		return ErrNotRunning
	}
	select {
	case <-w.stop:
	default:
		close(w.stop)
	}
	return nil
}

func (b *Broker) find(id string) *waiting {
	for _, w := range b.requests {
		if w.ID == id {
			return w
		}
	}
	return nil
}

// Approve lets the request called id run once. text is what the window showed: any other than the request's own
// approves nothing.
func (b *Broker) Approve(id, text string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	w := b.find(id)
	switch {
	case w == nil:
		return ErrNotFound
	case w.State != dbselectv1.ApprovalState_APPROVAL_STATE_WAITING || !time.Now().Before(w.Expires):
		return ErrNotWaiting
	case w.Text != text:
		return ErrOtherText
	case w.Unchanged != nil && !w.Unchanged():
		b.settleLocked(w, dbselectv1.ApprovalState_APPROVAL_STATE_CHANGED)
		return ErrChanged
	}
	b.settleLocked(w, dbselectv1.ApprovalState_APPROVAL_STATE_RUNNING)
	return nil
}

// Refuse ends the request called id with nothing run, and reason for its client to read.
func (b *Broker) Refuse(id, reason string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	w := b.find(id)
	switch {
	case w == nil:
		return ErrNotFound
	case w.State != dbselectv1.ApprovalState_APPROVAL_STATE_WAITING:
		return ErrNotWaiting
	}
	w.Reason = reason
	b.settleLocked(w, dbselectv1.ApprovalState_APPROVAL_STATE_REFUSED)
	return nil
}

// Watch is a window: it sends the session's requests, the newest first, now and after each change, until ctx ends
// or the broker closes.
func (b *Broker) Watch(ctx context.Context, send func([]Approval) error) error {
	b.mu.Lock()
	b.windows++
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		b.windows--
		b.mu.Unlock()
	}()
	for {
		b.mu.Lock()
		changed, closed := b.changed, b.closed
		all := make([]Approval, 0, len(b.requests))
		for _, w := range slices.Backward(b.requests) {
			all = append(all, w.Approval)
		}
		b.mu.Unlock()
		if err := send(all); err != nil {
			return err
		}
		if closed {
			return nil
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// Close refuses every request that waits and every later one, and ends each Watch: the app is quitting.
func (b *Broker) Close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	b.closed = true
	for _, w := range slices.Clone(b.requests) {
		b.settleLocked(w, dbselectv1.ApprovalState_APPROVAL_STATE_CLOSED)
	}
	b.notify()
}
