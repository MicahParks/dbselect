package service

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strings"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/secret"
	"github.com/MicahParks/dbselect/internal/session"
	"github.com/MicahParks/dbselect/internal/sshtunnel"
	"github.com/MicahParks/dbselect/internal/tnsnames"
)

func (s *Service) Connect(ctx context.Context, req *dbselectv1.ConnectRequest) (*dbselectv1.ConnectResponse, error) {
	sess, err := s.session(ctx)
	if err != nil {
		return nil, err
	}
	id := session.NewID()
	cfg := s.store.Config()
	cctx, cancel := context.WithTimeout(ctx, cfg.ConnectTimeout.Std())
	defer cancel()

	var db engine.DB
	var describe func(error) *dbselectv1.QueryError
	savedName := ""
	var marks session.Marks
	if clone := req.GetClone(); clone != nil {
		base, ok := sess.Conn(clone.GetConnectionId())
		if !ok {
			return nil, errNoConnection()
		}
		lister, lacks := has[engine.DatabaseLister](base.DB, "opening another database")
		if lacks != nil {
			return nil, lacks
		}
		describe = base.DB.Describe
		// Another database of the same server is the same connection to its customer: marked as it is.
		marks = base.Marks
		db, err = lister.Clone(cctx, clone.GetDatabase())
	} else {
		if marks, err = marksOf(cfg, req); err != nil {
			return nil, err
		}
		var params engine.Params
		params, savedName, err = connectParams(cctx, cfg, s.secrets, req)
		if _, unread := errors.AsType[*config.SecretError](err); unread {
			return nil, connect.NewError(connect.CodeFailedPrecondition, err.Error())
		}
		if err != nil {
			return nil, connect.NewError(connect.CodeInvalidArgument, err.Error())
		}
		if savedName != "" {
			marks.Aim = aimOf(params)
		}
		driver, ok := s.drivers.For(params.Engine)
		if !ok {
			return nil, connect.NewError(connect.CodeInvalidArgument, "this build of dbSelect has no engine for that database")
		}
		if params.ReadOnly && !s.drivers.Supports(params.Engine, dbselectv1.Capability_CAPABILITY_READ_ONLY_SESSION) {
			return nil, connect.NewError(connect.CodeFailedPrecondition, "this database engine cannot hold a session read-only: give the connection a login that cannot write")
		}
		if t, _ := s.drivers.TraitsOf(params.Engine); params.Pooler && !t.Pooler {
			return nil, connect.NewError(connect.CodeInvalidArgument, "this database engine is not reached through a connection pooler: turn off Through a connection pooler")
		}
		params.ApplicationName = "dbselect/" + id[:8]
		describe = driver.Describe
		db, err = driver.Open(cctx, params)
	}
	if err != nil {
		return nil, connectError(describe, err)
	}
	conn := sess.Add(id, db, savedName, marks)
	info := db.Info()
	s.l.InfoContext(ctx, "connected",
		"connection", id[:8],
		"engine", info.Engine.String(),
		"database", info.Database,
		"username", info.Username,
		"file", info.File,
		"readOnly", info.ReadOnly,
		"sshHost", info.SSHHost,
	)
	resp := dbselectv1.ConnectResponse_builder{Connection: connectionProto(conn)}
	if files, ok := db.(engine.DataFiles); ok {
		_, resp.UnopenedFiles = files.OpenFiles()
	}
	return resp.Build(), nil
}

// marksOf is the color and the confirm before writes a request's connection opens with: its saved connection's, or
// its own for a url or fields.
func marksOf(cfg config.Config, msg *dbselectv1.ConnectRequest) (session.Marks, error) {
	if msg.HasSavedName() {
		conn, _ := cfg.Connection(msg.GetSavedName())
		return session.Marks{Color: conn.Color, ConfirmWrites: conn.ConfirmWrites}, nil
	}
	color := strings.ToLower(strings.TrimSpace(msg.GetColor()))
	if color != "" && !config.ValidColor(color) {
		return session.Marks{}, connect.NewError(connect.CodeInvalidArgument, fmt.Sprintf("color %q is not a color as #rrggbb, such as #d92d20", msg.GetColor()))
	}
	return session.Marks{Color: color, ConfirmWrites: msg.GetConfirmWrites()}, nil
}

// connectParams is what a request opens, and the saved connection's name when it names one, whose secret is
// read from secrets where the keyring keeps it, or printed by its password command, which runs until ctx ends.
func connectParams(ctx context.Context, cfg config.Config, secrets secret.Store, msg *dbselectv1.ConnectRequest) (engine.Params, string, error) {
	params := engine.Params{
		ReadOnly:       msg.GetReadOnly(),
		Pooler:         msg.GetPooler(),
		ConnectTimeout: cfg.ConnectTimeout.Std(),
		PoolSize:       cfg.PoolSize,
	}
	switch {
	case msg.HasSavedName():
		conn, ok := cfg.Connection(msg.GetSavedName())
		if !ok {
			return engine.Params{}, "", fmt.Errorf("no saved connection named %q", msg.GetSavedName())
		}
		conn, err := conn.Resolved(ctx, secrets)
		if err != nil {
			return engine.Params{}, "", err
		}
		saved := conn.Params(cfg)
		saved.ReadOnly = saved.ReadOnly || msg.GetReadOnly()
		saved.FilePasswords = msg.GetFilePasswords()
		return saved, conn.Name, nil
	case msg.HasUrl():
		params.Engine = engine.OfURL(msg.GetUrl(), msg.GetEngine())
		params.URL = msg.GetUrl()
	case msg.HasFields():
		f := msg.GetFields()
		params.Engine = f.GetEngine()
		switch f.WhichTarget() {
		case dbselectv1.ConnectionFields_Server_case:
			server := f.GetServer()
			params.Host = server.GetHost()
			params.Port = server.GetPort()
			params.Database = server.GetDatabase()
			params.Username = server.GetUsername()
			params.Password = server.GetPassword()
			params.TLSMode = server.GetTlsMode()
			params.Protocol = server.GetProtocol()
			kerberos, err := kerberosOf(server.GetKerberos())
			if err != nil {
				return engine.Params{}, "", err
			}
			params.Kerberos = kerberos.Params()
			params.Oracle = oracleOf(server.GetOracle()).Params()
			params.JWT = server.GetJwt()
			params.APIKey = server.GetApiKey()
			params.ClientCertificate = clientCertificateOf(server.GetClientCertificate()).Params()
			if aws := server.GetAws(); aws != nil {
				params.AWS = awsOf(aws).Params()
				if params.AWS == nil {
					params.AWS = &engine.AWS{}
				}
				params.AWS.SessionToken = aws.GetSessionToken()
			}
		case dbselectv1.ConnectionFields_File_case:
			params.File, params.Password = f.GetFile(), f.GetFilePassword()
		case dbselectv1.ConnectionFields_Files_case:
			params.Files = f.GetFiles().GetFiles()
			params.FilePasswords = msg.GetFilePasswords()
		default:
			return engine.Params{}, "", errors.New("the fields name no server and no file")
		}
	default:
		return engine.Params{}, "", errors.New("a connection source is required")
	}
	ssh, err := sshParams(msg.GetSsh())
	if err != nil {
		return engine.Params{}, "", err
	}
	params.SSH = ssh
	return params, "", nil
}

// sshParams is a Connect once's tunnel, its key file's passphrase or its password given inline: a command is a
// saved entry's.
func sshParams(tunnel *dbselectv1.SshTunnel) (*sshtunnel.Params, error) {
	if tunnel.GetHost() == "" {
		return nil, nil
	}
	params := &sshtunnel.Params{Host: tunnel.GetHost(), Port: tunnel.GetPort(), User: tunnel.GetUser(), Jump: tunnel.GetJump()}
	switch tunnel.WhichSignIn() {
	case dbselectv1.SshTunnel_KeyFile_case:
		key := tunnel.GetKeyFile()
		if commanded(key.GetPassphraseStore(), key.GetPassphraseCommand()) {
			return nil, connect.NewError(connect.CodeInvalidArgument, "connect once runs no passphrase command: save the connection to use one")
		}
		params.Key = &sshtunnel.Key{Path: key.GetPath(), Passphrase: key.GetPassphrase()}
	case dbselectv1.SshTunnel_Password_case:
		password := tunnel.GetPassword()
		if commanded(password.GetPasswordStore(), password.GetPasswordCommand()) {
			return nil, connect.NewError(connect.CodeInvalidArgument, "connect once runs no SSH password command: save the connection to use one")
		}
		params.Password = &sshtunnel.Password{Secret: password.GetPassword()}
	}
	return params, nil
}

// commanded reports a secret a command prints.
func commanded(store dbselectv1.PasswordStore, command []string) bool {
	return len(command) > 0 || store == dbselectv1.PasswordStore_PASSWORD_STORE_COMMAND
}

func connectError(describe func(error) *dbselectv1.QueryError, err error) *connect.Error {
	if errors.Is(err, engine.ErrNoTarget) {
		return connect.NewError(connect.CodeInvalidArgument, err.Error())
	}
	if errors.Is(err, engine.ErrPooledReadOnly) || errors.Is(err, engine.ErrUnsupported) {
		return connect.NewError(connect.CodeFailedPrecondition, err.Error())
	}
	var hostKeyErr *sshtunnel.HostKeyError
	if errors.As(err, &hostKeyErr) ||
		errors.Is(err, sshtunnel.ErrNoKey) ||
		errors.Is(err, sshtunnel.ErrKeyFile) ||
		errors.Is(err, sshtunnel.ErrPrompt) ||
		errors.Is(err, sshtunnel.ErrProxyCommand) {
		return connect.NewError(connect.CodeFailedPrecondition, err.Error())
	}
	if qe := describe(err); qe != nil {
		return withDetail(connect.NewError(connect.CodeInvalidArgument, err.Error()), qe)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return connect.NewError(connect.CodeDeadlineExceeded, "timed out connecting to the database")
	}
	return connect.NewError(connect.CodeUnavailable, err.Error())
}

func (s *Service) Disconnect(ctx context.Context, req *dbselectv1.DisconnectRequest) (*dbselectv1.DisconnectResponse, error) {
	if sess, ok := session.FromContext(ctx); ok {
		if conn, ok := sess.Remove(req.GetConnectionId()); ok {
			conn.Close()
			s.l.InfoContext(ctx, "disconnected",
				"connection", conn.ID[:8],
			)
		}
	}
	return &dbselectv1.DisconnectResponse{}, nil
}

func (s *Service) ListTnsAliases(_ context.Context, req *dbselectv1.ListTnsAliasesRequest) (*dbselectv1.ListTnsAliasesResponse, error) {
	dir, err := tnsnames.Dir(req.GetTnsAdmin(), req.GetWallet())
	if err != nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, err.Error())
	}
	path, aliases, err := tnsnames.Read(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, connect.NewError(connect.CodeNotFound, "there is no "+path)
	case err != nil:
		return nil, connect.NewError(connect.CodeInvalidArgument, err.Error())
	}
	listed := make([]*dbselectv1.TnsAlias, len(aliases))
	for i, a := range aliases {
		listed[i] = dbselectv1.TnsAlias_builder{
			Name:    proto.String(a.Name),
			Host:    proto.String(a.Host),
			Port:    proto.Uint32(uint32(a.Port)),
			Service: proto.String(a.Service),
			Tls:     proto.Bool(a.TLS),
		}.Build()
	}
	return dbselectv1.ListTnsAliasesResponse_builder{Path: proto.String(path), Aliases: listed}.Build(), nil
}
