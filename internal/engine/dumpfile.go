package engine

import (
	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// DumpFile is a database dump open as a connection, whose rows are read out of its file and nothing of which is run.
type DumpFile interface {
	DB
	Dump() *dbselectv1.Dump
	// DumpItems are the first few hundred things of a kind that are no table's row, secrets hidden.
	DumpItems(kind dbselectv1.DumpItemKind) []*dbselectv1.DumpItem
	// Definition are the statements that make an object, and the line they begin at: ErrRelationNotFound where there is
	// none of the name.
	DumpDefinition(schema string, kind DumpObject, name string) (string, uint64, error)
	// SetReading stops the read through the file, or goes on with it.
	SetReading(reading bool)
}

// DumpObject is what a dump's definition is of.
type DumpObject int

const (
	DumpRelation DumpObject = iota
	DumpSequence
	DumpRoutine
)

// DumpFinder is the Driver of a DumpFile.
type DumpFinder interface {
	// IsDump reports a file that reads as a dump, though Open may refuse it by name.
	IsDump(path string) bool
}
