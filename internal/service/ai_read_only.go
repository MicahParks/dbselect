package service

import (
	"context"
	"errors"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

func (s *Service) CheckAiReadOnly(ctx context.Context, req *dbselectv1.CheckAiReadOnlyRequest) (*dbselectv1.CheckAiReadOnlyResponse, error) {
	conn, err := openConn(ctx, req.GetConnectionId())
	if err != nil {
		return nil, err
	}
	holder, ok := conn.DB.(engine.LoginHolder)
	if !ok {
		return &dbselectv1.CheckAiReadOnlyResponse{}, nil
	}
	ctx, cancel := queryContext(ctx, s.store)
	defer cancel()
	err = holder.HoldsLogin(ctx)
	if unheld := new(engine.NotHeldError); errors.As(err, &unheld) {
		return dbselectv1.CheckAiReadOnlyResponse_builder{Refused: proto.Bool(true), Server: proto.String(unheld.Server), Login: proto.String(unheld.Login)}.Build(), nil
	}
	if err != nil {
		return nil, rpcError(conn.DB, err)
	}
	return &dbselectv1.CheckAiReadOnlyResponse{}, nil
}
