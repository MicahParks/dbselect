package engine

import (
	"context"
	"slices"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// Blueprint is a schema that changes are planned against where no database is read, and what the changes make of it: a
// file's. A nil one knows nothing, and the database is read.
type Blueprint struct {
	Now, Becomes *SchemaSnapshot
	// From is the schema the changes were compared with, which says of what they make all that it was read to be.
	From *SchemaSnapshot
}

// OfflineDriver is an engine's driver that plans changes with no server to read.
type OfflineDriver interface {
	// Offline is a database of a server's version whose planners read plan in its place. It must be closed.
	Offline(ctx context.Context, e dbselectv1.Engine, version string, known *Blueprint) (Migrator, error)
}

// Migrator is an engine whose schemas' differences are written as files.
type Migrator interface {
	Snapshotter
	// Blueprint is what the database's planners read in its place, nil for one they read itself.
	Blueprint() *Blueprint
	MigrationWords() MigrationWords
}

// Relation is a table or a view as it is before the changes.
func (b *Blueprint) Relation(name string) *dbselectv1.RelationDetails {
	if b == nil {
		return nil
	}
	return b.Now.relation(name)
}

// Becoming is a table or a view as the changes leave it.
func (b *Blueprint) Becoming(name string) *dbselectv1.RelationDetails {
	if b == nil {
		return nil
	}
	return b.Becomes.relation(name)
}

// Source is a table or a view as the schema the changes come from has it.
func (b *Blueprint) Source(name string) *dbselectv1.RelationDetails {
	if b == nil {
		return nil
	}
	return b.From.relation(name)
}

// Column is a table's column before the changes, and as they leave it: each nil where there is none.
func (b *Blueprint) Column(table, name string) (now, becomes *dbselectv1.ColumnDetails) {
	return ColumnOf(b.Relation(table), name), ColumnOf(b.Becoming(table), name)
}

// ColumnOf is a relation's column, or nil.
func ColumnOf(r *dbselectv1.RelationDetails, name string) *dbselectv1.ColumnDetails {
	i := slices.IndexFunc(r.GetColumns(), func(c *dbselectv1.ColumnDetails) bool { return c.GetName() == name })
	if i < 0 {
		return nil
	}
	return r.GetColumns()[i]
}

func (s *SchemaSnapshot) relation(name string) *dbselectv1.RelationDetails {
	if s == nil {
		return nil
	}
	i := slices.IndexFunc(s.Relations, func(r *dbselectv1.RelationDetails) bool { return r.GetName() == name })
	if i < 0 {
		return nil
	}
	return s.Relations[i]
}

// blueprintOf is what db's planners read in a server's place, or nil.
func blueprintOf(db any) *Blueprint {
	if m, ok := db.(Migrator); ok {
		return m.Blueprint()
	}
	return nil
}

// relationNow is a relation as it is before the changes being planned.
func relationNow(ctx context.Context, db DB, schema, name string) (*dbselectv1.RelationDetails, error) {
	if plan := blueprintOf(db); plan != nil {
		if r := plan.Relation(name); r != nil {
			return r, nil
		}
		return nil, ErrRelationNotFound
	}
	return db.Relation(ctx, schema, name)
}

// routinesNow are a schema's routines as they are before the changes being planned.
func routinesNow(ctx context.Context, db RoutinePlanner, schema string) ([]*dbselectv1.RoutineDetails, error) {
	if plan := blueprintOf(db); plan != nil {
		return plan.Now.Routines, nil
	}
	return db.Routines(ctx, schema)
}
