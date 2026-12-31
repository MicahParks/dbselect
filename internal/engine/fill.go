package engine

import "context"

// Filler is an engine that adds made-up rows to the tables of a schema in one transaction.
type Filler interface {
	Converter
	// FillWriter opens the transaction. Every constraint and trigger stays on in it.
	FillWriter(ctx context.Context) (FillWriter, error)
	// FillRules reads what a fill must know of a schema's keys beyond its tables' own facts.
	FillRules(ctx context.Context, schema string) (FillRules, error)
}

// FillWriter is a DataWriter that takes many rows of a table at once.
type FillWriter interface {
	DataWriter
	// FillTable opens a load of rows into columns of a table, which its triggers and constraints see as they do an
	// insert. No other statement runs until the load has ended.
	FillTable(ctx context.Context, schema, name string, columns []DataColumn) (RowLoad, error)
}

// RowLoad is a load inside a transaction. A row holds what a BulkLoad's does.
type RowLoad interface {
	// Load writes the rows, which it does not keep past its return.
	Load(ctx context.Context, rows [][][]byte) error
	// End writes what waits.
	End(ctx context.Context) error
	// Stop ends a load that failed, whose transaction is then only good for a rollback. It does nothing after End.
	Stop()
}

// FillRules are how an engine holds a schema's keys.
type FillRules struct {
	// Defer is the statement that puts the checks of foreign keys off to the commit, empty where the engine has none,
	// and Deferrable reports a table's key it does so for.
	Defer      string
	Deferrable func(table, key string) bool
	// OneNull is a unique key that holds NULL once, as SQL Server's does.
	OneNull bool
	// Young is ConvertTarget's.
	Young func(err error) bool
}

// DeferrableKeys reports the keys listed, each as its table and its name.
func DeferrableKeys(keys map[[2]string]bool) func(table, key string) bool {
	return func(table, key string) bool { return keys[[2]string{table, key}] }
}
