package session

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/engine"
)

var (
	ErrConsoleBusy = errors.New("this query tab is already running a request")
	// ErrTransactionEnded is a tab's transaction the server ended. The tab's next request is refused with it once,
	// so a COMMIT is never taken for one with what was rolled back.
	ErrTransactionEnded = errors.New("this tab's transaction was rolled back")
	// errEndedInPart is one whose run held a statement that commits, before or as the connection was lost.
	errEndedInPart = endedError("this tab's transaction ended when the connection to the database was lost: what the run had committed by then is kept, and the rest was rolled back. Run again to go on without it")
)

// endedError is an ErrTransactionEnded in words of its own.
type endedError string

func (e endedError) Error() string        { return string(e) }
func (e endedError) Is(target error) bool { return target == ErrTransactionEnded }

// openConsole is a query tab's console, from its first run until the tab closes. Its connection is opened on the
// first request that needs one, and dropped when the server ends it.
type openConsole struct {
	// mu lets one request at a time use the console.
	mu       sync.Mutex
	console  engine.Console
	lastUsed time.Time
	// ended is why the server rolled back the console's transaction, told on its next request.
	ended  error
	cancel context.CancelFunc
	// closed is a console its tab closed while a request used it: the request closes it.
	closed bool

	// tx is the console's transaction after its last request, for a listing that does not wait on a running one.
	tx atomic.Int32
	// database is an engine.Placed console's after its last request.
	database atomic.Pointer[string]
}

// Console is one console's id and its transaction.
type Console struct {
	ID          string
	Transaction dbselectv1.TransactionState
}

// UseConsole runs use on the tab's console, opening its connection if it has none. With open false a console
// with no connection is left without one and use is not called.
func (c *Conn) UseConsole(ctx context.Context, id string, open bool, use func(ctx context.Context, console engine.Console) error) error {
	o, err := c.console(id, open)
	if o == nil {
		return err
	}
	if !o.mu.TryLock() {
		return ErrConsoleBusy
	}
	defer c.release(o)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	c.mu.Lock()
	closed := o.closed
	o.cancel = cancel
	c.mu.Unlock()
	if closed {
		return ErrConsoleBusy
	}
	if o.ended != nil {
		err := o.ended
		o.ended = nil
		return err
	}
	if o.console == nil {
		if !open {
			return nil
		}
		console, err := c.DB.Console(ctx)
		if err != nil {
			return err
		}
		o.console = console
	}

	before := engine.TransactionOf(o.console)
	err = use(ctx, o.console)
	o.lastUsed = time.Now()
	if o.console.Lost() {
		if before != dbselectv1.TransactionState_TRANSACTION_STATE_NONE && !errors.Is(err, engine.ErrCommitUnheard) {
			o.ended = lostWith(o.console)
		}
		o.console.Close()
		o.console = nil
	}
	o.tx.Store(int32(txOf(o.console)))
	if placed, ok := o.console.(engine.Placed); ok {
		database := placed.CurrentDatabase()
		o.database.Store(&database)
	} else {
		o.database.Store(nil)
	}
	return err
}

// release ends the use of o by what holds its lock, and closes one whose tab has closed.
func (c *Conn) release(o *openConsole) {
	c.mu.Lock()
	o.cancel = nil
	closed := o.closed
	if !closed {
		// Under the connection's lock: a tab that closes now finds its console free, and closes it itself.
		o.mu.Unlock()
	}
	c.mu.Unlock()
	if !closed {
		return
	}
	if o.console != nil {
		o.console.Close()
		o.console = nil
	}
	o.mu.Unlock()
}

// lostWith is why the tab's transaction ended with console's connection, nil where the run has said that whether it was
// committed is not known.
func lostWith(console engine.Console) error {
	teller, ok := console.(engine.CommitTeller)
	if !ok {
		return fmt.Errorf("%w when the connection to the database was lost, unless a COMMIT was under way: run again to go on without it", ErrTransactionEnded)
	}
	switch run := teller.RunCommits(); {
	case run.Unheard:
		return nil
	case run.Some:
		return errEndedInPart
	}
	return fmt.Errorf("%w when the connection to the database was lost: run again to go on without it", ErrTransactionEnded)
}

func txOf(console engine.Console) dbselectv1.TransactionState {
	if console == nil {
		return dbselectv1.TransactionState_TRANSACTION_STATE_NONE
	}
	return engine.TransactionOf(console)
}

// console is the tab's console, made when create is set, and nil where there is none.
func (c *Conn) console(id string, create bool) (*openConsole, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	o, ok := c.consoles[id]
	if !ok && create {
		if c.closed {
			return nil, ErrClosed
		}
		if c.consoles == nil {
			c.consoles = make(map[string]*openConsole)
		}
		o = &openConsole{lastUsed: time.Now()}
		o.tx.Store(int32(dbselectv1.TransactionState_TRANSACTION_STATE_NONE))
		c.consoles[id] = o
	}
	return o, nil
}

// Consoles lists the open consoles, by id.
func (c *Conn) Consoles() []Console {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]Console, 0, len(c.consoles))
	for _, id := range slices.Sorted(maps.Keys(c.consoles)) {
		out = append(out, Console{ID: id, Transaction: dbselectv1.TransactionState(c.consoles[id].tx.Load())})
	}
	return out
}

// ConsoleDatabase is the database a statement of the tab's console runs in, empty for the connection's own: that of
// the console's last request, without waiting on a running one.
func (c *Conn) ConsoleDatabase(id string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if o := c.consoles[id]; o != nil {
		if database := o.database.Load(); database != nil {
			return *database
		}
	}
	return ""
}

// CloseConsole closes the tab's console, which rolls back what is open. A request using it is stopped, and
// closes it when it returns.
func (c *Conn) CloseConsole(id string) {
	c.mu.Lock()
	o, ok := c.consoles[id]
	delete(c.consoles, id)
	if ok {
		o.closed = true
		if o.cancel != nil {
			o.cancel()
		}
	}
	c.mu.Unlock()
	if ok && o.mu.TryLock() {
		c.release(o)
	}
}

func (c *Conn) closeConsoles() {
	c.mu.Lock()
	ids := slices.Collect(maps.Keys(c.consoles))
	c.mu.Unlock()
	for _, id := range ids {
		c.CloseConsole(id)
	}
}

// sweepConsoles rolls back each transaction that has had no request for idle, and closes its connection. One
// in use is left for the next sweep.
func (c *Conn) sweepConsoles(now time.Time, idle time.Duration) {
	c.mu.Lock()
	consoles := slices.Collect(maps.Values(c.consoles))
	c.mu.Unlock()
	for _, o := range consoles {
		if !o.mu.TryLock() {
			continue
		}
		if o.console != nil && engine.TransactionOf(o.console) != dbselectv1.TransactionState_TRANSACTION_STATE_NONE && now.Sub(o.lastUsed) > idle {
			o.console.Close()
			o.console = nil
			o.ended = fmt.Errorf("%w after %s without a request, and its connection closed: run again to go on without it", ErrTransactionEnded, config.Duration(idle))
			o.tx.Store(int32(dbselectv1.TransactionState_TRANSACTION_STATE_NONE))
		}
		c.release(o)
	}
}
