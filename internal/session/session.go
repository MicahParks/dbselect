// Package session tracks browser sessions in memory. A session is identified by a cookie and owns the database
// connections opened from that browser.
package session

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"sync"
	"time"

	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/crash"
	"github.com/MicahParks/dbselect/internal/datacompare"
	"github.com/MicahParks/dbselect/internal/debugger"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/testdata"
	"github.com/MicahParks/dbselect/internal/undo"
)

// Marks are what a connection's windows show and ask, the saved connection's as it was opened or a Connect once
// request's: a color, and a confirm before anything that may write. Beside them is what the saved one was opened with.
type Marks struct {
	// Color is "#rrggbb", or empty for none.
	Color         string
	ConfirmWrites bool
	// Aim is the sum of what the saved connection named as its database, to tell one edited since.
	Aim [sha256.Size]byte
}

type Conn struct {
	ID        string
	SavedName string
	Marks
	DB engine.DB
	// Undos are the old values of the connection's commits, which end with it.
	Undos undo.Held
	// Runs are its tabs' runs on many databases, by query id, which end with it.
	Runs engine.Runs[*engine.Running]
	// Debugs are its routines being debugged, by debug id, which end with it.
	Debugs debugger.Runs

	mu sync.Mutex
	// closed is set as Close begins: nothing more is opened on the connection.
	closed bool
	// works are the requests that Close waits for.
	works map[*work]struct{}
	// imp is the connection's one open import, which holds a transaction between requests.
	imp *openImport
	// lastImport is the last one that ended, which CancelImport tells of.
	lastImport endedImport
	// consoles are the query tabs' consoles, by the tab's id.
	consoles map[string]*openConsole
	// run is the connection's one dump or restore by the database's own tool.
	run *toolRun
	// facts are what the plans of test data have read of each schema.
	facts map[string]*testdata.Facts
}

type Session struct {
	ID string

	mu    sync.Mutex
	conns []*Conn
	// compares are the last few data compares, the one used last at the end.
	compares    []*DataCompare
	conversions []*Conversion
	fills       []*TestDataFill
}

// maxCompares is how many data compares a session holds: each keeps up to some 50 MB of what it found.
const maxCompares = 4

// DataCompare is a compare of two connections' rows, held for the sync that may follow.
type DataCompare struct {
	ID string
	// Source and Target are the connections' ids, which may be one.
	Source, Target string
	Result         *datacompare.Result
}

// HoldCompare keeps a compare, and lets go of the one unused longest where there are too many.
func (s *Session) HoldCompare(c *DataCompare) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.compares = append(s.compares, c); len(s.compares) > maxCompares {
		s.compares = slices.Delete(s.compares, 0, 1)
	}
}

// Compare finds a compare still held.
func (s *Session) Compare(id string) (*DataCompare, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.compares, func(c *DataCompare) bool { return c.ID == id })
	if i < 0 {
		return nil, false
	}
	c := s.compares[i]
	s.compares = append(slices.Delete(s.compares, i, i+1), c)
	return c, true
}

func (s *Session) DropCompare(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.compares = slices.DeleteFunc(s.compares, func(c *DataCompare) bool { return c.ID == id })
}

func (s *Session) Add(id string, db engine.DB, savedName string, marks Marks) *Conn {
	c := &Conn{ID: id, SavedName: savedName, Marks: marks, DB: db}
	s.mu.Lock()
	s.conns = append(s.conns, c)
	s.mu.Unlock()
	return c
}

// AddOnce is Add of a connection that a session has one of: same tells the one it may have already, which is returned.
func (s *Session) AddOnce(same func(engine.DB) bool, id string, open func() engine.DB) *Conn {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.conns {
		if same(c.DB) {
			return c
		}
	}
	c := &Conn{ID: id, DB: open()}
	s.conns = append(s.conns, c)
	return c
}

func (s *Session) Conn(id string) (*Conn, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.conns {
		if c.ID == id {
			return c, true
		}
	}
	return nil, false
}

// Remove detaches a connection without closing it; the caller closes it with Close.
func (s *Session) Remove(id string) (*Conn, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.conns, func(c *Conn) bool { return c.ID == id })
	if i < 0 {
		return nil, false
	}
	c := s.conns[i]
	s.conns = slices.Delete(s.conns, i, i+1)
	s.compares = slices.DeleteFunc(s.compares, func(d *DataCompare) bool { return d.Source == id || d.Target == id })
	s.endConversions(id)
	s.endFills(id)
	return c, true
}

func (s *Session) Conns() []*Conn {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.conns)
}

func (s *Session) close() {
	for _, c := range s.Conns() {
		if c, ok := s.Remove(c.ID); ok {
			c.Close()
		}
	}
}

type entry struct {
	sess     *Session
	lastUsed time.Time
	// running is how many requests use the session now: while one does, it is not idle.
	running int
}

func (e *entry) idle(now time.Time, limit time.Duration) bool {
	return e.running == 0 && now.Sub(e.lastUsed) > limit
}

// Idle is how long each thing a session holds may go without a request. Each is asked at every sweep, so a
// changed setting applies to the sessions already open.
type Idle struct {
	Session     func() time.Duration
	Import      func() time.Duration
	Transaction func() time.Duration
}

// IdleOf is the limits of store's config as it stands at each sweep: sessionIdleTimeout, queryTimeout for an
// import, and transactionIdleTimeout.
func IdleOf(store *config.Store) Idle {
	return Idle{
		Session:     func() time.Duration { return store.Config().SessionIdleTimeout.Std() },
		Import:      func() time.Duration { return store.Config().QueryTimeout.Std() },
		Transaction: func() time.Duration { return store.Config().TransactionIdleTimeout.Std() },
	}
}

// Manager owns every live session and expires the ones left idle, and the imports and transactions left idle
// within them.
type Manager struct {
	idle Idle
	now  func() time.Time

	mu       sync.Mutex
	sessions map[string]*entry
}

func NewManager(idle Idle) *Manager {
	return &Manager{idle: idle, now: time.Now, sessions: make(map[string]*entry)}
}

func NewID() string {
	buf := make([]byte, 16)
	rand.Read(buf)
	return hex.EncodeToString(buf)
}

func (m *Manager) Create() *Session {
	buf := make([]byte, 32)
	rand.Read(buf)
	s := &Session{ID: hex.EncodeToString(buf)}
	m.mu.Lock()
	m.sessions[s.ID] = &entry{sess: s, lastUsed: m.now()}
	m.mu.Unlock()
	return s
}

// Get returns the session for id, marking it used when used is set; an expired session is closed and reported
// missing.
func (m *Manager) Get(id string, used bool) (*Session, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.sessions[id]
	if !ok {
		return nil, false
	}
	if e.idle(m.now(), m.idle.Session()) {
		delete(m.sessions, id)
		crash.Go(e.sess.close)
		return nil, false
	}
	if used {
		e.lastUsed = m.now()
	}
	return e.sess, true
}

// Hold keeps the session in use until release is called, however long that is: a compare or an export of a large
// table is one request.
func (m *Manager) Hold(id string) (release func()) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.sessions[id]
	if !ok {
		return func() {}
	}
	e.running++
	return func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		e.running--
		e.lastUsed = m.now()
	}
}

func (m *Manager) Delete(id string) {
	m.mu.Lock()
	e, ok := m.sessions[id]
	delete(m.sessions, id)
	m.mu.Unlock()
	if ok {
		e.sess.close()
	}
}

// Sweep closes the sessions left idle and rolls back the imports and transactions left idle in the rest. It
// returns how many sessions it closed.
func (m *Manager) Sweep() int {
	idle := m.idle.Session()
	m.mu.Lock()
	var expired, live []*entry
	for id, e := range m.sessions {
		if e.idle(m.now(), idle) {
			expired = append(expired, e)
			delete(m.sessions, id)
		} else {
			live = append(live, e)
		}
	}
	m.mu.Unlock()
	for _, e := range expired {
		e.sess.close()
	}
	for _, e := range live {
		for _, c := range e.sess.Conns() {
			c.sweepImport(m.now(), m.idle.Import())
			c.sweepConsoles(m.now(), m.idle.Transaction())
		}
	}
	return len(expired)
}

func (m *Manager) Run(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			m.CloseAll()
			return
		case <-ticker.C:
			m.Sweep()
		}
	}
}

func (m *Manager) CloseAll() {
	m.mu.Lock()
	entries := m.sessions
	m.sessions = make(map[string]*entry)
	m.mu.Unlock()
	for _, e := range entries {
		e.sess.close()
	}
}

func (m *Manager) Len() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.sessions)
}

type ctxKey struct{}

func NewContext(ctx context.Context, s *Session) context.Context {
	return context.WithValue(ctx, ctxKey{}, s)
}

func FromContext(ctx context.Context) (*Session, bool) {
	s, ok := ctx.Value(ctxKey{}).(*Session)
	return s, ok && s != nil
}
