package firebird

import (
	"context"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// diagramLimit is the tables a diagram reads, one Relation each.
const diagramLimit = 100

var _ engine.SchemaDiagrammer = (*DB)(nil)

// SchemaDiagram reads the diagram a table at a time, its first diagramLimit tables by name.
func (d *DB) SchemaDiagram(ctx context.Context, schema string) (*dbselectv1.SchemaDiagram, error) {
	return engine.DiagramByRelation(ctx, d, schema, diagramLimit)
}
