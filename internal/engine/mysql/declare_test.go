package mysql

import (
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// TestDeclaration holds each engine's declaration to its own type: MySQL's to *MySQL, MariaDB's to *MariaDB.
func TestDeclaration(t *testing.T) {
	types := map[dbselectv1.Engine]engine.DB{
		dbselectv1.Engine_ENGINE_MYSQL:   (*MySQL)(nil),
		dbselectv1.Engine_ENGINE_MARIADB: (*MariaDB)(nil),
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
