package engine

import "context"

// Partitioned is an engine that lists a table's partitions as tables of their own, whose rows are the table's too.
type Partitioned interface {
	// Partitions are a schema's, by name, with the table each belongs to in the end, which may be in another schema.
	Partitions(ctx context.Context, schema string) (map[string]PartitionOf, error)
}

// PartitionOf is a partitioned table, and what its rows are divided by.
type PartitionOf struct{ Schema, Table, Key string }

// PartitionsOf are a schema's partitions, none for an engine that lists none.
func PartitionsOf(ctx context.Context, db any, schema string) (map[string]PartitionOf, error) {
	if p, ok := db.(Partitioned); ok {
		return p.Partitions(ctx, schema)
	}
	return nil, nil
}
