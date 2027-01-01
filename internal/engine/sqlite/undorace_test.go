package sqlite

import (
	"context"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

func TestUndoRace(t *testing.T) {
	db, _ := prepared(t)
	enginetest.UndoRace(t, enginetest.Race{
		DB:     db,
		Schema: Schema,
		Writer: func(ctx context.Context) (engine.EditTx, error) {
			return db.EditConn(ctx, sqldb.EditSpec{DataSpec: sqldb.DataSpec{Setup: []string{"PRAGMA busy_timeout = 0", "BEGIN IMMEDIATE"}}})
		},
	})
}
