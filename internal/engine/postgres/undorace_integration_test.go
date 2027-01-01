package postgres

import (
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestUndoRace(t *testing.T) {
	eachServer(t, func(t *testing.T, server string) {
		db := testDB(t, server).wrap()
		enginetest.UndoRace(t, enginetest.Race{
			DB:     db,
			Schema: db.Info().DefaultSchema,
			ID:     "SELECT pg_catalog.pg_backend_pid()",
			Waits:  "pg_catalog.pg_locks WHERE NOT granted AND pid",
		})
	})
}
