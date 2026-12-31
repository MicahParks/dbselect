package sqlserver

import (
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

var _ engine.Snapshotter = (*DB)(nil)

func (*DB) SnapshotWords() engine.SnapshotWords {
	return engine.SnapshotWords{
		Syntax: sqlsplit.TSQL,
		Major:  1,
		LeavesOut: []string{
			"rows", "grants and owners", "filegroups and partition schemes", "collations, and an identity's seed",
			"types and synonyms", "extended properties but the comments on a table, a view, and their columns",
		},
	}
}
