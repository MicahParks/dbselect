package service

import (
	"context"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

func (*Service) GetAccessFile(ctx context.Context, req *dbselectv1.GetAccessFileRequest) (*dbselectv1.GetAccessFileResponse, error) {
	_, db, err := openAs[engine.AccessFile](ctx, req.GetConnectionId(), "being read as an Access database")
	if err != nil {
		return nil, err
	}
	return dbselectv1.GetAccessFileResponse_builder{File: db.AccessFile()}.Build(), nil
}
