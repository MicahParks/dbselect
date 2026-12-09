package enginetest

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/nativetool"
)

// Tools is a locator that finds dev/tools first, where DBSELECT_TEST_TOOLS names it: the shims that run each
// database's own tools from its server's image, ahead of the PATH. A test that runs a tool skips without it.
func Tools(t *testing.T) nativetool.Locator {
	t.Helper()
	dir := os.Getenv("DBSELECT_TEST_TOOLS")
	if dir == "" {
		t.Skip("DBSELECT_TEST_TOOLS is not set: just test-db sets it to dev/tools")
	}
	return nativetool.Locator{Path: dir + string(os.PathListSeparator) + os.Getenv("PATH")}
}

// SecretsHeld fails the test where secret is in inv's arguments, which every process on the machine can read, and
// checks that each file a run of inv writes is 0600 and is gone after it, by running inv's files on a program that
// reads them.
func SecretsHeld(t *testing.T, inv engine.Invocation, secret string) {
	t.Helper()
	command := nativetool.CommandLine(inv.Tool, inv.Args)
	if secret != "" && strings.Contains(command, secret) {
		t.Errorf("The command line holds the secret: %s", command)
	}
	if len(inv.Files) == 0 || runtime.GOOS == "windows" {
		return
	}
	report := filepath.Join(t.TempDir(), "report")
	program := filepath.Join(t.TempDir(), "tool")
	inv.Args = nil
	for name := range inv.Files {
		inv.Args = append(inv.Args, "{"+name+"}")
	}
	script := "#!/bin/sh\nfor f in \"$@\"; do stat -c '%a %n' \"$f\" >> " + report + "; done\n"
	if err := os.WriteFile(program, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	inv.Tool, inv.Stdout, inv.Stdin = program, false, false
	if err := nativetool.Run(t.Context(), inv, nil, func(*dbselectv1.ToolRunEvent) {}); err != nil {
		t.Fatalf("Failed to run the planned files: %v", err)
	}
	lines, err := os.ReadFile(report)
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.Lines(strings.TrimSpace(string(lines))) {
		mode, path, _ := strings.Cut(strings.TrimSpace(line), " ")
		if mode != "600" {
			t.Errorf("The run's file %s is %s, want 600.", path, mode)
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("The run's file %s is left after it.", path)
		}
	}
}

// Dumps is a fixture an engine's suite dumps from its database by the engine's own tool and restores into another.
type Dumps struct {
	Driver engine.Driver
	// Source is the suite's database, where Fixture makes Tables in SourceSchema. Target is a database of the
	// suite's own, which the restore fills, or makes where Created: TargetSchema then holds Tables.
	Source, Target             string
	SourceSchema, TargetSchema string
	Fixture                    []string
	// Tables are the fixture's tables and the rows of each.
	Tables map[string]uint64
	// Dump and Restore are the run's requests, the suite filling in their file.
	Dump    *dbselectv1.DumpDatabaseRequest
	Restore *dbselectv1.RestoreDatabaseRequest
	// Created reports a target the restore makes, not there before it: Firebird's. A second restore into it is then
	// refused, and leaves it as it was.
	Created bool
	// Tunneled dumps once more through an SSH tunnel, a forwarded port the tool dials: in a test that is not
	// parallel, since the tunnel's server sets the process's SSH settings.
	Tunneled bool
}

// DumpRestore dumps the fixture by the engine's own tool, restores it into the target, and holds the target's
// tables to the fixture's: the same rows, and no difference a schema compare finds.
func DumpRestore(t *testing.T, d Dumps) {
	t.Helper()
	locator := Tools(t)
	ctx := t.Context()
	source := OpenURL(t, d.Driver, d.Source)
	ExecCommitted(t, source, d.Fixture...)
	traits := traitsOf(t, d.Driver, source.Info().Engine)
	for _, name := range source.(engine.DumpRestorer).ToolNames() {
		if !nativetool.Known(name) {
			t.Errorf("The engine names %s, which no locator finds.", name)
		}
	}
	job := nativetool.Job{
		Params:  engine.Params{URL: d.Source, ConnectTimeout: 10 * time.Second},
		Info:    source.Info(),
		Tools:   source.(engine.DumpRestorer),
		Traits:  traits,
		Locator: locator,
		L:       slog.New(slog.DiscardHandler),
	}
	dump := proto.CloneOf(d.Dump)
	format := traits.Dump.GetFormats()[0]
	for _, f := range traits.Dump.GetFormats() {
		if f.GetId() == dump.GetFormat() {
			format = f
		}
	}
	if traits.Dump.GetServerFile() {
		dump.SetPath("dbselect_dump_" + strings.ToLower(strings.ReplaceAll(t.Name(), "/", "_")) + format.GetExtension())
		dump.SetOverwrite(true)
	} else {
		dump.SetPath(filepath.Join(t.TempDir(), "fixture"+format.GetExtension()))
	}
	var events []*dbselectv1.ToolRunEvent
	done, err := job.Dump(ctx, dump, func(e *dbselectv1.ToolRunEvent) { events = append(events, e) })
	if err != nil {
		t.Fatalf("Failed to dump: %v\n%s", err, outputs(events))
	}
	if done.Command == "" || !events[0].HasCommand() || !events[len(events)-1].HasEnd() {
		t.Errorf("The dump's events do not begin with its command and end with its end: %v", events)
	}
	restore := proto.CloneOf(d.Restore)
	if traits.Dump.GetServerFile() {
		if done.ServerFile != "DATA_PUMP_DIR:"+dump.GetPath() {
			t.Errorf("The dump's server file is %q.", done.ServerFile)
		}
		restore.SetPath(dump.GetPath())
	} else {
		info, err := os.Stat(done.File)
		if err != nil || uint64(info.Size()) != done.Bytes || done.Bytes == 0 {
			t.Fatalf("The dump's file %s: %v, %d bytes reported.", done.File, err, done.Bytes)
		}
		if matches, _ := filepath.Glob(filepath.Join(filepath.Dir(done.File), "*.part*")); len(matches) > 0 {
			t.Errorf("The dump left %v.", matches)
		}
		restore.SetPath(done.File)
	}

	if d.Tunneled {
		tunneled(t, d, job, dump)
	}

	// A restore that makes a new database runs from the open one, the source; else from the target.
	var target engine.DB
	if !d.Created {
		target = OpenURL(t, d.Driver, d.Target)
		job.Params = engine.Params{URL: d.Target, ConnectTimeout: 10 * time.Second}
		job.Info, job.Tools = target.Info(), target.(engine.DumpRestorer)
	}
	events = nil
	if _, err := job.Restore(ctx, restore, func(e *dbselectv1.ToolRunEvent) { events = append(events, e) }); err != nil {
		t.Fatalf("Failed to restore: %v\n%s", err, outputs(events))
	}
	if d.Created {
		target = OpenURL(t, d.Driver, d.Target)
	}
	counted(t, target, d)
	compared(t, source, target, d)
	if d.Created {
		if _, err := job.Restore(ctx, restore, func(*dbselectv1.ToolRunEvent) {}); err == nil {
			t.Error("A second restore into the database the first made ran: it should never replace one.")
		}
		counted(t, target, d)
	}
}

// counted holds the restored tables' rows to the fixture's.
func counted(t *testing.T, target engine.DB, d Dumps) {
	t.Helper()
	for name, rows := range d.Tables {
		got, err := target.Count(t.Context(), d.TargetSchema, name, nil, "")
		if err != nil || got != rows {
			t.Errorf("The restored %s holds %d rows (%v), want %d.", name, got, err, rows)
		}
	}
}

// tunneled dumps again through an SSH tunnel of the test's own, which forwards a port for the tool.
func tunneled(t *testing.T, d Dumps, job nativetool.Job, dump *dbselectv1.DumpDatabaseRequest) {
	t.Helper()
	tunnels, ssh, server := Tunnel(t)
	tunnel, err := tunnels.Acquire(t.Context(), *ssh)
	if err != nil {
		t.Fatal(err)
	}
	defer tunnel.Close()
	job.Params.SSH, job.Tunnel = ssh, tunnel
	dump = proto.CloneOf(dump)
	dump.SetPath(filepath.Join(t.TempDir(), "tunneled"+filepath.Ext(dump.GetPath())))
	before := server.Forwards()
	done, err := job.Dump(t.Context(), dump, func(*dbselectv1.ToolRunEvent) {})
	if err != nil {
		t.Fatalf("Failed to dump through the SSH tunnel: %v", err)
	}
	if done.Bytes == 0 || server.Forwards() == before {
		t.Errorf("The dump through the tunnel wrote %d bytes and forwarded %d connections.", done.Bytes, server.Forwards()-before)
	}
}

// compared holds the target's fixture tables to the source's by a schema compare, as the engine's planners know
// it where they make a compare's changes.
func compared(t *testing.T, source, target engine.DB, d Dumps) {
	t.Helper()
	var comparison engine.Comparison
	if comparer, ok := source.(engine.SchemaComparer); ok {
		comparison = comparer.Comparison()
	}
	ctx := context.WithoutCancel(t.Context())
	read := func(db engine.DB, schema string) *engine.SchemaSnapshot {
		s, err := engine.ReadSchema(ctx, db, schema)
		if err != nil {
			t.Fatalf("Failed to read %s: %v", schema, err)
		}
		s.Relations = slices.DeleteFunc(s.Relations, func(r *dbselectv1.RelationDetails) bool {
			_, fixture := d.Tables[r.GetName()]
			return !fixture
		})
		s.Sequences = nil
		return s
	}
	from, to := read(source, d.SourceSchema), read(target, d.TargetSchema)
	if len(to.Relations) != len(d.Tables) {
		t.Errorf("The restored schema holds %d of the fixture's %d tables.", len(to.Relations), len(d.Tables))
	}
	for _, diff := range engine.Compare(from, to, comparison) {
		t.Errorf("The restored schema differs: %v", diff)
	}
}

func traitsOf(t *testing.T, driver engine.Driver, e dbselectv1.Engine) engine.Traits {
	t.Helper()
	for _, traits := range driver.Traits() {
		if traits.Engine == e {
			return traits
		}
	}
	t.Fatalf("The driver has no traits of %s.", e)
	return engine.Traits{}
}

func outputs(events []*dbselectv1.ToolRunEvent) string {
	var lines []string
	for _, e := range events {
		switch {
		case e.HasCommand():
			lines = append(lines, "$ "+e.GetCommand())
		case e.HasOutput():
			lines = append(lines, e.GetOutput())
		}
	}
	return strings.Join(lines, "\n")
}
