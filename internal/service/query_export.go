package service

import (
	"context"

	"connectrpc.com/connect/v2"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/gen/dbselect/v1/dbselectv1connect"
)

func (s *Service) ExportQuery(context.Context, *dbselectv1.ExportQueryRequest, dbselectv1connect.DbSelectServiceExportQueryServerStream) error {
	return connect.NewError(connect.CodeUnimplemented, "exporting a query to a file is not built yet")
}
