package mysql

import (
	"regexp"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

var _ engine.Snapshotter = (*MySQL)(nil)

var (
	// nextNumber is a table's next AUTO_INCREMENT, which changes as rows do, in SHOW CREATE TABLE's options.
	nextNumber = regexp.MustCompile(`(?m)^(\) (?:/\*.*?\*/ )?ENGINE=\S+) AUTO_INCREMENT=\d+`)
	// viewDefiner is the login SHOW CREATE VIEW names.
	viewDefiner = regexp.MustCompile("^(CREATE (?:ALGORITHM=\\S+ )?)DEFINER=(?:`(?:[^`]|``)*`|[^ @`]+)(?:@(?:`(?:[^`]|``)*`|[^ `]+))? ")
)

func (d *MySQL) SnapshotWords() engine.SnapshotWords {
	return engine.SnapshotWords{
		Syntax:    sqlsplit.MySQL,
		Major:     2,
		LeavesOut: []string{"rows", "grants and definers", "scheduled events", "the order of a table's triggers"},
		Definition: func(r *dbselectv1.RelationDetails) string {
			if r.GetKind() == dbselectv1.RelationKind_RELATION_KIND_VIEW {
				return viewDefiner.ReplaceAllString(r.GetDefinition(), "${1}")
			}
			return nextNumber.ReplaceAllString(r.GetDefinition(), "${1}")
		},
	}
}
