package sqlite

import (
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

var _ engine.Snapshotter = (*DB)(nil)

func (*DB) SnapshotWords() engine.SnapshotWords {
	return engine.SnapshotWords{Syntax: sqlsplit.SQLite, LeavesOut: []string{"rows", "the database's own settings (PRAGMA)"}}
}
