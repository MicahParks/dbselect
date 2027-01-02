package mongodb

import (
	"context"
	"errors"
	"time"

	"go.mongodb.org/mongo-driver/v2/mongo"

	"github.com/MicahParks/dbselect/internal/engine"
)

const (
	// retryFor is how long a transaction that the server says to begin again is, and askFor how long a commit without an
	// answer is asked for again.
	retryFor = 2 * time.Minute
	askFor   = 30 * time.Second
	// retryEvery is between two of either.
	retryEvery = 100 * time.Millisecond

	// unknownConcern and unmetConcern refuse a write concern that the servers can't meet, once the primary has the commit.
	unknownConcern = 79
	unmetConcern   = 100

	labelTransient = "TransientTransactionError"
	labelUnknown   = "UnknownTransactionCommitResult"
)

func labeled(err error, label string) bool {
	le, ok := errors.AsType[mongo.LabeledError](err)
	return ok && le.HasErrorLabel(label)
}

// inTransaction runs fn in a transaction, and both again where the server ended it for another's sake.
func inTransaction(ctx context.Context, client *mongo.Client, fn func(ctx context.Context) error) error {
	session, err := client.StartSession()
	if err != nil {
		return err
	}
	defer session.EndSession(context.WithoutCancel(ctx))
	for began := time.Now(); ; {
		if err := session.StartTransaction(); err != nil {
			return err
		}
		if err = fn(mongo.NewSessionContext(ctx, session)); err == nil {
			err = commitTransaction(ctx, session)
		}
		if err == nil || errors.Is(err, engine.ErrCommitUnheard) {
			return err
		}
		// After a commit that was refused there is nothing to abort, which the driver says.
		_ = session.AbortTransaction(context.WithoutCancel(ctx))
		if !labeled(err, labelTransient) || time.Since(began) > retryFor {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(retryEvery):
		}
	}
}

// commitTransaction commits by engine.Commit. The server takes the commit of one transaction again and says what became
// of it, so one without an answer is asked for again first.
func commitTransaction(ctx context.Context, session *mongo.Session) error {
	return engine.Commit(ctx, func(ctx context.Context) error {
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		var began time.Time
		for {
			err := session.CommitTransaction(ctx)
			if err == nil || !labeled(err, labelUnknown) || ctx.Err() != nil {
				return err
			}
			if began.IsZero() {
				began = time.Now()
				defer time.AfterFunc(askFor, cancel).Stop()
			}
			select {
			case <-ctx.Done():
				return err
			case <-time.After(retryEvery):
			}
		}
	}, func(err error) bool {
		answer, answered := errors.AsType[mongo.ServerError](err)
		return answered && !labeled(err, labelUnknown) && !answer.HasErrorCode(unknownConcern) && !answer.HasErrorCode(unmetConcern)
	})
}
