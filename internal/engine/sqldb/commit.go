package sqldb

import (
	"context"
	"database/sql"

	"github.com/MicahParks/dbselect/internal/engine"
)

// KeptTx is a transaction whose Commit is engine.Commit's.
type KeptTx struct {
	*sql.Tx
	r *Runner
	// end ends the context the transaction was begun with, which a driver waits for the commit's answer with.
	end context.CancelFunc
}

// BeginKept begins a transaction on a database or a connection that outlives ctx, which its Commit bounds.
func (r *Runner) BeginKept(ctx context.Context, on interface {
	BeginTx(ctx context.Context, opts *sql.TxOptions) (*sql.Tx, error)
}, opts *sql.TxOptions) (*KeptTx, error) {
	sent, end := context.WithCancel(context.WithoutCancel(ctx))
	// It is the caller's own until the transaction has begun.
	apart := context.AfterFunc(ctx, end)
	tx, err := on.BeginTx(sent, opts)
	apart()
	if err == nil {
		return &KeptTx{Tx: tx, r: r, end: end}, nil
	}
	end()
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	return nil, err
}

func (t *KeptTx) Commit(ctx context.Context) error {
	return t.r.sendCommit(ctx, func(ctx context.Context) error {
		defer context.AfterFunc(ctx, t.end)()
		return t.Tx.Commit()
	})
}

func (t *KeptTx) Rollback() error {
	defer t.end()
	return t.Tx.Rollback()
}

func (r *Runner) sendCommit(ctx context.Context, send func(ctx context.Context) error) error {
	return engine.Commit(ctx, send, r.answered)
}

// answered reports an error that is the database's answer to a commit.
func (r *Runner) answered(err error) bool {
	return r.kit.Describe(err) != nil && (r.kit.Ended == nil || !r.kit.Ended(err))
}
