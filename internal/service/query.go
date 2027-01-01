package service

import (
	"context"
	"crypto/rand"
	"log/slog"
	"slices"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/gen/dbselect/v1/dbselectv1connect"
	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/folder"
)

// SavedQueryService keeps the queries saved from the SQL editor, in the config file or in the folder.
type SavedQueryService struct {
	store  *config.Store
	folder *folder.Folder
	l      *slog.Logger
}

var _ dbselectv1connect.SavedQueryServiceHandler = (*SavedQueryService)(nil)

func NewSavedQuery(store *config.Store, files *folder.Folder, l *slog.Logger) *SavedQueryService {
	return &SavedQueryService{store: store, folder: files, l: l}
}

func (s *SavedQueryService) ListSavedQueries(_ context.Context, _ *dbselectv1.ListSavedQueriesRequest) (*dbselectv1.ListSavedQueriesResponse, error) {
	queries := s.store.Config().SavedQueries
	out := make([]*dbselectv1.SavedQuery, len(queries))
	for i, q := range queries {
		out[i] = savedQueryProto(q)
	}
	list := s.folder.List()
	for _, q := range list.Queries {
		out = append(out, queryFileProto(q))
	}
	return dbselectv1.ListSavedQueriesResponse_builder{
		SavedQueries:  out,
		FolderMissing: proto.Bool(list.Status == folder.Missing),
	}.Build(), nil
}

func (s *SavedQueryService) CreateSavedQuery(ctx context.Context, req *dbselectv1.CreateSavedQueryRequest) (*dbselectv1.CreateSavedQueryResponse, error) {
	q := savedQueryConfig(req.GetSavedQuery())
	if place := placeOf(req.HasPlace(), req.GetPlace()); place != nil {
		made, err := s.folder.CreateQuery(q.Name, q.SQL, *place)
		if err != nil {
			return nil, saveError(ctx, s.l, s.store, err)
		}
		s.l.InfoContext(ctx, "saved query created in the folder")
		return dbselectv1.CreateSavedQueryResponse_builder{SavedQuery: queryFileProto(made)}.Build(), nil
	}
	q.ID = rand.Text()
	if _, err := s.store.Update(func(c *config.Config) error {
		c.SavedQueries = append(c.SavedQueries, q)
		return nil
	}); err != nil {
		return nil, saveError(ctx, s.l, s.store, err)
	}
	s.l.InfoContext(ctx, "saved query created",
		"id", q.ID,
	)
	return dbselectv1.CreateSavedQueryResponse_builder{SavedQuery: savedQueryProto(q)}.Build(), nil
}

func (s *SavedQueryService) UpdateSavedQuery(ctx context.Context, req *dbselectv1.UpdateSavedQueryRequest) (*dbselectv1.UpdateSavedQueryResponse, error) {
	q := savedQueryConfig(req.GetSavedQuery())
	if req.GetSavedQuery().HasFile() {
		kept, err := s.folder.UpdateQuery(q.ID, req.GetSavedQuery().GetFile().GetRevision(), q.Name, q.SQL)
		if err != nil {
			return nil, saveError(ctx, s.l, s.store, err)
		}
		s.l.InfoContext(ctx, "saved query updated in the folder")
		return dbselectv1.UpdateSavedQueryResponse_builder{SavedQuery: queryFileProto(kept)}.Build(), nil
	}
	if _, err := s.store.Update(func(c *config.Config) error {
		i := savedQueryIndex(c.SavedQueries, q.ID)
		if i < 0 {
			return errNoSavedQuery()
		}
		c.SavedQueries[i] = q
		return nil
	}); err != nil {
		return nil, saveError(ctx, s.l, s.store, err)
	}
	s.l.InfoContext(ctx, "saved query updated",
		"id", q.ID,
	)
	return dbselectv1.UpdateSavedQueryResponse_builder{SavedQuery: savedQueryProto(q)}.Build(), nil
}

func (s *SavedQueryService) DeleteSavedQuery(ctx context.Context, req *dbselectv1.DeleteSavedQueryRequest) (*dbselectv1.DeleteSavedQueryResponse, error) {
	if req.GetRevision() != "" {
		if err := s.folder.DeleteQuery(req.GetId(), req.GetRevision()); err != nil {
			return nil, saveError(ctx, s.l, s.store, err)
		}
		s.l.InfoContext(ctx, "saved query deleted from the folder")
		return &dbselectv1.DeleteSavedQueryResponse{}, nil
	}
	if _, err := s.store.Update(func(c *config.Config) error {
		i := savedQueryIndex(c.SavedQueries, req.GetId())
		if i < 0 {
			return errNoSavedQuery()
		}
		c.SavedQueries = slices.Delete(c.SavedQueries, i, i+1)
		return nil
	}); err != nil {
		return nil, saveError(ctx, s.l, s.store, err)
	}
	s.l.InfoContext(ctx, "saved query deleted",
		"id", req.GetId(),
	)
	return &dbselectv1.DeleteSavedQueryResponse{}, nil
}

func savedQueryIndex(queries []config.SavedQuery, id string) int {
	return slices.IndexFunc(queries, func(q config.SavedQuery) bool { return q.ID == id })
}

func errNoSavedQuery() *connect.Error {
	return connect.NewError(connect.CodeNotFound, "no saved query has that id")
}

func savedQueryConfig(q *dbselectv1.SavedQuery) config.SavedQuery {
	return config.SavedQuery{ID: q.GetId(), Name: q.GetName(), Connection: q.GetConnection(), Across: q.GetAcross(), SQL: q.GetSql()}
}

func savedQueryProto(q config.SavedQuery) *dbselectv1.SavedQuery {
	return dbselectv1.SavedQuery_builder{
		Id:         proto.String(q.ID),
		Name:       proto.String(q.Name),
		Connection: proto.String(q.Connection),
		Sql:        proto.String(q.SQL),
		Across:     proto.Bool(q.Across),
	}.Build()
}
