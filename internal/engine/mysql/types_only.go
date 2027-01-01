package mysql

import (
	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// newest is past every version, so each type is one the server has.
const newest = "999"

// Types are MySQL's own, or MariaDB's, for a dump, which has no server to ask.
func Types(of dbselectv1.Engine) engine.ConvertTypes {
	return &MySQL{DB: &DB{info: engine.Info{Engine: of, ServerVersion: newest}}}
}
