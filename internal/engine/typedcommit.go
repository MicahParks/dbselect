package engine

import (
	"context"
	"errors"
	"fmt"

	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// Commits is what a statement the customer typed commits, as far as its words and its transaction tell before it runs.
type Commits int

const (
	// CommitsNothing is a statement whose work ends with its connection: a read, or a write in an open transaction.
	CommitsNothing Commits = iota
	// CommitsItself is one that the database keeps whole as it ends, or not at all: a write in no transaction.
	CommitsItself
	// MayCommit is one that may keep a part of its work before it ends: a call, a block, a batch, or a schema change
	// that commits what stands before it.
	MayCommit
	// IsCommit is a commit itself, which Commit sends: nothing stops one.
	IsCommit
)

// RunCommits is what a console's run may have committed.
type RunCommits struct {
	// Some is a run that sent a statement which may commit, and Unheard one that was given no answer to it.
	Some, Unheard bool
}

// CommitTeller is a console that tells what its last run may have committed.
type CommitTeller interface{ RunCommits() RunCommits }

type typedKey struct{}

type typed struct {
	commits Commits
	kept    *RunCommits
}

// Typed is ctx for a typed statement of the run that k is of, which commits what commits says.
func (k *RunCommits) Typed(ctx context.Context, commits Commits) context.Context {
	if commits != CommitsNothing {
		k.Some = true
	}
	return context.WithValue(ctx, typedKey{}, typed{commits: commits, kept: k})
}

// CommitsOf is what Typed said of ctx's statement.
func CommitsOf(ctx context.Context) Commits {
	t, _ := ctx.Value(typedKey{}).(typed)
	return t.commits
}

// Unheard is the error of ctx's statement where the database gave none: what it may have committed is not known.
func Unheard(ctx context.Context, err error) error {
	if t, ok := ctx.Value(typedKey{}).(typed); ok {
		t.kept.Unheard = true
	}
	if errors.Is(err, ErrCommitUnheard) {
		return err
	}
	return fmt.Errorf("%w (%v)", ErrCommitUnheard, err)
}

// KeptByThen ends StoppedText of a statement that may have committed a part of what it did.
const KeptByThen = "what it had committed by then is kept"

// StoppedText is what a run says of ctx's statement that Cancel, or a time limit, stopped.
func StoppedText(ctx context.Context) string {
	if CommitsOf(ctx) == MayCommit {
		return "the statement was cancelled: " + KeptByThen
	}
	return "the statement was cancelled"
}

type stopsKey struct{}

// HearOut is ctx for a statement whose answer must be known: it never ends, so that nothing above the driver takes the
// answer for a cancel's. What sends the statement asks the database to stop it as StopsWith's ends.
func HearOut(ctx context.Context) context.Context {
	return context.WithValue(context.WithoutCancel(ctx), stopsKey{}, ctx)
}

// StopsWith is the context whose end is to stop ctx's statement, and whether ctx is HearOut's: the answer is then waited
// for CommitWait longer, and passed on as the database gave it.
func StopsWith(ctx context.Context) (stop context.Context, hear bool) {
	if stop, ok := ctx.Value(stopsKey{}).(context.Context); ok && ctx.Done() == nil {
		return stop, true
	}
	return ctx, false
}

// Counted is p for the statement sql: one that may write has no CountLimit, where stopping it would roll back what its
// result says was done.
func (p ExecParams) Counted(sql string, syntax sqlsplit.Syntax) ExecParams {
	if p.CountLimit > 0 && !p.ReadOnly && p.WithSyntax(syntax).Writes(sql) {
		p.CountLimit = 0
	}
	return p
}
