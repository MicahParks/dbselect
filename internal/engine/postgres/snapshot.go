package postgres

import (
	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

var _ engine.Snapshotter = (*PostgreSQL)(nil)

func (*PostgreSQL) SnapshotWords() engine.SnapshotWords {
	return engine.SnapshotWords{
		Syntax: sqlsplit.PostgreSQL,
		Major:  1,
		LeavesOut: []string{
			"rows", "grants and owners", "tablespaces", "which table a partition is of, and its bounds",
			"a column's collation and storage", "comments on anything but a table, a view, and their columns",
			"row-level security, rules, and extended statistics", "domains, composite types, and extensions",
			"an aggregate's source",
		},
		// The app writes a table's and a view's from what the file holds already, but for the clauses of these.
		Definition: func(r *dbselectv1.RelationDetails) string {
			switch r.GetKind() {
			case dbselectv1.RelationKind_RELATION_KIND_TABLE, dbselectv1.RelationKind_RELATION_KIND_VIEW:
				return ""
			}
			return r.GetDefinition()
		},
	}
}
