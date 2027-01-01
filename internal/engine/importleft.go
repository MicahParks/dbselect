package engine

import (
	"context"
	"time"
)

// RowRange is a run of a file's rows, counted from 1, and none where Last is 0.
type RowRange struct{ First, Last uint64 }

// Leaver is an Import of a table that no transaction guards, whose end without a commit can leave rows in it.
type Leaver interface {
	// Left is the rows that may be in the table once the import has ended without its commit, or in a commit that
	// failed.
	Left() RowRange
}

// Keeper is an Import whose database says how many of the rows it was sent it inserted: a trigger can skip one without
// an error.
type Keeper interface {
	Kept() uint64
}

// Outlive is ctx for a write whose answer must be known: it ends wait after ctx does, or when it is cancelled.
func Outlive(ctx context.Context, wait time.Duration) (context.Context, context.CancelFunc) {
	out, cancel := context.WithCancel(context.WithoutCancel(ctx))
	stop := context.AfterFunc(ctx, func() {
		timer := time.AfterFunc(wait, cancel)
		context.AfterFunc(out, func() { timer.Stop() })
	})
	return out, func() {
		stop()
		cancel()
	}
}
