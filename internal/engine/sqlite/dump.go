package sqlite

import (
	"fmt"
	"strings"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

var _ engine.DumpRestorer = (*DB)(nil)

// dumpTraits are the sqlite3 shell's one format and the switch the dialog offers.
var dumpTraits = dbselectv1.DumpTraits_builder{
	Formats: []*dbselectv1.DumpFormat{
		dbselectv1.DumpFormat_builder{Id: proto.String("sql"), Label: proto.String("SQL (.dump)"), Extension: proto.String(".sql")}.Build(),
	},
	Switches: []*dbselectv1.DumpSwitch{
		dbselectv1.DumpSwitch_builder{
			Id:          proto.String("bail"),
			Label:       proto.String("Stop at the first error"),
			Description: proto.String("The restore stops at the first statement SQLite refuses; a dump of schema and data is one transaction, which then keeps nothing."),
			Restore:     proto.Bool(true),
			On:          proto.Bool(true),
		}.Build(),
	},
	Tables: proto.Bool(true),
}.Build()

func (*DB) ToolNames() []string {
	return []string{"sqlite3"}
}

// PlanDump runs the sqlite3 shell on the file, read only, its .dump, .dump --data-only, or .schema on its standard
// output: chosen tables with their indexes and triggers.
func (*DB) PlanDump(t engine.ToolTarget, d *dbselectv1.DumpDatabaseRequest) (engine.Invocation, error) {
	file, err := dumped(t.Params)
	if err != nil {
		return engine.Invocation{}, err
	}
	args, err := engine.ExtraArguments([]string{"-readonly", "-batch", "-bail"}, d.GetExtraArguments())
	if err != nil {
		return engine.Invocation{}, err
	}
	args = append(args, file)
	var patterns []string
	for _, table := range d.GetTables() {
		patterns = append(patterns, likePattern(table.GetName()))
	}
	switch d.GetContent() {
	case dbselectv1.DumpContent_DUMP_CONTENT_SCHEMA_ONLY:
		if len(patterns) == 0 {
			args = append(args, ".schema --nosys")
		}
		// .schema takes one pattern.
		for _, p := range patterns {
			args = append(args, ".schema --nosys "+p)
		}
	case dbselectv1.DumpContent_DUMP_CONTENT_DATA_ONLY:
		args = append(args, strings.Join(append([]string{".dump --data-only"}, patterns...), " "))
	default:
		args = append(args, strings.Join(append([]string{".dump"}, patterns...), " "))
		if len(patterns) > 0 {
			// .dump matches an index and a trigger by its own name, not its table's: they follow the tables.
			args = append(args, ".mode list", indexesOf(d.GetTables()))
		}
	}
	return engine.Invocation{Tool: "sqlite3", Args: args, Stdout: true}, nil
}

// indexesOf is the query that prints the statements of the tables' indexes and triggers, each ending in a semicolon.
func indexesOf(tables []*dbselectv1.TableName) string {
	names := make([]string, len(tables))
	for i, t := range tables {
		names[i] = engine.Literal(t.GetName())
	}
	return "SELECT sql || ';' FROM sqlite_schema WHERE type IN ('index', 'trigger') AND sql IS NOT NULL AND tbl_name COLLATE NOCASE IN (" +
		strings.Join(names, ", ") + ") ORDER BY type = 'trigger', name"
}

// dumped is the file a dump or a restore opens with this machine's sqlite3.
func dumped(p engine.Params) (string, error) {
	if p.SSH != nil {
		return "", fmt.Errorf("%w a dump or a restore of a file on a server: run sqlite3 there", engine.ErrUnsupported)
	}
	return path(p)
}

// PlanRestore runs the sqlite3 shell on the file, the dump read from its standard input.
func (*DB) PlanRestore(t engine.ToolTarget, r *dbselectv1.RestoreDatabaseRequest) (engine.Invocation, error) {
	file, err := dumped(t.Params)
	if err != nil {
		return engine.Invocation{}, err
	}
	args := []string{"-batch"}
	if engine.On(r.GetSwitches(), "bail") {
		args = append(args, "-bail")
	}
	if args, err = engine.ExtraArguments(args, r.GetExtraArguments()); err != nil {
		return engine.Invocation{}, err
	}
	return engine.Invocation{Tool: "sqlite3", Args: append(args, file), Stdin: true}, nil
}

// likePattern is a table's name as the shell's .dump and .schema match it, a LIKE pattern escaped by a backslash,
// quoted as its dot-commands read an argument in double quotes.
func likePattern(name string) string {
	like := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(name)
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(like) + `"`
}
