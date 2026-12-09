// Command seed runs the commands on its standard input on the database its argument's URL names, one at a time as
// the query editor parts them, through dbSelect's own engine for it: the e2e specs' seed of Redis and Valkey, which
// the specs' Node packages hold no client for.
package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/drivers"
)

func main() {
	l := slog.New(slog.NewTextHandler(os.Stderr, nil))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	if err := seed(ctx); err != nil {
		l.ErrorContext(ctx, "the seed failed",
			"error", err,
		)
		cancel()
		os.Exit(1)
	}
}

func seed(ctx context.Context) error {
	if len(os.Args) != 2 {
		return errors.New("usage: seed <url> < statements.sql")
	}
	sql, err := io.ReadAll(os.Stdin)
	if err != nil {
		return err
	}
	e := engine.OfURL(os.Args[1], dbselectv1.Engine_ENGINE_UNSPECIFIED)
	driver, ok := drivers.All(nil).For(e)
	if !ok {
		return errors.New("no engine opens " + e.String())
	}
	db, err := driver.Open(ctx, engine.Params{Engine: e, URL: os.Args[1], ConnectTimeout: time.Minute})
	if err != nil {
		return err
	}
	defer db.Close()
	var refused error
	err = engine.Run(ctx, db, engine.ExecParams{SQL: string(sql), MaxRows: 1}, func(r *dbselectv1.ExecuteQueryResponse) error {
		if r.HasFailed() {
			refused = errors.New(r.GetFailed().GetError().GetMessage())
		}
		return nil
	})
	return errors.Join(err, refused)
}
