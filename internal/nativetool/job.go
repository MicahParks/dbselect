package nativetool

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/sshtunnel"
)

var (
	// ErrInvalid is a request no tool could run: a format or a switch the engine lacks, a path not a full one.
	ErrInvalid = errors.New("the dump or restore is not valid")
	// ErrExists is a dump to a file that exists, which is never overwritten unless the OS's save dialog asked.
	ErrExists = errors.New("the file already exists")
)

// Refused is a dump or a restore the engine cannot run with its tool, as the connection is set up: its reason
// says what to change.
type Refused struct{ Reason string }

func (r *Refused) Error() string { return r.Reason }

// Job is one dump or restore of an open database by its engine's own tool.
type Job struct {
	// Params are the saved connection's, its secret resolved: what the tool signs in with.
	Params engine.Params
	// Info is the open database's: its server's address and version, the session's read-only.
	Info   engine.Info
	Tools  engine.DumpRestorer
	Traits engine.Traits
	// Tunnel is the open database's SSH login, which a run forwards a loopback port over: TunnelOf's.
	Tunnel  *sshtunnel.Tunnel
	Locator Locator
	L       *slog.Logger
}

// Done is a run that ended with exit code 0.
type Done struct {
	// File is the dump's file on this machine, empty for one on the server.
	File       string
	ServerFile string
	Bytes      uint64
	Command    string
}

// Dump runs the engine's dump tool as req asks, sending its events. A dump to a file on this machine writes
// <path>.part, or <name>.part<extension> where the tool writes the file itself, and renames it to path once the
// tool has ended well; a dump that fails or is cancelled leaves no file. A path that exists is refused unless req
// overwrites.
func (j Job) Dump(ctx context.Context, req *dbselectv1.DumpDatabaseRequest, events func(*dbselectv1.ToolRunEvent)) (Done, error) {
	dump := j.Traits.Dump
	if dump == nil {
		return Done{}, &Refused{Reason: "this database has no dump tool dbSelect runs"}
	}
	format, err := chooseFormat(dump, req.GetFormat())
	if err != nil {
		return Done{}, err
	}
	if err := checkSwitches(dump, req.GetSwitches(), false); err != nil {
		return Done{}, err
	}
	if (len(req.GetSchemas()) > 0 && !dump.GetSchemas()) || (len(req.GetTables()) > 0 && !dump.GetTables()) {
		return Done{}, fmt.Errorf("%w: %s dumps the whole database alone", ErrInvalid, j.Traits.Name)
	}
	req = proto.CloneOf(req)
	req.SetFormat(format.GetId())
	final := ""
	if dump.GetServerFile() {
		name, err := serverFileName(req.GetPath(), format.GetExtension())
		if err != nil {
			return Done{}, err
		}
		req.SetPath(name)
	} else {
		if final, err = fullPath(req.GetPath()); err != nil {
			return Done{}, err
		}
		if _, err := os.Stat(final); err == nil && !req.GetOverwrite() {
			return Done{}, fmt.Errorf("%w: %s", ErrExists, final)
		}
		req.SetPath(final)
	}

	target, stop, err := j.target(ctx)
	if err != nil {
		return Done{}, err
	}
	defer stop()
	inv, err := j.Tools.PlanDump(target, req)
	if err != nil {
		return Done{}, &Refused{Reason: err.Error()}
	}
	if dump.GetServerFile() {
		return j.run(ctx, inv, nil, "dump", events)
	}
	part := final + ".part"
	if !inv.Stdout {
		// A tool that writes the file itself may want it to end in its extension: sqlpackage's .bacpac.
		ext := filepath.Ext(final)
		part = strings.TrimSuffix(final, ext) + ".part" + ext
		req.SetPath(part)
		if inv, err = j.Tools.PlanDump(target, req); err != nil {
			return Done{}, &Refused{Reason: err.Error()}
		}
	}
	file, finish, err := create(final, part, req.GetOverwrite())
	if err != nil {
		return Done{}, err
	}
	defer func() { _ = finish(false) }()
	done, err := j.run(ctx, inv, file, "dump", events)
	if err != nil {
		return Done{}, err
	}
	if err := finish(true); err != nil {
		return Done{}, err
	}
	done.File = final
	return done, nil
}

// Restore runs the engine's restore tool on the file req names, sending its events: into the open database, or
// into the new database req names where the engine's restore makes one. A session held read-only is refused.
func (j Job) Restore(ctx context.Context, req *dbselectv1.RestoreDatabaseRequest, events func(*dbselectv1.ToolRunEvent)) (Done, error) {
	dump := j.Traits.Dump
	if dump == nil {
		return Done{}, &Refused{Reason: "this database has no restore tool dbSelect runs"}
	}
	if j.Info.ReadOnly || j.Params.ReadOnly {
		return Done{}, &Refused{Reason: "this session is read-only, and a restore writes: connect without Read-only to restore"}
	}
	if err := checkSwitches(dump, req.GetSwitches(), true); err != nil {
		return Done{}, err
	}
	switch target := strings.TrimSpace(req.GetTargetDatabase()); {
	case dump.GetRestoreNewDatabase() && target == "":
		return Done{}, fmt.Errorf("%w: %s restores into a new database: name its path or alias on the server", ErrInvalid, j.Traits.Name)
	case !dump.GetRestoreNewDatabase() && target != "":
		return Done{}, fmt.Errorf("%w: %s restores into the open database, and takes no other", ErrInvalid, j.Traits.Name)
	}
	req = proto.CloneOf(req)
	var file *os.File
	if dump.GetServerFile() {
		name, err := serverFileName(req.GetPath(), "")
		if err != nil {
			return Done{}, err
		}
		req.SetPath(name)
	} else {
		path, err := fullPath(req.GetPath())
		if err != nil {
			return Done{}, err
		}
		if file, err = os.Open(path); err != nil {
			return Done{}, fmt.Errorf("%w: %w", ErrInvalid, err)
		}
		defer func() { _ = file.Close() }()
		if info, err := file.Stat(); err != nil || !info.Mode().IsRegular() {
			return Done{}, fmt.Errorf("%w: %s is not a file", ErrInvalid, path)
		}
		req.SetPath(path)
	}
	if req.GetFormat() == "" && file != nil {
		req.SetFormat(sniff(file, dump))
	}
	format, err := chooseFormat(dump, req.GetFormat())
	if err != nil {
		return Done{}, err
	}
	req.SetFormat(format.GetId())

	target, stop, err := j.target(ctx)
	if err != nil {
		return Done{}, err
	}
	defer stop()
	inv, err := j.Tools.PlanRestore(target, req)
	if err != nil {
		return Done{}, &Refused{Reason: err.Error()}
	}
	if !inv.Stdin {
		file = nil
	}
	return j.run(ctx, inv, file, "restore", events)
}

// target is how the tool reaches the server, as the open database does: through a loopback port forwarded over
// its SSH login, else at the server's own address.
func (j Job) target(ctx context.Context) (engine.ToolTarget, func(), error) {
	t := engine.ToolTarget{Params: j.Params, ServerVersion: j.Info.ServerVersion}
	if j.Info.Host != "" {
		t.Addr = net.JoinHostPort(j.Info.Host, strconv.Itoa(int(j.Info.Port)))
	}
	if j.Tunnel == nil || t.Addr == "" {
		t.Params.SSH = nil
		return t, func() {}, nil
	}
	if t.Params.SSH == nil {
		t.Params.SSH = &sshtunnel.Params{Host: j.Info.SSHHost}
	}
	local, stop, err := j.Tunnel.Forward(ctx, t.Addr)
	if err != nil {
		return t, nil, fmt.Errorf("failed to forward a port over the SSH tunnel: %w", err)
	}
	t.Addr = local
	return t, stop, nil
}

// Tunneled is an open database reached through an SSH login.
type Tunneled interface {
	SSHTunnel() *sshtunnel.Tunnel
}

// TunnelOf is the SSH login db is reached through, nil where it is reached directly.
func TunnelOf(db engine.DB) *sshtunnel.Tunnel {
	if t, ok := db.(Tunneled); ok {
		return t.SSHTunnel()
	}
	return nil
}

// run picks the newest copy of the tool that fits the server and runs the invocation on it.
func (j Job) run(ctx context.Context, inv engine.Invocation, file *os.File, what string, events func(*dbselectv1.ToolRunEvent)) (Done, error) {
	found, err := j.Locator.Pick(ctx, inv.Tool, j.Info.Engine, j.Info.ServerVersion)
	if err != nil {
		return Done{}, err
	}
	name := inv.Tool
	inv.Tool = found.Path
	var done Done
	err = Run(ctx, inv, file, func(e *dbselectv1.ToolRunEvent) {
		switch {
		case e.HasCommand():
			done.Command = e.GetCommand()
		case e.HasEnd():
			done.Bytes = e.GetEnd().GetBytes()
			done.ServerFile = e.GetEnd().GetServerFile()
		}
		events(e)
	})
	j.L.InfoContext(ctx, "database tool ran",
		"what", what,
		"tool", name,
		"version", found.Version,
		"engine", j.Info.Engine.String(),
		"bytes", done.Bytes,
		"error", errorText(err),
	)
	return done, err
}

func errorText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// create opens part for the dump to write, refusing a final path that exists unless overwrite. Without overwrite,
// final is claimed by an empty file of its own first, so nothing else takes the name while the dump runs. finish
// renames part over final when the dump ended well, else removes what create made; it does the one or the other
// once.
func create(final, part string, overwrite bool) (*os.File, func(bool) error, error) {
	if dir, err := os.Stat(filepath.Dir(final)); err != nil || !dir.IsDir() {
		return nil, nil, fmt.Errorf("%w: the folder of %s does not exist", ErrInvalid, final)
	}
	claimed := false
	if !overwrite {
		f, err := os.OpenFile(final, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, os.ErrExist) {
			return nil, nil, fmt.Errorf("%w: %s", ErrExists, final)
		}
		if err != nil {
			return nil, nil, fmt.Errorf("failed to create %s: %w", final, err)
		}
		_ = f.Close()
		claimed = true
	}
	file, err := os.OpenFile(part, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		if claimed {
			_ = os.Remove(final)
		}
		return nil, nil, fmt.Errorf("failed to create %s: %w", part, err)
	}
	finished := false
	finish := func(ok bool) error {
		if finished {
			return nil
		}
		finished = true
		syncErr := file.Sync()
		closeErr := file.Close()
		if ok && syncErr == nil && closeErr == nil {
			if err := os.Rename(part, final); err == nil {
				return nil
			} else {
				syncErr = err
			}
		}
		_ = os.Remove(part)
		if claimed {
			_ = os.Remove(final)
		}
		return errors.Join(syncErr, closeErr)
	}
	return file, finish, nil
}

// fullPath is path cleaned, refused where it is not a full one: a relative path would be the app's working
// directory's, which the customer never chose.
func fullPath(path string) (string, error) {
	if path == "" || !filepath.IsAbs(path) {
		return "", fmt.Errorf("%w: the file must be named by its full path, not %q", ErrInvalid, path)
	}
	return filepath.Clean(path), nil
}

// serverFileName is a file's name in the server's dump directory, with ext where it has no extension: a base name
// alone.
func serverFileName(name, ext string) (string, error) {
	if err := BaseName(name); err != nil {
		return "", err
	}
	if ext != "" && filepath.Ext(name) == "" {
		name += ext
	}
	return name, nil
}

// BaseName refuses a file name that is not one: empty, with a separator, or a dot or two alone.
func BaseName(name string) error {
	switch {
	case strings.TrimSpace(name) == "":
		return fmt.Errorf("%w: the file needs a name", ErrInvalid)
	case strings.ContainsAny(name, `/\:`) || strings.ContainsRune(name, 0) || name == "." || name == ".." || strings.Contains(name, ".."):
		return fmt.Errorf("%w: %q is not a file name alone: no folder, no separator, and no ..", ErrInvalid, name)
	}
	return nil
}

// chooseFormat is the format id names, the engine's first where id is empty.
func chooseFormat(dump *dbselectv1.DumpTraits, id string) (*dbselectv1.DumpFormat, error) {
	formats := dump.GetFormats()
	if len(formats) == 0 {
		return nil, &Refused{Reason: "this database's tool names no format"}
	}
	if id == "" {
		return formats[0], nil
	}
	i := slices.IndexFunc(formats, func(f *dbselectv1.DumpFormat) bool { return f.GetId() == id })
	if i < 0 {
		return nil, fmt.Errorf("%w: the format %q is not one of this database's", ErrInvalid, id)
	}
	return formats[i], nil
}

// checkSwitches refuses a switch id the engine does not declare for a dump, or for a restore.
func checkSwitches(dump *dbselectv1.DumpTraits, ids []string, restore bool) error {
	for _, id := range ids {
		if !slices.ContainsFunc(dump.GetSwitches(), func(s *dbselectv1.DumpSwitch) bool { return s.GetId() == id && s.GetRestore() == restore }) {
			return fmt.Errorf("%w: the switch %q is not one of this database's", ErrInvalid, id)
		}
	}
	return nil
}

// magic are the first bytes of the formats a restore tells apart by them, by format id: PostgreSQL's custom
// archive and MongoDB's gzipped archive.
var magic = map[string][]byte{
	"custom": []byte("PGDMP"),
	"gzip":   {0x1f, 0x8b},
}

// sniff is the format whose first bytes the file starts with, else the engine's first whose bytes are not known.
func sniff(file *os.File, dump *dbselectv1.DumpTraits) string {
	head := make([]byte, 8)
	n, _ := file.ReadAt(head, 0)
	fallback := ""
	for _, f := range dump.GetFormats() {
		m, ok := magic[f.GetId()]
		switch {
		case ok && n >= len(m) && string(head[:len(m)]) == string(m):
			return f.GetId()
		case !ok && fallback == "":
			fallback = f.GetId()
		}
	}
	return fallback
}
