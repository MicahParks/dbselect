package service

import (
	"context"

	"google.golang.org/protobuf/types/known/timestamppb"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

func (s *Service) ListActivity(ctx context.Context, req *dbselectv1.ListActivityRequest) (*dbselectv1.ListActivityResponse, error) {
	conn, err := openConn(ctx, req.GetConnectionId())
	if err != nil {
		return nil, err
	}
	lister, err := has[engine.ActivityLister](conn.DB, "the activity view")
	if err != nil {
		return nil, err
	}
	ctx, cancel := queryContext(ctx, s.store)
	defer cancel()
	activity, err := lister.Activity(ctx)
	if err != nil {
		return nil, rpcError(conn.DB, err)
	}
	resp := dbselectv1.ListActivityResponse_builder{Backends: activity.Backends}.Build()
	if !activity.ReadTime.IsZero() {
		resp.SetReadTime(timestamppb.New(activity.ReadTime))
	}
	return resp, nil
}

func (s *Service) CancelBackend(ctx context.Context, req *dbselectv1.CancelBackendRequest) (*dbselectv1.CancelBackendResponse, error) {
	conn, err := openConn(ctx, req.GetConnectionId())
	if err != nil {
		return nil, err
	}
	var signal func(context.Context, engine.Session) error
	if req.GetTerminate() {
		terminator, err := has[engine.SessionTerminator](conn.DB, "ending another session")
		if err != nil {
			return nil, err
		}
		signal = terminator.Terminate
	} else {
		canceller, err := has[engine.QueryCanceller](conn.DB, "cancelling another session's statement")
		if err != nil {
			return nil, err
		}
		signal = canceller.CancelQuery
	}
	ctx, cancel := queryContext(ctx, s.store)
	defer cancel()
	target := engine.Session{PID: req.GetPid(), Serial: req.GetSerial(), QueryID: req.GetQueryId()}
	if req.HasStateChangeTime() {
		target.StateChange = req.GetStateChangeTime().AsTime()
	}
	if err := signal(ctx, target); err != nil {
		return nil, rpcError(conn.DB, err)
	}
	return &dbselectv1.CancelBackendResponse{}, nil
}
