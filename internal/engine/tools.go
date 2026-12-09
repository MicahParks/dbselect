package engine

import dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"

// ToolTarget is what a database's own tool is given to reach it: the saved connection's parameters, with its
// secret, and the address to dial, the SSH tunnel's loopback port where there is one.
type ToolTarget struct {
	Params        Params
	Addr          string
	ServerVersion string
}

// Invocation is one run of a database's own tool. Args never hold a secret: Env does, or a file of Files.
type Invocation struct {
	Tool string
	Args []string
	Env  []string
	// Files are written 0600 before the run and deleted after it; an argument "{name}" is replaced by its path.
	Files map[string]string
	// Stdout reports a dump the tool writes to its stdout, which the app writes to the file; Stdin a restore read
	// from its stdin.
	Stdout     bool
	Stdin      bool
	ServerFile string
}

// DumpRestorer runs the engine's own dump and restore tools: CAPABILITY_DUMP_RESTORE.
type DumpRestorer interface {
	PlanDump(t ToolTarget, d *dbselectv1.DumpDatabaseRequest) (Invocation, error)
	PlanRestore(t ToolTarget, r *dbselectv1.RestoreDatabaseRequest) (Invocation, error)
	// ToolNames are the tools a dump and a restore may run, for ListDatabaseTools.
	ToolNames() []string
}
