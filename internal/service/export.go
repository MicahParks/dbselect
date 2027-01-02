package service

import (
	"context"
	"errors"
	"fmt"
	"maps"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/license"
)

func (s *ConfigService) ExportConfig(ctx context.Context, req *dbselectv1.ExportConfigRequest) (*dbselectv1.ExportConfigResponse, error) {
	ctx, cancel := s.bounded(ctx)
	defer cancel()
	data, err := s.store.Config().Export(ctx, config.Export{
		Connections:   req.GetConnections(),
		Secrets:       req.GetSecrets(),
		LicenseKey:    req.GetLicenseKey(),
		Settings:      req.GetSettings(),
		Charts:        req.GetCharts(),
		SavedQueries:  req.GetSavedQueries(),
		Snippets:      req.GetSnippets(),
		DatabaseLists: req.GetDatabaseLists(),
	}, s.secrets)
	if errors.Is(err, config.ErrInvalid) {
		return nil, connect.NewError(connect.CodeInvalidArgument, err.Error())
	}
	if _, unread := errors.AsType[*config.SecretError](err); unread {
		return nil, connect.NewError(connect.CodeFailedPrecondition, err.Error())
	}
	if err != nil {
		return nil, err
	}
	s.l.InfoContext(ctx, "config exported",
		"connections", len(req.GetConnections()),
		"secrets", req.GetSecrets(),
		"licenseKey", req.GetLicenseKey(),
		"settings", req.GetSettings(),
		"charts", req.GetCharts(),
		"savedQueries", req.GetSavedQueries(),
		"databaseLists", req.GetDatabaseLists(),
		"snippets", req.GetSnippets(),
	)
	return dbselectv1.ExportConfigResponse_builder{Json: proto.String(string(data))}.Build(), nil
}

func (s *ConfigService) PreviewImport(_ context.Context, req *dbselectv1.PreviewImportRequest) (*dbselectv1.PreviewImportResponse, error) {
	imported, err := parseImport(req.GetJson())
	if err != nil {
		return nil, err
	}
	cfg := s.store.Config()
	var conflicts []string
	for _, conn := range imported.Connections {
		if _, saved := cfg.Connection(conn.Name); saved {
			conflicts = append(conflicts, conn.Name)
		}
	}
	guarded, err := guardedProto(imported, cfg)
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, "that is not a dbSelect config file: "+err.Error())
	}
	b := dbselectv1.PreviewImportResponse_builder{
		Connections:       savedProtos(imported.Connections),
		Conflicts:         conflicts,
		Settings:          proto.Bool(imported.HasSettings()),
		ChartCount:        proto.Uint32(uint32(len(imported.Charts))),
		DashboardCount:    proto.Uint32(uint32(len(imported.Dashboards))),
		SavedQueryCount:   proto.Uint32(uint32(len(imported.SavedQueries))),
		SnippetCount:      proto.Uint32(uint32(len(imported.Snippets))),
		DatabaseListCount: proto.Uint32(uint32(len(imported.DatabaseLists))),
		Guarded:           guarded,
	}
	if licensed, err := s.licenses.Verify(imported.LicenseKey); err == nil {
		b.License = licensed
	}
	return b.Build(), nil
}

func (s *ConfigService) ImportConfig(ctx context.Context, req *dbselectv1.ImportConfigRequest) (*dbselectv1.ImportConfigResponse, error) {
	imported, err := parseImport(req.GetJson())
	if err != nil {
		return nil, err
	}
	ctx, cancel := s.bounded(ctx)
	defer cancel()
	// A password the file carries goes where a new connection's does: the keyring, on a machine that has one. A
	// password command is saved as the file has it.
	keyring := s.secrets.Available(ctx) == nil
	chosen := make([]config.Connection, 0, len(req.GetConnections()))
	puts := map[string]string{}
	for _, name := range req.GetConnections() {
		i := savedIndex(imported.Connections, name)
		if i < 0 {
			return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Sprintf("the file has no connection named %q", name))
		}
		conn := imported.Connections[i]
		if err := s.engineRules(conn); err != nil {
			return nil, err
		}
		if keyring {
			entry, put, err := stashed(conn.ToKeyring())
			if err != nil {
				return nil, err
			}
			conn = entry
			maps.Copy(puts, put)
		}
		chosen = append(chosen, conn)
	}
	var outgrew []string
	change := func(c *config.Config) error {
		if req.GetSettings() {
			if err := imported.ApplySettings(c); err != nil {
				return err
			}
		}
		if req.GetGuarded() {
			if err := imported.ApplyGuarded(c); err != nil {
				return err
			}
		}
		outgrew = nil
		for _, conn := range chosen {
			if i := savedIndex(c.Connections, conn.Name); i >= 0 {
				outgrew = append(outgrew, config.Outgrown(c.Connections[i], conn)...)
				c.Connections[i] = conn
			} else {
				c.Connections = append(c.Connections, conn)
			}
		}
		if req.GetCharts() {
			imported.AddCharts(c)
		}
		if req.GetSavedQueries() {
			imported.AddSavedQueries(c)
		}
		if req.GetDatabaseLists() {
			imported.AddDatabaseLists(c)
		}
		if req.GetSnippets() {
			imported.AddSnippets(c)
		}
		return nil
	}
	s.saving.Lock()
	defer s.saving.Unlock()
	_, err = s.save(ctx, puts, false, func() (config.Config, error) {
		if !req.GetLicenseKey() {
			return s.store.Update(change)
		}
		var cfg config.Config
		_, err := s.licenses.Activate(imported.LicenseKey, func(key string) error {
			var err error
			cfg, err = s.store.Update(func(c *config.Config) error {
				saveLicenseKey(c, key)
				return change(c)
			})
			return err
		})
		return cfg, err
	})
	if errors.Is(err, license.ErrInvalid) {
		return nil, connect.NewError(connect.CodeInvalidArgument, "the file holds no license key this dbSelect accepts")
	}
	if errors.Is(err, license.ErrRevoked) {
		return nil, connect.NewError(connect.CodeInvalidArgument, "the file's license key was revoked")
	}
	if err != nil {
		return nil, saveError(ctx, s.l, s.store, err)
	}
	s.drop(ctx, outgrew...)
	s.l.InfoContext(ctx, "config imported",
		"connections", len(chosen),
		"licenseKey", req.GetLicenseKey(),
		"settings", req.GetSettings(),
		"guarded", req.GetGuarded(),
		"charts", req.GetCharts(),
		"savedQueries", req.GetSavedQueries(),
		"databaseLists", req.GetDatabaseLists(),
		"snippets", req.GetSnippets(),
	)
	return &dbselectv1.ImportConfigResponse{}, nil
}

// guardedProto is what the file's guarded settings would change of cfg, and nil where that is nothing.
func guardedProto(imported config.Import, cfg config.Config) (*dbselectv1.GuardedSettings, error) {
	then := cfg
	if err := imported.ApplyGuarded(&then); err != nil {
		return nil, err
	}
	out := &dbselectv1.GuardedSettings{}
	tools := maps.Clone(then.ToolPaths)
	maps.DeleteFunc(tools, func(name, path string) bool { return cfg.ToolPaths[name] == path })
	out.SetToolPaths(tools)
	changed := len(tools) > 0
	if then.MCPEnabled != cfg.MCPEnabled {
		out.SetMcpEnabled(then.MCPEnabled)
		changed = true
	}
	if then.MCPListenAddr != cfg.MCPListenAddr {
		out.SetMcpListenAddr(then.MCPListenAddr)
		changed = true
	}
	if then.MCPAuth != cfg.MCPAuth {
		out.SetMcpAuth(then.MCPAuth)
		changed = true
	}
	if then.MCPDumpFolder != cfg.MCPDumpFolder {
		out.SetMcpDumpFolder(then.MCPDumpFolder)
		changed = true
	}
	if then.ConfirmNoWhere != cfg.ConfirmNoWhere {
		out.SetConfirmNoWhere(then.ConfirmNoWhere)
		changed = true
	}
	if !changed {
		return nil, nil
	}
	return out, nil
}

func parseImport(json string) (config.Import, error) {
	imported, err := config.ParseImport([]byte(json), license.Version())
	switch {
	case errors.Is(err, config.ErrInvalid):
		return config.Import{}, connect.NewError(connect.CodeInvalidArgument, "that is not a dbSelect config file: "+err.Error())
	case err != nil:
		return config.Import{}, connect.NewError(connect.CodeFailedPrecondition, err.Error())
	}
	return imported, nil
}
