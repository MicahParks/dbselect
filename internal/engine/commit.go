package engine

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// commitWait is how long the answer to a commit is waited for once its time is over.
const commitWait = 30 * time.Second

// committing is in the context of a commit that Commit sends.
type committing struct{}

// Committing reports the context of a commit that Commit sends, whose end is the end of the wait for its answer.
func Committing(ctx context.Context) bool { return ctx.Value(committing{}) != nil }

// Commit has send send a commit, unless its time is over, and hears the answer: a commit once sent is not taken back, so
// a limit that ended the wait would say that nothing was kept of what was. send's context ends commitWait after ctx
// does. answered reports an error that is the database's answer, and any other is ErrCommitUnheard. One within another
// is the other's.
func Commit(ctx context.Context, send func(ctx context.Context) error, answered func(err error) bool) error {
	if Committing(ctx) {
		return send(ctx)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	sent, end := Outlive(ctx, commitWait)
	defer end()
	err := send(context.WithValue(sent, committing{}, true))
	if err == nil || sent.Err() == nil && answered(err) {
		return err
	}
	if errors.Is(err, ErrCommitUnheard) {
		return err
	}
	return fmt.Errorf("%w (%v)", ErrCommitUnheard, err)
}

// Alone is err as a statement that commits itself ended with it: an ErrCommitUnheard in words of its own, unless
// answered reports it.
func Alone(err error, answered func(err error) bool) error {
	if err == nil || errors.Is(err, ErrCommitUnheard) || answered(err) {
		return err
	}
	return &aloneUnheard{err}
}

type aloneUnheard struct{ cause error }

func (u *aloneUnheard) Error() string {
	return fmt.Sprintf("the database did not answer, so whether the change was made is not known: look for it before you repeat it (%v)", u.cause)
}

func (*aloneUnheard) Is(target error) bool { return target == ErrCommitUnheard }
