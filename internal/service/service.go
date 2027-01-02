// Package service implements the app's RPC handlers over the session, engine, config, and license packages.
package service

import (
	"cmp"
	"context"
	"log/slog"
	"slices"
	"time"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/gen/dbselect/v1/dbselectv1connect"
	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/manyrun"
	"github.com/MicahParks/dbselect/internal/secret"
	"github.com/MicahParks/dbselect/internal/session"
)

type Service struct {
	store   *config.Store
	secrets secret.Store
	drivers engine.Drivers
	// many holds the runs on many databases of every session to one set of limits.
	many manyrun.Gate
	l    *slog.Logger
}

var _ dbselectv1connect.DbSelectServiceHandler = (*Service)(nil)

// New serves the app over store's config. secrets keeps what a saved connection's entry does not.
func New(store *config.Store, secrets secret.Store, drivers engine.Drivers, l *slog.Logger) *Service {
	return &Service{store: store, secrets: secrets, drivers: drivers, l: l}
}

func (s *Service) GetSession(ctx context.Context, _ *dbselectv1.GetSessionRequest) (*dbselectv1.GetSessionResponse, error) {
	resp := &dbselectv1.GetSessionResponse{}
	if sess, ok := session.FromContext(ctx); ok {
		for _, c := range sess.Conns() {
			resp.SetConnections(append(resp.GetConnections(), connectionProto(c)))
		}
	}
	return resp, nil
}

func (s *Service) ListEngines(_ context.Context, _ *dbselectv1.ListEnginesRequest) (*dbselectv1.ListEnginesResponse, error) {
	var engines []*dbselectv1.EngineTraits
	for _, t := range s.drivers.Traits() {
		engines = append(engines, traitsProto(t))
	}
	slices.SortFunc(engines, func(a, b *dbselectv1.EngineTraits) int { return cmp.Compare(a.GetEngine(), b.GetEngine()) })
	return dbselectv1.ListEnginesResponse_builder{Engines: engines}.Build(), nil
}

func (s *Service) session(ctx context.Context) (*session.Session, error) {
	sess, ok := session.FromContext(ctx)
	if !ok {
		return nil, connect.NewError(connect.CodeInternal, "no browser session")
	}
	return sess, nil
}

// openConn is the connection the browser's session holds under id.
func openConn(ctx context.Context, id string) (*session.Conn, error) {
	sess, ok := session.FromContext(ctx)
	if !ok {
		return nil, errNoConnection()
	}
	conn, ok := sess.Conn(id)
	if !ok {
		return nil, errNoConnection()
	}
	return conn, nil
}

// writing is a request that writes on the connections for as long as it takes: closing one of them stops it, and waits
// until end is called.
func writing(ctx context.Context, ids ...string) (_ context.Context, end func(), _ error) {
	conns := make([]*session.Conn, len(ids))
	for i, id := range ids {
		conn, err := openConn(ctx, id)
		if err != nil {
			return nil, nil, err
		}
		conns[i] = conn
	}
	ctx, end, err := session.Work(ctx, conns...)
	if err != nil {
		return nil, nil, errNoConnection()
	}
	return ctx, end, nil
}

// queryContext bounds a request that is not the editor's own query by the config's query timeout.
func queryContext(ctx context.Context, store *config.Store) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, store.Config().QueryTimeout.Std())
}

// stamp is t as the API carries it, unset where it is zero: a time that has not come, or one that the folder leaves to Git.
func stamp(t time.Time) *timestamppb.Timestamp {
	if t.IsZero() {
		return nil
	}
	return timestamppb.New(t)
}

func connectionProto(c *session.Conn) *dbselectv1.Connection {
	info := c.DB.Info()
	var files *dbselectv1.DataFiles
	if db, ok := c.DB.(engine.DataFiles); ok {
		open, _ := db.OpenFiles()
		files = dbselectv1.DataFiles_builder{Files: open}.Build()
	}
	return dbselectv1.Connection_builder{
		Id:               proto.String(c.ID),
		SavedName:        proto.String(c.SavedName),
		Host:             proto.String(info.Host),
		Port:             proto.Uint32(uint32(info.Port)),
		Database:         proto.String(info.Database),
		Username:         proto.String(info.Username),
		ServerVersion:    proto.String(info.ServerVersion),
		ReadOnly:         proto.Bool(info.ReadOnly),
		SshHost:          proto.String(info.SSHHost),
		Engine:           info.Engine.Enum(),
		Capabilities:     engine.Capabilities(c.DB),
		OneChangeACommit: proto.Bool(!engine.AppliesTogether(c.DB)),
		File:             proto.String(info.File),
		DefaultSchema:    proto.String(info.DefaultSchema),
		Privileged:       proto.Bool(info.Privileged),
		Color:            proto.String(c.Color),
		ConfirmWrites:    proto.Bool(c.ConfirmWrites),
		Files:            files,
	}.Build()
}

// has is db as a capability's interface, or unimplemented naming what it lacks.
func has[T any](db engine.DB, what string) (T, error) {
	c, ok := db.(T)
	if !ok {
		return c, errUnsupported(what)
	}
	return c, nil
}

// openAs is the connection under id, and its database as has gives it.
func openAs[T any](ctx context.Context, id, what string) (*session.Conn, T, error) {
	conn, err := openConn(ctx, id)
	if err != nil {
		var none T
		return nil, none, err
	}
	db, err := has[T](conn.DB, what)
	return conn, db, err
}

// keyOf is the config file's value for an enum value; the zero value and an unknown one are empty.
func keyOf[E comparable](values map[string]E, value E) string {
	for key, v := range values {
		if v == value {
			return key
		}
	}
	return ""
}

func traitsProto(t engine.Traits) *dbselectv1.EngineTraits {
	commands := make([]*dbselectv1.ClientCommand, len(t.ClientCommands))
	for i, h := range t.ClientCommands {
		commands[i] = dbselectv1.ClientCommand_builder{Name: proto.String(h.Command), Arguments: proto.String(h.Args), Description: proto.String(h.Does)}.Build()
	}
	support := make([]*dbselectv1.CapabilitySupport, len(t.Support))
	for i, s := range t.Support {
		support[i] = dbselectv1.CapabilitySupport_builder{
			Capability: s.Capability.Enum(),
			Support:    s.Level.Enum(),
			Note:       proto.String(s.Note),
		}.Build()
	}
	return dbselectv1.EngineTraits_builder{
		Engine:                   t.Engine.Enum(),
		File:                     proto.Bool(t.File),
		Files:                    proto.Bool(t.Files),
		FilePassword:             proto.Bool(t.FilePassword),
		DefaultPort:              proto.Uint32(t.DefaultPort),
		TlsPort:                  proto.Uint32(t.TLSPort),
		TlsModes:                 t.TLSModes,
		EditorDialect:            proto.String(t.EditorDialect),
		FormatDialect:            proto.String(t.FormatDialect),
		ExplainAnalyze:           proto.Bool(t.ExplainAnalyze),
		Support:                  support,
		RequestedAs:              t.RequestedAs.Enum(),
		CreateOptions:            t.CreateOptions,
		Kerberos:                 proto.Bool(t.Kerberos),
		KerberosServicePrincipal: proto.String(t.KerberosServicePrincipal),
		KerberosUsername:         proto.Bool(t.KerberosUsername),
		Protocols:                t.Protocols,
		Jwt:                      proto.Bool(t.JWT),
		ClientCertificate:        proto.Bool(t.ClientCertificate),
		ApiKey:                   proto.Bool(t.APIKey),
		Pooler:                   proto.Bool(t.Pooler),
		Dump:                     t.Dump,
		ClientCommands:           commands,
	}.Build()
}
