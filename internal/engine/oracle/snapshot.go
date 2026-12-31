package oracle

import (
	"regexp"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

var _ engine.Snapshotter = (*DB)(nil)

// nextIdentity is an identity column's next number, which changes as rows do, in DBMS_METADATA's DDL.
var nextIdentity = regexp.MustCompile(`(?m)( AS IDENTITY .*?) START WITH \d+`)

func (*DB) SnapshotWords() engine.SnapshotWords {
	return engine.SnapshotWords{
		Syntax:    sqlsplit.Oracle,
		Major:     1,
		LeavesOut: []string{"rows", "grants", "tablespaces and storage", "synonyms, object types, and jobs"},
		// The app writes a view's from the query the file holds.
		Definition: func(r *dbselectv1.RelationDetails) string {
			if r.GetViewQuery() != "" {
				return ""
			}
			return nextIdentity.ReplaceAllString(r.GetDefinition(), "${1}")
		},
	}
}
