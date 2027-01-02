package session

import (
	"context"
	"errors"
	"sync"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

var (
	ErrImportOpen = errors.New("this connection already has an import running")
	ErrNoImport   = errors.New("no such import: it was cancelled, refused, or left too long without a request")
)

// openImport is a connection's import between its first request and its end.
type openImport struct {
	id string
	// table is the relation the import's rows go into, nil where BeginImport was given none.
	table *dbselectv1.RelationDetails

	// mu lets one request at a time use the import, and none once it has ended.
	mu       sync.Mutex
	imp      engine.Import
	rows     uint64
	lastUsed time.Time
	ended    bool
	end      ImportEnd
	// closing is done once the connection's Close has waited long enough for a commit.
	closing context.Context
	close   context.CancelFunc
}

// BeginImport opens the connection's one import with begin and returns its id. begin returns the relation too, for an
// import whose rows are written by its columns' types: an open import may hold the pool's only connection, and nothing
// more can be asked of the database until it ends.
func (c *Conn) BeginImport(begin func() (engine.Import, *dbselectv1.RelationDetails, error)) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return "", ErrClosed
	}
	if c.imp != nil {
		return "", ErrImportOpen
	}
	imp, table, err := begin()
	if err != nil {
		return "", err
	}
	c.imp = &openImport{id: NewID(), table: table, imp: imp, lastUsed: time.Now()}
	c.imp.closing, c.imp.close = context.WithCancel(context.Background())
	return c.imp.id, nil
}

// ImportRows inserts the import's next rows and returns how many it holds. An error has ended the import.
func (c *Conn) ImportRows(ctx context.Context, id string, rows []*dbselectv1.Row) (uint64, error) {
	return c.useImport(id, func(o *openImport) error {
		if err := o.imp.Insert(ctx, rows); err != nil {
			o.ended = true
			o.end.Left = left(o.imp)
			return err
		}
		o.rows += uint64(len(rows))
		o.lastUsed = time.Now()
		return nil
	})
}

// CommitImport keeps the import's rows and returns how many, and which columns kept less of some values.
func (c *Conn) CommitImport(ctx context.Context, id string) (uint64, []*dbselectv1.CutValues, error) {
	var cut []*dbselectv1.CutValues
	rows, err := c.useImport(id, func(o *openImport) error {
		if err := c.commit(ctx, o); err != nil {
			return err
		}
		if cutter, ok := o.imp.(engine.Cutter); ok {
			cut = cutter.Cut()
		}
		return nil
	})
	return rows, cut, err
}

// CancelImport keeps none of the import's rows, and returns how the import ended: one that has ended is left alone.
func (c *Conn) CancelImport(id string) ImportEnd {
	_, _ = c.useImport(id, func(o *openImport) error {
		o.rollback()
		return nil
	})
	return c.importEnd(id)
}

func (c *Conn) useImport(id string, use func(o *openImport) error) (uint64, error) {
	o := c.openImport()
	if o == nil || o.id != id {
		return 0, ErrNoImport
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.ended {
		return 0, ErrNoImport
	}
	err := use(o)
	if o.ended {
		c.forgetImport(o)
	}
	return o.rows, err
}

// ImportTable is the relation BeginImport was given with the import.
func (c *Conn) ImportTable(id string) (*dbselectv1.RelationDetails, error) {
	var table *dbselectv1.RelationDetails
	_, err := c.useImport(id, func(o *openImport) error {
		table = o.table
		return nil
	})
	return table, err
}

// sweepImport rolls back an import that has had no request for idle. One in use is left for the next sweep.
func (c *Conn) sweepImport(now time.Time, idle time.Duration) {
	o := c.openImport()
	if o == nil || !o.mu.TryLock() {
		return
	}
	defer o.mu.Unlock()
	if o.ended || now.Sub(o.lastUsed) <= idle {
		return
	}
	o.rollback()
	c.forgetImport(o)
}

// Close stops the connection's work, its dump or restore, and its debugging, ends its import and closes its consoles,
// keeping nothing, and closes its database.
func (c *Conn) Close() {
	wait := c.shut()
	c.Undos.Clear()
	c.stopToolRun()
	for _, run := range c.Runs.All() {
		run.Cancel()
	}
	c.Debugs.Close()
	c.closeConsoles()
	if o := c.openImport(); o != nil {
		closing := time.AfterFunc(commitClose, o.close)
		o.mu.Lock()
		closing.Stop()
		o.rollback()
		o.mu.Unlock()
		c.forgetImport(o)
	}
	wait()
	c.DB.Close()
}

func (o *openImport) rollback() {
	if !o.ended {
		o.ended = true
		o.imp.Rollback()
		o.end.Left = left(o.imp)
	}
}

func (c *Conn) openImport() *openImport {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.imp
}

func (c *Conn) forgetImport(o *openImport) {
	o.close()
	c.mu.Lock()
	if c.imp == o {
		c.imp = nil
	}
	c.lastImport = endedImport{id: o.id, end: o.end}
	c.mu.Unlock()
}
