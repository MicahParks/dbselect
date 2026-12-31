package engine

import "context"

// BulkLoader is an engine that writes many rows of one table the fastest way its protocol has.
type BulkLoader interface {
	// BulkLoad opens a load of rows into columns of a table, on a connection of its own.
	BulkLoad(ctx context.Context, schema, name string, columns []DataColumn) (BulkLoad, error)
}

// BulkLoad is one load. A row holds a value for each column, as a sync's insert is given it: NULL as nil, a
// KindBytes as its bytes, any other kind as its text.
type BulkLoad interface {
	// Load writes the rows, which it does not keep past its return. It may commit as it goes, so a load that fails
	// may leave rows: its table is the caller's to empty or to drop.
	Load(ctx context.Context, rows [][][]byte) error
	// Commit ends the load and keeps every row.
	Commit(ctx context.Context) error
	// Rollback ends the load. It does nothing after Commit.
	Rollback()
}
