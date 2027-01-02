package mongodb

import (
	"context"
	"errors"
	"time"

	"go.mongodb.org/mongo-driver/v2/mongo"
)

const (
	// killFor bounds one look for a run's operations, and lateFor all of those for a command still on its way.
	killFor = 3 * time.Second
	lateFor = 15 * time.Second
	// killAgain is the time to the second look, twice as long to each after it up to killSlow.
	killAgain = 50 * time.Millisecond
	killSlow  = time.Second
)

// killNow kills the operations that carry the comment, and reports whether the server had any.
func (d *DB) killNow(comment string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), killFor)
	defer cancel()
	killed, err := d.killOps(ctx, comment)
	return err == nil && killed > 0
}

// killLate kills an operation that carries the comment once the server has it. A command still on its way to the server
// is in no list of operations, and a write runs there to its end though its connection was closed behind it.
func (d *DB) killLate(comment string) {
	ctx, cancel := context.WithTimeout(context.Background(), lateFor)
	defer cancel()
	for wait := killAgain; ; wait = min(2*wait, killSlow) {
		killed, err := d.killOps(ctx, comment)
		if err == nil && killed > 0 || errors.Is(err, mongo.ErrClientDisconnected) {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}
