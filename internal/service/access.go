package service

import (
	"context"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

func (*Service) GetAccessFile(ctx context.Context, req *dbselectv1.GetAccessFileRequest) (*dbselectv1.GetAccessFileResponse, error) {
	conn, err := openConn(ctx, req.GetConnectionId())
	if err != nil {
		return nil, err
	}
	db, lacks := has[engine.AccessFile](conn.DB, "being read as an Access database")
	if lacks != nil {
		return nil, lacks
	}
	return dbselectv1.GetAccessFileResponse_builder{File: db.AccessFile()}.Build(), nil
}
