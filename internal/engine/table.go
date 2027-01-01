package engine

import (
	"cmp"
	"slices"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// Feature is a row of the docs' capability table: a capability, a fact of the traits, or the core.
type Feature struct {
	ID    string
	Group string
	Label string
	// Capability is the row's capability, unspecified for a row derived from the traits or of the core.
	Capability dbselectv1.Capability
	// Core is a row every engine has.
	Core bool
	// derive is a row's level and note from an engine's traits.
	derive func(Traits) (dbselectv1.Support, string)
}

const aFile = "a file on the app's machine"

// Features are the table's rows in its order, every capability among them once.
var Features = []Feature{
	{ID: "file", Group: "Connect", Label: "A database file on the app's machine", derive: func(t Traits) (dbselectv1.Support, string) {
		if t.File {
			return dbselectv1.Support_SUPPORT_FULL, ""
		}
		return dbselectv1.Support_SUPPORT_NOT_APPLICABLE, "a database server"
	}},
	{ID: "ssh", Group: "Connect", Label: "SSH tunnel", derive: func(t Traits) (dbselectv1.Support, string) {
		if t.File {
			return dbselectv1.Support_SUPPORT_NOT_APPLICABLE, aFile
		}
		return dbselectv1.Support_SUPPORT_FULL, "through the SSH agent"
	}},
	{ID: "tls", Group: "Connect", Label: "TLS", derive: func(t Traits) (dbselectv1.Support, string) {
		switch {
		case t.File:
			return dbselectv1.Support_SUPPORT_NOT_APPLICABLE, aFile
		case len(t.TLSModes) > 0:
			return dbselectv1.Support_SUPPORT_FULL, t.TLSNote
		}
		return dbselectv1.Support_SUPPORT_NONE, ""
	}},
	{ID: "read_only_session", Group: "Connect", Label: "A read-only session the database enforces", Capability: dbselectv1.Capability_CAPABILITY_READ_ONLY_SESSION},
	{ID: "other_databases", Group: "Connect", Label: "Switch to another database on the server", Capability: dbselectv1.Capability_CAPABILITY_OTHER_DATABASES},
	{ID: "catalog", Group: "Browse", Label: "Schemas, tables, views, and their structure", Core: true},
	{ID: "browse", Group: "Browse", Label: "Rows, filtered, sorted, and counted", Core: true},
	{ID: "sql_editor", Group: "Query", Label: "SQL editor with completion", Core: true},
	{ID: "format", Group: "Query", Label: "Format SQL", derive: func(t Traits) (dbselectv1.Support, string) {
		if t.FormatDialect != "" {
			return dbselectv1.Support_SUPPORT_FULL, ""
		}
		return dbselectv1.Support_SUPPORT_NONE, ""
	}},
	{ID: "query_parameters", Group: "Query", Label: "Ask for a query's :name values and bind them", Capability: dbselectv1.Capability_CAPABILITY_QUERY_PARAMETERS},
	{ID: "run_on_many", Group: "Query", Label: "One statement on many databases, in one grid", Capability: dbselectv1.Capability_CAPABILITY_RUN_ON_MANY},
	{ID: "transactions", Group: "Query", Label: "A query tab's transaction, with Commit and Rollback", Capability: dbselectv1.Capability_CAPABILITY_TRANSACTIONS},
	{ID: "explain", Group: "Query", Label: "Query plan as a tree", Capability: dbselectv1.Capability_CAPABILITY_EXPLAIN},
	{ID: "charts", Group: "Query", Label: "Charts of any result", Core: true},
	{ID: "edit", Group: "Data", Label: "Edit rows, staged and committed together", Capability: dbselectv1.Capability_CAPABILITY_EDIT},
	{ID: "cascade_delete", Group: "Data", Label: "Delete a row with the rows that reference it", Capability: dbselectv1.Capability_CAPABILITY_CASCADE_DELETE},
	{ID: "import", Group: "Data", Label: "Import CSV and JSON, all rows or none", Capability: dbselectv1.Capability_CAPABILITY_IMPORT},
	{ID: "dump_restore", Group: "Data", Label: "Dump and restore through the database's own tools", Capability: dbselectv1.Capability_CAPABILITY_DUMP_RESTORE},
	{ID: "data_compare", Group: "Data", Label: "Compare two databases' rows and sync them", Capability: dbselectv1.Capability_CAPABILITY_DATA_COMPARE},
	{ID: "convert", Group: "Data", Label: "Convert a schema's tables and rows to another engine", Capability: dbselectv1.Capability_CAPABILITY_CONVERT},
	{ID: "test_data", Group: "Data", Label: "Fill tables with made-up rows, all of them or none", Capability: dbselectv1.Capability_CAPABILITY_TEST_DATA},
	{ID: "create_table", Group: "Structure", Label: "Create a table", Capability: dbselectv1.Capability_CAPABILITY_CREATE_TABLE},
	{ID: "alter_table", Group: "Structure", Label: "Change a table's columns, and drop an index", Capability: dbselectv1.Capability_CAPABILITY_ALTER_TABLE},
	{ID: "rename_table", Group: "Structure", Label: "Rename a table", Capability: dbselectv1.Capability_CAPABILITY_RENAME_TABLE},
	{ID: "alter_column", Group: "Structure", Label: "Change a column's type, NULL, and default in place", Capability: dbselectv1.Capability_CAPABILITY_ALTER_COLUMN},
	{ID: "alter_keys", Group: "Structure", Label: "Add and drop primary and unique keys", Capability: dbselectv1.Capability_CAPABILITY_ALTER_KEYS},
	{ID: "alter_foreign_keys", Group: "Structure", Label: "Add and drop foreign keys", Capability: dbselectv1.Capability_CAPABILITY_ALTER_FOREIGN_KEYS},
	{ID: "alter_checks", Group: "Structure", Label: "Add and drop checks", Capability: dbselectv1.Capability_CAPABILITY_ALTER_CHECKS},
	{ID: "create_index", Group: "Structure", Label: "Add an index", Capability: dbselectv1.Capability_CAPABILITY_CREATE_INDEX},
	{ID: "transactional_ddl", Group: "Structure", Label: "Structure changes applied whole or not at all", Capability: dbselectv1.Capability_CAPABILITY_TRANSACTIONAL_DDL},
	{ID: "drop_table", Group: "Structure", Label: "Drop a table", Capability: dbselectv1.Capability_CAPABILITY_DROP_TABLE},
	{ID: "alter_comments", Group: "Structure", Label: "Set a table's, a view's, and a column's comment", Capability: dbselectv1.Capability_CAPABILITY_ALTER_COMMENTS},
	{ID: "alter_views", Group: "Structure", Label: "Change a view's query", Capability: dbselectv1.Capability_CAPABILITY_ALTER_VIEWS},
	{ID: "alter_triggers", Group: "Structure", Label: "Add, change, and drop triggers", Capability: dbselectv1.Capability_CAPABILITY_ALTER_TRIGGERS},
	{ID: "disable_triggers", Group: "Structure", Label: "Disable and enable a trigger", Capability: dbselectv1.Capability_CAPABILITY_DISABLE_TRIGGERS},
	{ID: "alter_sequences", Group: "Structure", Label: "Change a sequence's settings and next value", Capability: dbselectv1.Capability_CAPABILITY_ALTER_SEQUENCES},
	{ID: "routines", Group: "Structure", Label: "Open a function's or a procedure's source", Capability: dbselectv1.Capability_CAPABILITY_ROUTINES},
	{ID: "run_routines", Group: "Structure", Label: "Run a function or a procedure from a form", Capability: dbselectv1.Capability_CAPABILITY_RUN_ROUTINES},
	{ID: "alter_routines", Group: "Structure", Label: "Change a function's or a procedure's source", Capability: dbselectv1.Capability_CAPABILITY_ALTER_ROUTINES},
	{ID: "debug_routines", Group: "Structure", Label: "Step through a function or a procedure, with breakpoints and its variables", Capability: dbselectv1.Capability_CAPABILITY_DEBUG_ROUTINES},
	{ID: "dependencies", Group: "Structure", Label: "What uses a table, a column, a view, or a routine, and what a drop does to it", Capability: dbselectv1.Capability_CAPABILITY_DEPENDENCIES},
	{ID: "er_diagram", Group: "Structure", Label: "An ER diagram of a schema", Capability: dbselectv1.Capability_CAPABILITY_ER_DIAGRAM},
	{ID: "schema_document", Group: "Structure", Label: "Document schemas as an HTML page or Markdown", Capability: dbselectv1.Capability_CAPABILITY_SCHEMA_DOCUMENT},
	{ID: "schema_compare", Group: "Structure", Label: "Compare two schemas and apply the difference", Capability: dbselectv1.Capability_CAPABILITY_SCHEMA_COMPARE},
	{ID: "change_impact", Group: "Structure", Label: "Say what a structure change locks and rewrites before it is applied", Capability: dbselectv1.Capability_CAPABILITY_CHANGE_IMPACT},
	{ID: "activity", Group: "Server", Label: "Server activity", Capability: dbselectv1.Capability_CAPABILITY_ACTIVITY},
	{ID: "lock_waits", Group: "Server", Label: "Which session blocks which", Capability: dbselectv1.Capability_CAPABILITY_LOCK_WAITS},
	{ID: "index_report", Group: "Server", Label: "A report of unused and duplicate indexes, foreign keys without one, the slowest queries, and indexes to try for them", Capability: dbselectv1.Capability_CAPABILITY_INDEX_REPORT},
	{ID: "cancel_query", Group: "Server", Label: "Cancel another session's statement", Capability: dbselectv1.Capability_CAPABILITY_CANCEL_QUERY},
	{ID: "terminate_session", Group: "Server", Label: "End another session", Capability: dbselectv1.Capability_CAPABILITY_TERMINATE_SESSION},
	{ID: "server_jobs", Group: "Server", Label: "The server's scheduled jobs and their history, each enabled and disabled", Capability: dbselectv1.Capability_CAPABILITY_SERVER_JOBS},
	{ID: "run_server_job", Group: "Server", Label: "Run a scheduled job now", Capability: dbselectv1.Capability_CAPABILITY_RUN_SERVER_JOB},
	{ID: "ai_client", Group: "AI", Label: "AI clients over MCP: structure, SQL, and charts", Core: true},
	{ID: "ai_read_only", Group: "AI", Label: "Read-only AI access the database enforces", Capability: dbselectv1.Capability_CAPABILITY_AI_READ_ONLY},
	{ID: "read_only_login", Group: "AI", Label: "A script that makes a login AI clients read through", Capability: dbselectv1.Capability_CAPABILITY_READ_ONLY_LOGIN},
}

// CapabilityTable is docs/capabilities.json: features by engines.
type CapabilityTable struct {
	Features []TableFeature `json:"features"`
	Engines  []TableEngine  `json:"engines"`
	// Support is each engine's cell for each feature, by their ids.
	Support map[string]map[string]TableCell `json:"support"`
}

type TableFeature struct {
	ID    string `json:"id"`
	Group string `json:"group"`
	Label string `json:"label"`
	Core  bool   `json:"core"`
}

type TableEngine struct {
	// ID is the config file's word for the engine.
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Rank     int      `json:"rank"`
	Versions []string `json:"versions"`
}

type TableCell struct {
	// Level is full, partial, none, or not_applicable.
	Level string `json:"level"`
	Note  string `json:"note,omitempty"`
}

// Table is the capability table of the engines traits describe, in the Engine enum's order.
func Table(traits []Traits) CapabilityTable {
	traits = slices.SortedFunc(slices.Values(traits), func(a, b Traits) int { return cmp.Compare(a.Engine, b.Engine) })
	traits = slices.DeleteFunc(traits, func(t Traits) bool { return t.Files || t.FilePassword })
	table := CapabilityTable{Support: make(map[string]map[string]TableCell, len(traits))}
	for _, f := range Features {
		table.Features = append(table.Features, TableFeature{ID: f.ID, Group: f.Group, Label: f.Label, Core: f.Core})
	}
	for _, t := range traits {
		id := Name(t.Engine)
		table.Engines = append(table.Engines, TableEngine{ID: id, Name: t.Name, Rank: t.Rank, Versions: t.Versions})
		cells := make(map[string]TableCell, len(Features))
		for _, f := range Features {
			cells[f.ID] = tableCell(f, t)
		}
		table.Support[id] = cells
	}
	return table
}

func tableCell(f Feature, t Traits) TableCell {
	level, note := dbselectv1.Support_SUPPORT_FULL, ""
	switch {
	case f.derive != nil:
		level, note = f.derive(t)
	case f.Capability != dbselectv1.Capability_CAPABILITY_UNSPECIFIED:
		s := declared(t, f.Capability)
		level, note = s.Level, s.Note
	}
	return TableCell{Level: strings.ToLower(strings.TrimPrefix(level.String(), "SUPPORT_")), Note: note}
}
