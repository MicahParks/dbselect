package postgres

import (
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// TestDeclaration holds each engine's declaration to its own type: PostgreSQL's to *PostgreSQL, CockroachDB's to
// *Cockroach.
func TestDeclaration(t *testing.T) {
	types := map[dbselectv1.Engine]engine.DB{
		dbselectv1.Engine_ENGINE_POSTGRESQL:  (*PostgreSQL)(nil),
		dbselectv1.Engine_ENGINE_COCKROACHDB: (*Cockroach)(nil),
	}
	traits := Driver{}.Traits()
	if len(traits) != len(types) {
		t.Fatalf("the driver declares %d engines", len(traits))
	}
	for _, tr := range traits {
		if err := engine.CheckDeclaration(tr, types[tr.Engine]); err != nil {
			t.Error(err)
		}
	}
}
