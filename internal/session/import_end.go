package session

import (
	"context"
	"time"

	"github.com/MicahParks/dbselect/internal/engine"
)

const (
	// commitWait is how long a commit may run on once its request has ended: stopped, it could have kept some rows, or
	// all of them, unsaid.
	commitWait = 5 * time.Minute
	// commitClose is how long a connection that is closed waits for one.
	commitClose = 5 * time.Second
)

// ImportEnd is how an import ended: with its rows committed, or with some that may be in the table without it.
type ImportEnd struct {
	Committed uint64
	Left      engine.RowRange
}

type endedImport struct {
	id  string
	end ImportEnd
}

// commit commits the import, and stops for nothing but the connection's Close once it has begun.
func (c *Conn) commit(ctx context.Context, o *openImport) error {
	if err := ctx.Err(); err != nil {
		o.rollback()
		return err
	}
	ctx, cancel := engine.Outlive(ctx, commitWait)
	defer cancel()
	defer context.AfterFunc(o.closing, cancel)()
	o.ended = true
	err := o.imp.Commit(ctx)
	if err == nil {
		if k, ok := o.imp.(engine.Keeper); ok {
			o.rows = k.Kept()
		}
		o.end.Committed = o.rows
		return nil
	}
	o.end.Left = left(o.imp)
	if o.end.Left.Last == 0 && c.DB.Describe(err) == nil {
		// No answer came, so a transaction that kept every row cannot be told from one that kept none.
		o.end.Left = engine.RowRange{First: 1, Last: o.rows}
	}
	return err
}

func left(imp engine.Import) engine.RowRange {
	if l, ok := imp.(engine.Leaver); ok {
		return l.Left()
	}
	return engine.RowRange{}
}

func (c *Conn) importEnd(id string) ImportEnd {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.lastImport.id != id {
		return ImportEnd{}
	}
	return c.lastImport.end
}
