package service

import (
	"context"
	"errors"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/across"
	"github.com/MicahParks/dbselect/internal/session"
)

// sessionConnections are the connections a query across them may name: the session's own.
type sessionConnections struct {
	service *Service
	session *session.Session
}

func isAcross(db engine.DB) bool {
	_, ok := db.(*across.DB)
	return ok
}

func (c sessionConnections) Open() []across.Source {
	var out []across.Source
	for _, conn := range c.session.Conns() {
		if !isAcross(conn.DB) {
			out = append(out, across.Source{ID: conn.ID, Name: conn.SavedName, DB: conn.DB, Engine: conn.DB.Info().Engine})
		}
	}
	return out
}

func (c sessionConnections) Saved() []string {
	var out []string
	for _, conn := range c.service.store.Config().Connections {
		out = append(out, conn.Name)
	}
	return out
}

func (s *Service) OpenAcross(ctx context.Context, _ *dbselectv1.OpenAcrossRequest) (*dbselectv1.OpenAcrossResponse, error) {
	sess, err := s.session(ctx)
	if err != nil {
		return nil, err
	}
	conn := sess.AddOnce(isAcross, session.NewID(), func() engine.DB { return across.Open(sessionConnections{service: s, session: sess}) })
	return dbselectv1.OpenAcrossResponse_builder{Connection: connectionProto(conn)}.Build(), nil
}

func acrossConn(ctx context.Context, id string) (*across.DB, error) {
	conn, err := openConn(ctx, id)
	if err != nil {
		return nil, err
	}
	return has[*across.DB](conn.DB, "a query across connections")
}

func (s *Service) ListAcrossSources(ctx context.Context, req *dbselectv1.ListAcrossSourcesRequest) (*dbselectv1.ListAcrossSourcesResponse, error) {
	sess, err := s.session(ctx)
	if err != nil {
		return nil, err
	}
	sources := across.Open(sessionConnections{service: s, session: sess}).Sources()
	var names []string
	open := map[string]bool{}
	for _, source := range sources {
		names, open[source.Name] = append(names, source.Name), true
	}
	var out []*dbselectv1.AcrossSource
	for i, source := range sources {
		out = append(out, dbselectv1.AcrossSource_builder{
			ConnectionId: &source.ID, Name: &source.Name, SqlName: proto.String(across.SQLName(names, i)), Engine: &source.Engine,
			DefaultSchema: proto.String(source.DB.Info().DefaultSchema), Unreadable: proto.String(across.Unreadable(source)),
		}.Build())
	}
	for _, conn := range s.store.Config().Connections {
		if open[conn.Name] {
			continue
		}
		names := append(names, conn.Name)
		out = append(out, dbselectv1.AcrossSource_builder{
			Name: &conn.Name, SqlName: proto.String(across.SQLName(names, len(names)-1)), Engine: conn.EngineOf().Enum(),
			Unreadable: proto.String(across.UnreadableEngine(conn.EngineOf())),
		}.Build())
	}
	return dbselectv1.ListAcrossSourcesResponse_builder{Sources: out}.Build(), nil
}

func (s *Service) PlanAcross(ctx context.Context, req *dbselectv1.PlanAcrossRequest) (*dbselectv1.PlanAcrossResponse, error) {
	db, err := acrossConn(ctx, req.GetConnectionId())
	if err != nil {
		return nil, err
	}
	ctx, cancel := queryContext(ctx, s.store)
	defer cancel()
	var cursor *int
	if req.HasCursor() {
		at := int(req.GetCursor())
		cursor = &at
	}
	plan, err := db.Plan(ctx, req.GetSql(), cursor)
	if err != nil {
		return nil, rpcError(db, err)
	}
	out := dbselectv1.PlanAcrossResponse_builder{
		Offset: proto.Uint32(uint32(plan.Offset)), Length: proto.Uint32(uint32(plan.Length)), Reads: across.ReadsProto(plan.Reads), Notices: plan.Notices,
	}
	if plan.TooLarge != nil {
		out.TooLarge = largeReadsProto(plan.TooLarge)
	}
	return out.Build(), nil
}

func largeReadsProto(large *across.LargeRead) *dbselectv1.LargeReads {
	return dbselectv1.LargeReads_builder{Reads: across.ReadsProto(large.Reads), Table: &large.Label, Rows: &large.Rows, FilterBy: large.FilterBy}.Build()
}

// acrossError refuses a statement the customer has to open a connection for, or to agree to, with what to ask.
func acrossError(err error) *connect.Error {
	cerr := connect.NewError(connect.CodeFailedPrecondition, err.Error())
	if large, ok := errors.AsType[*across.LargeRead](err); ok {
		return withDetail(cerr, largeReadsProto(large))
	}
	if closed, ok := errors.AsType[*across.NotOpen](err); ok {
		return withDetail(cerr, dbselectv1.ConnectionsNeeded_builder{SavedNames: closed.Names}.Build())
	}
	return cerr
}
