package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"reflect"
	"slices"
	"sync"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/gen/dbselect/v1/dbselectv1connect"
	"github.com/MicahParks/dbselect/internal/chart"
	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/license"
	"github.com/MicahParks/dbselect/internal/secret"
)

// ConfigService edits the config file: saved connections, settings, and the file's export and import.
type ConfigService struct {
	store      *config.Store
	secrets    secret.Store
	reopen     func(name string)
	licenses   *license.Store
	charts     *chart.Store
	drivers    engine.Drivers
	mcpCommand []string
	mcpStatus  MCPStatus
	l          *slog.Logger
	// saving lets one save at a time change the keyring and the file: a save that fails puts back the secrets it
	// found, which are then no other save's.
	saving sync.Mutex
}

// MCPStatus is the MCP server's address while it serves, and why it does not while it is on and cannot.
type MCPStatus func() (string, error)

var _ dbselectv1connect.ConfigServiceHandler = (*ConfigService)(nil)

// NewConfig edits store's file and keeps in secrets what the file does not. reopen is told the saved connection
// whose secret changed under an entry that did not, for whoever holds it open. drivers say what each engine
// supports; mcpCommand is what starts the app's stdio bridge and mcpStatus how its MCP server stands, for the
// settings to show.
func NewConfig(store *config.Store, secrets secret.Store, reopen func(name string), licenses *license.Store, charts *chart.Store, drivers engine.Drivers, mcpCommand []string, mcpStatus MCPStatus, l *slog.Logger) *ConfigService {
	return &ConfigService{store: store, secrets: secrets, reopen: reopen, licenses: licenses, charts: charts, drivers: drivers, mcpCommand: mcpCommand, mcpStatus: mcpStatus, l: l}
}

// bounded ends a handler's calls to the keyring when a connect would have ended.
func (s *ConfigService) bounded(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, s.store.Config().ConnectTimeout.Std())
}

// stashed is the entry a request describes as the file keeps it, and the secrets bound for the keyring, by their
// names there.
func stashed(conn config.Connection) (config.Connection, map[string]string, error) {
	entry, puts, err := conn.Stashed()
	if err != nil {
		return config.Connection{}, nil, connect.NewError(connect.CodeInvalidArgument, fmt.Sprintf("connection %q: %v", conn.Name, err))
	}
	return entry, puts, nil
}

// save writes puts, each a secret by its name in the keyring, and then the file through update. A save that
// fails leaves the keyring as it was. leaving marks secrets the file holds until then.
func (s *ConfigService) save(ctx context.Context, puts map[string]string, leaving bool, update func() (config.Config, error)) (config.Config, error) {
	undo, err := s.put(ctx, puts)
	if err != nil {
		return config.Config{}, err
	}
	if leaving {
		if err := s.settled(ctx, puts); err != nil {
			undo()
			return config.Config{}, err
		}
	}
	cfg, err := update()
	if err != nil {
		undo()
		return config.Config{}, err
	}
	for name := range puts {
		s.reopen(secret.Owner(name))
	}
	return cfg, nil
}

// put writes each secret to the keyring and returns what puts back what it replaced.
func (s *ConfigService) put(ctx context.Context, puts map[string]string) (func(), error) {
	type before struct {
		value string
		held  bool
	}
	replaced := make(map[string]before, len(puts))
	undo := func() {
		ctx, cancel := s.bounded(context.WithoutCancel(ctx))
		defer cancel()
		for name, was := range replaced {
			var err error
			if was.held {
				err = s.secrets.Set(ctx, name, was.value)
			} else {
				err = s.secrets.Delete(ctx, name)
			}
			if err != nil {
				s.l.WarnContext(ctx, "the keyring was not put back after a save that failed",
					"name", name,
					"error", err,
				)
			}
		}
	}
	for name, value := range puts {
		was, err := s.secrets.Get(ctx, name)
		held := err == nil
		if err != nil && !errors.Is(err, secret.ErrNotFound) {
			undo()
			return nil, errKeyring(name, err)
		}
		if err := s.secrets.Set(ctx, name, value); err != nil {
			undo()
			return nil, errKeyring(name, err)
		}
		replaced[name] = before{value: was, held: held}
	}
	return undo, nil
}

// settled waits until the keyring has puts for good, and reads each back.
func (s *ConfigService) settled(ctx context.Context, puts map[string]string) error {
	if len(puts) == 0 {
		return nil
	}
	ctx = context.WithoutCancel(ctx)
	s.secrets.Settle(ctx)
	ctx, cancel := s.bounded(ctx)
	defer cancel()
	for name, value := range puts {
		kept, err := s.secrets.Get(ctx, name)
		if err == nil && kept != value {
			err = secret.ErrNotFound
		}
		if err != nil {
			return errKeyring(name, err)
		}
	}
	return nil
}

// drop removes the secrets no entry names any longer. One the keyring keeps anyway is logged: it opens nothing.
func (s *ConfigService) drop(ctx context.Context, names ...string) {
	for _, name := range names {
		if err := s.secrets.Delete(ctx, name); err != nil {
			s.l.WarnContext(ctx, "a secret no saved connection names was left in the keyring",
				"name", name,
				"error", err,
			)
		}
	}
}

func errKeyring(name string, err error) *connect.Error {
	return connect.NewError(connect.CodeFailedPrecondition, config.NotSaved(name, err).Error())
}

// engineRules refuses what the connection's engine cannot hold: a read-only session, and AI read-only. The
// config's own rules cannot see the drivers.
func (s *ConfigService) engineRules(conn config.Connection) error {
	e := conn.EngineOf()
	switch {
	case conn.ReadOnly && !s.drivers.Supports(e, dbselectv1.Capability_CAPABILITY_READ_ONLY_SESSION):
		return connect.NewError(connect.CodeInvalidArgument, fmt.Sprintf("connection %q: readOnly cannot be set, since its database cannot hold a session read-only: give it a login that cannot write", conn.Name))
	case conn.MCP == config.MCPReadOnly && conn.MCPLogin == nil && !s.drivers.Supports(e, dbselectv1.Capability_CAPABILITY_AI_READ_ONLY):
		return connect.NewError(connect.CodeInvalidArgument, fmt.Sprintf("connection %q: mcp %q cannot be offered, since its database cannot enforce read-only: give it an AI login that cannot write, choose %q, or leave AI access off", conn.Name, conn.MCP, config.MCPReadWrite))
	}
	return nil
}

func (s *ConfigService) ListSavedConnections(_ context.Context, _ *dbselectv1.ListSavedConnectionsRequest) (*dbselectv1.ListSavedConnectionsResponse, error) {
	return dbselectv1.ListSavedConnectionsResponse_builder{Connections: savedProtos(s.store.Config().Connections)}.Build(), nil
}

func (s *ConfigService) GetSavedConnection(ctx context.Context, req *dbselectv1.GetSavedConnectionRequest) (*dbselectv1.GetSavedConnectionResponse, error) {
	conn, ok := s.store.Config().Connection(req.GetName())
	if !ok {
		return nil, errNoSaved(req.GetName())
	}
	ctx, cancel := s.bounded(ctx)
	defer cancel()
	b := dbselectv1.GetSavedConnectionResponse_builder{}
	if kept, err := conn.Kept(ctx, s.secrets); err != nil {
		b.SecretError = proto.String(err.Error())
	} else {
		conn = kept
	}
	b.Connection = savedProto(conn, true)
	return b.Build(), nil
}

func (s *ConfigService) CreateSavedConnection(ctx context.Context, req *dbselectv1.CreateSavedConnectionRequest) (*dbselectv1.CreateSavedConnectionResponse, error) {
	conn, err := savedConfig(req.GetConnection())
	if err != nil {
		return nil, err
	}
	if err := s.engineRules(conn); err != nil {
		return nil, err
	}
	if _, taken := s.store.Config().Connection(conn.Name); taken {
		return nil, errSavedExists(conn.Name)
	}
	entry, puts, err := stashed(conn)
	if err != nil {
		return nil, err
	}
	ctx, cancel := s.bounded(ctx)
	defer cancel()
	s.saving.Lock()
	defer s.saving.Unlock()
	cfg, err := s.save(ctx, puts, false, func() (config.Config, error) {
		return s.store.Update(func(c *config.Config) error {
			if _, taken := c.Connection(entry.Name); taken {
				return errSavedExists(entry.Name)
			}
			c.Connections = append(c.Connections, entry)
			return nil
		})
	})
	if err != nil {
		return nil, saveError(ctx, s.l, s.store, err)
	}
	s.l.InfoContext(ctx, "saved connection created",
		"name", conn.Name,
		"passwordStore", storeOf(entry.PasswordCommand, entry.PasswordStore).String(),
	)
	saved, _ := cfg.Connection(conn.Name)
	return dbselectv1.CreateSavedConnectionResponse_builder{Connection: savedProto(saved, false)}.Build(), nil
}

func (s *ConfigService) UpdateSavedConnection(ctx context.Context, req *dbselectv1.UpdateSavedConnectionRequest) (*dbselectv1.UpdateSavedConnectionResponse, error) {
	conn, err := savedConfig(req.GetConnection())
	if err != nil {
		return nil, err
	}
	if err := s.engineRules(conn); err != nil {
		return nil, err
	}
	if _, taken := s.store.Config().Connection(conn.Name); taken && conn.Name != req.GetName() {
		return nil, errSavedExists(conn.Name)
	}
	entry, puts, err := stashed(conn)
	if err != nil {
		return nil, err
	}
	ctx, cancel := s.bounded(ctx)
	defer cancel()
	s.saving.Lock()
	defer s.saving.Unlock()
	was, _ := s.store.Config().Connection(req.GetName())
	var old config.Connection
	cfg, err := s.save(ctx, puts, inFile(was) > inFile(entry), func() (config.Config, error) {
		return s.store.Update(func(c *config.Config) error {
			i := savedIndex(c.Connections, req.GetName())
			if i < 0 {
				return errNoSaved(req.GetName())
			}
			if _, taken := c.Connection(entry.Name); taken && entry.Name != req.GetName() {
				return errSavedExists(entry.Name)
			}
			old = c.Connections[i]
			c.Connections[i] = entry
			// A chart, a dashboard, and a saved query name their connection, so a rename takes them along.
			for at := range c.Charts {
				if c.Charts[at].Connection == req.GetName() {
					c.Charts[at].Connection = entry.Name
				}
			}
			for at := range c.Dashboards {
				if c.Dashboards[at].Connection == req.GetName() {
					c.Dashboards[at].Connection = entry.Name
				}
			}
			for at := range c.SavedQueries {
				if c.SavedQueries[at].Connection == req.GetName() {
					c.SavedQueries[at].Connection = entry.Name
				}
			}
			c.RenameListed(req.GetName(), entry.Name)
			return nil
		})
	})
	if err != nil {
		return nil, saveError(ctx, s.l, s.store, err)
	}
	s.drop(ctx, config.Outgrown(old, entry)...)
	s.charts.Renamed(req.GetName(), conn.Name)
	s.l.InfoContext(ctx, "saved connection updated",
		"name", conn.Name,
		"passwordStore", storeOf(entry.PasswordCommand, entry.PasswordStore).String(),
	)
	saved, _ := cfg.Connection(conn.Name)
	return dbselectv1.UpdateSavedConnectionResponse_builder{Connection: savedProto(saved, false)}.Build(), nil
}

func (s *ConfigService) DeleteSavedConnection(ctx context.Context, req *dbselectv1.DeleteSavedConnectionRequest) (*dbselectv1.DeleteSavedConnectionResponse, error) {
	s.saving.Lock()
	defer s.saving.Unlock()
	var old config.Connection
	_, err := s.store.Update(func(c *config.Config) error {
		i := savedIndex(c.Connections, req.GetName())
		if i < 0 {
			return errNoSaved(req.GetName())
		}
		old = c.Connections[i]
		c.Connections = slices.Delete(c.Connections, i, i+1)
		c.Charts = slices.DeleteFunc(c.Charts, func(chart config.Chart) bool { return chart.Connection == req.GetName() })
		c.Dashboards = slices.DeleteFunc(c.Dashboards, func(d config.Dashboard) bool { return d.Connection == req.GetName() })
		c.SavedQueries = slices.DeleteFunc(c.SavedQueries, func(q config.SavedQuery) bool { return q.Connection == req.GetName() })
		return nil
	})
	if err != nil {
		return nil, saveError(ctx, s.l, s.store, err)
	}
	if outgrew := config.Outgrown(old, config.Connection{}); len(outgrew) > 0 {
		ctx, cancel := s.bounded(ctx)
		defer cancel()
		s.drop(ctx, outgrew...)
	}
	s.charts.Dropped(req.GetName())
	s.l.InfoContext(ctx, "saved connection deleted",
		"name", req.GetName(),
	)
	return &dbselectv1.DeleteSavedConnectionResponse{}, nil
}

func (s *ConfigService) MovePasswordsToKeyring(ctx context.Context, _ *dbselectv1.MovePasswordsToKeyringRequest) (*dbselectv1.MovePasswordsToKeyringResponse, error) {
	ctx, cancel := s.bounded(ctx)
	defer cancel()
	s.saving.Lock()
	defer s.saving.Unlock()
	// from is each entry as the file holds it and to as it will: a file changed since is not written over.
	from, to, puts := map[string]config.Connection{}, map[string]config.Connection{}, map[string]string{}
	moving := 0
	for _, conn := range s.store.Config().Connections {
		entry, put, err := stashed(conn.ToKeyring())
		if err != nil {
			return nil, err
		}
		if len(put) == 0 {
			continue
		}
		from[conn.Name], to[conn.Name] = conn, entry
		maps.Copy(puts, put)
		moving += len(put)
	}
	_, err := s.save(ctx, puts, true, func() (config.Config, error) {
		return s.store.Update(func(c *config.Config) error {
			moved := 0
			for i, conn := range c.Connections {
				if was, moving := from[conn.Name]; moving && reflect.DeepEqual(conn, was) {
					c.Connections[i] = to[conn.Name]
					moved++
				}
			}
			if moved != len(to) {
				return connect.NewError(connect.CodeAborted, "the config file changed while its passwords were being moved: try again")
			}
			return nil
		})
	})
	if err != nil {
		return nil, saveError(ctx, s.l, s.store, err)
	}
	s.l.InfoContext(ctx, "passwords moved to the keyring",
		"passwords", moving,
	)
	return dbselectv1.MovePasswordsToKeyringResponse_builder{MovedCount: proto.Uint32(uint32(moving))}.Build(), nil
}

// inFile counts the secrets of an entry that the file holds.
func inFile(conn config.Connection) int {
	return config.Config{Connections: []config.Connection{conn}}.FilePasswords()
}

func errNoSaved(name string) *connect.Error {
	return connect.NewError(connect.CodeNotFound, fmt.Sprintf("no saved connection named %q", name))
}

func errSavedExists(name string) *connect.Error {
	return connect.NewError(connect.CodeAlreadyExists, fmt.Sprintf("a saved connection is already named %q", name))
}

func savedIndex(connections []config.Connection, name string) int {
	return slices.IndexFunc(connections, func(c config.Connection) bool { return c.Name == name })
}
