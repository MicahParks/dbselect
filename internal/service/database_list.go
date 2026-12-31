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
)

// DatabaseListService keeps the lists of databases a query runs on in the config file.
type DatabaseListService struct {
	store *config.Store
	l     *slog.Logger
}

var _ dbselectv1connect.DatabaseListServiceHandler = (*DatabaseListService)(nil)

func NewDatabaseList(store *config.Store, l *slog.Logger) *DatabaseListService {
	return &DatabaseListService{store: store, l: l}
}

func (s *DatabaseListService) ListDatabaseLists(_ context.Context, _ *dbselectv1.ListDatabaseListsRequest) (*dbselectv1.ListDatabaseListsResponse, error) {
	lists := s.store.Config().DatabaseLists
	out := make([]*dbselectv1.DatabaseList, len(lists))
	for i, list := range lists {
		out[i] = databaseListProto(list)
	}
	return dbselectv1.ListDatabaseListsResponse_builder{DatabaseLists: out}.Build(), nil
}

func (s *DatabaseListService) CreateDatabaseList(ctx context.Context, req *dbselectv1.CreateDatabaseListRequest) (*dbselectv1.CreateDatabaseListResponse, error) {
	list := databaseListConfig(req.GetDatabaseList())
	list.ID = rand.Text()
	if _, err := s.store.Update(func(c *config.Config) error {
		c.DatabaseLists = append(c.DatabaseLists, list)
		return nil
	}); err != nil {
		return nil, saveError(ctx, s.l, s.store, err)
	}
	s.l.InfoContext(ctx, "database list created",
		"id", list.ID,
	)
	return dbselectv1.CreateDatabaseListResponse_builder{DatabaseList: databaseListProto(list)}.Build(), nil
}

func (s *DatabaseListService) UpdateDatabaseList(ctx context.Context, req *dbselectv1.UpdateDatabaseListRequest) (*dbselectv1.UpdateDatabaseListResponse, error) {
	list := databaseListConfig(req.GetDatabaseList())
	if _, err := s.store.Update(func(c *config.Config) error {
		i := databaseListIndex(c.DatabaseLists, list.ID)
		if i < 0 {
			return errNoDatabaseList()
		}
		c.DatabaseLists[i] = list
		return nil
	}); err != nil {
		return nil, saveError(ctx, s.l, s.store, err)
	}
	s.l.InfoContext(ctx, "database list updated",
		"id", list.ID,
	)
	return dbselectv1.UpdateDatabaseListResponse_builder{DatabaseList: databaseListProto(list)}.Build(), nil
}

func (s *DatabaseListService) DeleteDatabaseList(ctx context.Context, req *dbselectv1.DeleteDatabaseListRequest) (*dbselectv1.DeleteDatabaseListResponse, error) {
	if _, err := s.store.Update(func(c *config.Config) error {
		i := databaseListIndex(c.DatabaseLists, req.GetId())
		if i < 0 {
			return errNoDatabaseList()
		}
		c.DatabaseLists = slices.Delete(c.DatabaseLists, i, i+1)
		return nil
	}); err != nil {
		return nil, saveError(ctx, s.l, s.store, err)
	}
	s.l.InfoContext(ctx, "database list deleted",
		"id", req.GetId(),
	)
	return &dbselectv1.DeleteDatabaseListResponse{}, nil
}

func databaseListIndex(lists []config.DatabaseList, id string) int {
	return slices.IndexFunc(lists, func(list config.DatabaseList) bool { return list.ID == id })
}

func errNoDatabaseList() *connect.Error {
	return connect.NewError(connect.CodeNotFound, "that list is no longer saved")
}

func databaseListConfig(list *dbselectv1.DatabaseList) config.DatabaseList {
	databases := make([]config.ListedDatabase, len(list.GetDatabases()))
	for i, d := range list.GetDatabases() {
		databases[i] = config.ListedDatabase{Connection: d.GetConnection(), Database: d.GetDatabase()}
	}
	return config.DatabaseList{ID: list.GetId(), Name: list.GetName(), Databases: databases}
}

func databaseListProto(list config.DatabaseList) *dbselectv1.DatabaseList {
	databases := make([]*dbselectv1.ListedDatabase, len(list.Databases))
	for i, d := range list.Databases {
		databases[i] = dbselectv1.ListedDatabase_builder{
			Connection: proto.String(d.Connection),
			Database:   proto.String(d.Database),
		}.Build()
	}
	return dbselectv1.DatabaseList_builder{
		Id:        proto.String(list.ID),
		Name:      proto.String(list.Name),
		Databases: databases,
	}.Build()
}
