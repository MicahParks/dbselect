package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"slices"
	"sync"
	"time"

	reportv1 "github.com/MicahParks/dbselect/gen/dbselect/report/v1"
	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/crash"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/folder"
	"github.com/MicahParks/dbselect/internal/secret"
)

// applicationName tags an AI client's server sessions apart from a browser's in an activity view.
const applicationName = "dbselect/mcp"

// use is what a call opens a saved connection for. On one whose writes are approved, a read's database is opened as
// one of a read-only connection is, and an approved write's apart from it.
type use int

const (
	toRead use = iota
	toWrite
)

// key names an open database. Only a connection whose writes are approved has one of each use.
type key struct {
	name string
	use  use
}

func keyOf(entry config.Connection, u use) key {
	if entry.MCP != config.MCPApproveWrites {
		u = toRead
	}
	return key{name: entry.Name, use: u}
}

// conns holds the databases opened for AI clients, for each saved connection in use. They belong to the
// server, not to a client: MCP has no session to own them.
type conns struct {
	store    *config.Store
	secrets  secret.Store
	drivers  engine.Drivers
	reporter Reporter
	l        *slog.Logger

	mu   sync.Mutex
	open map[key]*opened
}

var errClosed = errors.New("the connection was closed while it was being opened: call again")

type opened struct {
	// entry is the saved connection as it was when the database was opened.
	entry config.Connection
	used  time.Time
	// dialed is closed once the dial has ended, either way.
	dialed chan struct{}

	mu     sync.Mutex
	db     engine.DB
	err    error
	closed bool
}

// set takes the dial's outcome. A database dialed after its close is closed here.
func (o *opened) set(db engine.DB, err error) {
	o.mu.Lock()
	closed := o.closed
	if !closed {
		o.db, o.err = db, err
	}
	o.mu.Unlock()
	close(o.dialed)
	if closed && db != nil {
		db.Close()
	}
}

func (o *opened) database() (engine.DB, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	switch {
	case o.err != nil:
		return nil, o.err
	case o.closed:
		return nil, errClosed
	}
	return o.db, nil
}

func (o *opened) close() {
	o.mu.Lock()
	db := o.db
	o.db, o.closed = nil, true
	o.mu.Unlock()
	if db != nil {
		db.Close()
	}
}

// get is the open database of the saved connection called name, for a use. It is opened on first use, and again
// after its entry changed, so a new access level or password applies to the next call.
func (c *conns) get(ctx context.Context, name string, u use) (engine.DB, config.Connection, error) {
	cfg := c.store.Config()
	entry, ok := cfg.Connection(name)
	if !ok || entry.MCP == "" {
		return nil, config.Connection{}, notOffered(name)
	}
	if entry.MCP == config.MCPReadOnly && entry.MCPLogin == nil && !c.drivers.Supports(entry.EngineOf(), dbselectv1.Capability_CAPABILITY_AI_READ_ONLY) {
		return nil, config.Connection{}, fmt.Errorf("%q is read-only for AI clients, which its database cannot enforce. Its owner can give it an AI login that cannot write, or set its AI access to read and write, or off, in dbSelect", name)
	}
	db, err := c.opened(ctx, cfg, entry, keyOf(entry, u))
	return db, entry, err
}

// opened is the open database of entry, for k's use.
func (c *conns) opened(ctx context.Context, cfg config.Config, entry config.Connection, k key) (engine.DB, error) {
	c.mu.Lock()
	o := c.open[k]
	if o != nil && !reflect.DeepEqual(o.entry, entry) {
		crash.Go(o.close)
		o = nil
	}
	if o == nil {
		o = &opened{entry: entry, dialed: make(chan struct{})}
		c.open[k] = o
		// The dial is every waiting call's, so it does not end with the one that began it.
		crash.Go(func() {
			var db engine.DB
			var err error
			defer func() {
				if err != nil {
					// Before its waiting calls hear of it, or their next one would find the failure still here.
					c.forget(k, o)
				}
				o.set(db, err)
			}()
			defer crash.Reported(&err)
			db, err = c.dial(context.WithoutCancel(ctx), cfg, entry, k.use)
		})
	}
	o.used = time.Now()
	c.mu.Unlock()

	select {
	case <-o.dialed:
	case <-ctx.Done():
		return nil, context.Cause(ctx)
	}
	return o.database()
}

// AILogin is the database of the saved connection called name, opened as its AI login whatever its AI access is now, for
// the window to draw a chart whose statement an AI client wrote.
func (s *Server) AILogin(ctx context.Context, name string) (engine.DB, error) {
	cfg := s.store.Config()
	entry, ok := cfg.Connection(name)
	if !ok || entry.MCPLogin == nil {
		return nil, fmt.Errorf("the connection %q has no AI login", name)
	}
	return s.conns.opened(ctx, cfg, entry, keyOf(entry, toRead))
}

// reopen closes the databases opened for name, so its next call dials again: for a secret that changed in the
// keyring under an entry that did not.
func (c *conns) reopen(name string) {
	for _, u := range []use{toRead, toWrite} {
		k := key{name: name, use: u}
		c.mu.Lock()
		o := c.open[k]
		delete(c.open, k)
		c.mu.Unlock()
		if o != nil {
			o.close()
		}
	}
}

// forget drops o from the open databases, unless another has taken its place since.
func (c *conns) forget(k key, o *opened) {
	c.mu.Lock()
	if c.open[k] == o {
		delete(c.open, k)
	}
	c.mu.Unlock()
}

// offered reports a saved connection turned on for AI clients.
func (s *Server) offered(name string) bool {
	entry, ok := s.store.Config().Connection(name)
	return ok && entry.MCP != ""
}

// offeredOf are the connections turned on among those a file of the folder is for, only the one asked for where one is.
// A file that was not read whole is for none.
func (s *Server) offeredOf(file folder.File, only string) []string {
	if file.State != folder.Read {
		return nil
	}
	return slices.DeleteFunc(slices.Clone(file.Connections), func(name string) bool {
		return !s.offered(name) || only != "" && name != only
	})
}

// offeredOn is offeredOf for a chart or a dashboard, which is a connection's where it is no file.
func (s *Server) offeredOn(connection string, file *folder.File, only string) []string {
	if file == nil {
		file = &folder.File{State: folder.Read, Connections: []string{connection}}
	}
	return s.offeredOf(*file, only)
}

// notOffered answers a name that is not saved and one that is turned off alike: which it is is not the
// client's to learn.
func notOffered(name string) error {
	return fmt.Errorf("no connection named %q is turned on for AI access: list_connections names the ones that are", name)
}

func (c *conns) dial(ctx context.Context, cfg config.Config, entry config.Connection, u use) (engine.DB, error) {
	ctx, cancel := context.WithTimeout(ctx, cfg.ConnectTimeout.Std())
	defer cancel()
	resolved, err := entry.ForAI().Resolved(ctx, c.secrets)
	if err != nil {
		return nil, err
	}
	params := resolved.Params(cfg)
	// A read-only session where the engine holds one and AI read-only too. Elsewhere read-only access stands on the
	// AI login: Oracle's session, which a statement turns off, kept 18c, which refuses one, from opening. A pooler
	// holds no session, and each statement's own guard holds through one.
	readOnly := entry.MCP != config.MCPReadWrite && u == toRead
	params.ReadOnly = params.ReadOnly || readOnly && !params.Pooler &&
		c.drivers.Supports(params.Engine, dbselectv1.Capability_CAPABILITY_AI_READ_ONLY) &&
		c.drivers.Supports(params.Engine, dbselectv1.Capability_CAPABILITY_READ_ONLY_SESSION)
	params.ApplicationName = applicationName
	driver, ok := c.drivers.For(params.Engine)
	if !ok {
		return nil, errors.New("this build of dbSelect has no engine for that database")
	}
	db, err := driver.Open(ctx, params)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, fmt.Errorf("timed out connecting to %q", entry.Name)
		}
		return nil, fmt.Errorf("could not connect to %q: %w", entry.Name, err)
	}
	c.l.InfoContext(ctx, "connected for MCP",
		"name", entry.Name,
		"engine", db.Info().Engine.String(),
		"access", entry.MCP,
		"aiLogin", entry.MCPLogin != nil,
	)
	c.reporter.Engine(engine.Name(db.Info().Engine))
	if db.Info().SSHHost != "" {
		c.reporter.Count(reportv1.Feature_FEATURE_SSH_TUNNELS)
	}
	return db, nil
}

// sweep closes the databases unused for idle, and those whose saved connection was changed, turned off, or
// deleted since.
func (c *conns) sweep(idle time.Duration) {
	cfg := c.store.Config()
	var stale []*opened
	c.mu.Lock()
	for k, o := range c.open {
		entry, _ := cfg.Connection(k.name)
		if time.Since(o.used) > idle || !reflect.DeepEqual(o.entry, entry) {
			delete(c.open, k)
			stale = append(stale, o)
		}
	}
	c.mu.Unlock()
	for _, o := range stale {
		o.close()
	}
}

func (c *conns) closeAll() {
	c.mu.Lock()
	all := c.open
	c.open = make(map[key]*opened)
	c.mu.Unlock()
	for _, o := range all {
		o.close()
	}
}
