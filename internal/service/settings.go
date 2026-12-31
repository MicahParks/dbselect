package service

import (
	"context"
	"strings"
	"time"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/config"
)

// probeTimeout bounds asking whether the machine has a keyring, which a settings page waits on.
const probeTimeout = 2 * time.Second

func (s *ConfigService) GetSettings(ctx context.Context, _ *dbselectv1.GetSettingsRequest) (*dbselectv1.GetSettingsResponse, error) {
	mcpURL, mcpError := s.mcp()
	cfg := s.store.Config()
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	keyringError := ""
	if err := s.secrets.Available(ctx); err != nil {
		keyringError = err.Error()
	}
	return dbselectv1.GetSettingsResponse_builder{
		Settings:          settingsProto(cfg),
		Defaults:          settingsProto(config.Default()),
		RestartRequired:   proto.Bool(s.store.RestartRequired()),
		ConfigPath:        proto.String(s.store.Path()),
		McpCommand:        s.mcpCommand,
		McpUrl:            proto.String(mcpURL),
		McpError:          proto.String(mcpError),
		KeyringAvailable:  proto.Bool(keyringError == ""),
		KeyringError:      proto.String(keyringError),
		FilePasswordCount: proto.Uint32(uint32(cfg.FilePasswords())),
	}.Build(), nil
}

// mcp is the MCP server's address while it serves and why it does not, as the settings show them.
func (s *ConfigService) mcp() (string, string) {
	url, err := s.mcpStatus()
	if err != nil {
		return url, err.Error()
	}
	return url, ""
}

func (s *ConfigService) GetMcpToken(_ context.Context, _ *dbselectv1.GetMcpTokenRequest) (*dbselectv1.GetMcpTokenResponse, error) {
	return dbselectv1.GetMcpTokenResponse_builder{Token: proto.String(s.store.Config().MCPToken)}.Build(), nil
}

func (s *ConfigService) RegenerateMcpToken(ctx context.Context, _ *dbselectv1.RegenerateMcpTokenRequest) (*dbselectv1.RegenerateMcpTokenResponse, error) {
	cfg, err := s.store.Update(func(c *config.Config) error {
		c.MCPToken = config.NewMCPToken()
		return nil
	})
	if err != nil {
		return nil, saveError(ctx, s.l, s.store, err)
	}
	s.l.InfoContext(ctx, "MCP token regenerated")
	return dbselectv1.RegenerateMcpTokenResponse_builder{Token: proto.String(cfg.MCPToken)}.Build(), nil
}

func (s *ConfigService) UpdateSettings(ctx context.Context, req *dbselectv1.UpdateSettingsRequest) (*dbselectv1.UpdateSettingsResponse, error) {
	if !req.HasSettings() {
		return nil, connect.NewError(connect.CodeInvalidArgument, "the settings are missing")
	}
	cfg, err := s.store.Update(func(c *config.Config) error {
		applySettings(req.GetSettings(), c)
		return nil
	})
	if err != nil {
		return nil, saveError(ctx, s.l, s.store, err)
	}
	s.l.InfoContext(ctx, "settings saved",
		"restartRequired", s.store.RestartRequired(),
	)
	mcpURL, mcpError := s.mcp()
	return dbselectv1.UpdateSettingsResponse_builder{
		Settings:        settingsProto(cfg),
		RestartRequired: proto.Bool(s.store.RestartRequired()),
		McpUrl:          proto.String(mcpURL),
		McpError:        proto.String(mcpError),
	}.Build(), nil
}

func settingsProto(c config.Config) *dbselectv1.Settings {
	return dbselectv1.Settings_builder{
		McpEnabled:             proto.Bool(c.MCPEnabled),
		McpListenAddr:          proto.String(c.MCPListenAddr),
		McpAuth:                proto.Bool(c.MCPAuth),
		SessionIdleTimeout:     durationpb.New(c.SessionIdleTimeout.Std()),
		SessionSweepInterval:   durationpb.New(c.SessionSweepInterval.Std()),
		ConnectTimeout:         durationpb.New(c.ConnectTimeout.Std()),
		QueryTimeout:           durationpb.New(c.QueryTimeout.Std()),
		TransactionIdleTimeout: durationpb.New(c.TransactionIdleTimeout.Std()),
		ShutdownTimeout:        durationpb.New(c.ShutdownTimeout.Std()),
		PoolSize:               proto.Int32(c.PoolSize),
		DefaultPageSize:        proto.Uint32(c.DefaultPageSize),
		MaxPageSize:            proto.Uint32(c.MaxPageSize),
		MaxQueryRows:           proto.Uint32(uint32(c.MaxQueryRows)),
		ExactCountThreshold:    proto.Uint64(c.ExactCountThreshold),
		ToolPaths:              c.ToolPaths,
		McpDumpFolder:          proto.String(c.MCPDumpFolder),
		CompleteSnippets:       proto.Bool(c.CompleteSnippets),
		CompleteStar:           proto.Bool(c.CompleteStar),
		CompleteJoins:          proto.Bool(c.CompleteJoins),
		ConfirmNoWhere:         proto.Bool(c.ConfirmNoWhere),
		SnippetsOff:            c.SnippetsOff,
	}.Build()
}

// applySettings replaces every setting of c.
func applySettings(msg *dbselectv1.Settings, c *config.Config) {
	c.MCPEnabled = msg.GetMcpEnabled()
	c.MCPListenAddr = strings.TrimSpace(msg.GetMcpListenAddr())
	c.MCPAuth = msg.GetMcpAuth()
	c.SessionIdleTimeout = config.Duration(msg.GetSessionIdleTimeout().AsDuration())
	c.SessionSweepInterval = config.Duration(msg.GetSessionSweepInterval().AsDuration())
	c.ConnectTimeout = config.Duration(msg.GetConnectTimeout().AsDuration())
	c.QueryTimeout = config.Duration(msg.GetQueryTimeout().AsDuration())
	c.TransactionIdleTimeout = config.Duration(msg.GetTransactionIdleTimeout().AsDuration())
	c.ShutdownTimeout = config.Duration(msg.GetShutdownTimeout().AsDuration())
	c.PoolSize = msg.GetPoolSize()
	c.DefaultPageSize = msg.GetDefaultPageSize()
	c.MaxPageSize = msg.GetMaxPageSize()
	c.MaxQueryRows = int(msg.GetMaxQueryRows())
	c.ExactCountThreshold = msg.GetExactCountThreshold()
	c.MCPDumpFolder = strings.TrimSpace(msg.GetMcpDumpFolder())
	c.CompleteSnippets = msg.GetCompleteSnippets()
	c.CompleteStar = msg.GetCompleteStar()
	c.CompleteJoins = msg.GetCompleteJoins()
	c.ConfirmNoWhere = msg.GetConfirmNoWhere()
	c.SnippetsOff = msg.GetSnippetsOff()
	c.ToolPaths = nil
	for name, path := range msg.GetToolPaths() {
		if path = strings.TrimSpace(path); path != "" {
			if c.ToolPaths == nil {
				c.ToolPaths = make(map[string]string)
			}
			c.ToolPaths[name] = path
		}
	}
}
