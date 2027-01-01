package service

import (
	"context"
	"errors"
	"strings"
	"time"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/gen/dbselect/v1/dbselectv1connect"
	"github.com/MicahParks/dbselect/internal/approval"
)

// maxReason is the longest reason for a refusal a client is told.
const maxReason = 2000

// ApprovalService is the window's side of the writes AI clients ask for. It logs nothing: what was asked and decided
// stays in memory.
type ApprovalService struct {
	approvals *approval.Broker
}

var _ dbselectv1connect.ApprovalServiceHandler = (*ApprovalService)(nil)

func NewApproval(approvals *approval.Broker) *ApprovalService {
	return &ApprovalService{approvals: approvals}
}

func (s *ApprovalService) WatchApprovals(ctx context.Context, _ *dbselectv1.WatchApprovalsRequest, stream dbselectv1connect.ApprovalServiceWatchApprovalsServerStream) error {
	return s.approvals.Watch(ctx, func(all []approval.Approval) error {
		out := make([]*dbselectv1.Approval, len(all))
		for i, a := range all {
			out[i] = approvalProto(a)
		}
		return stream.Send(dbselectv1.WatchApprovalsResponse_builder{Approvals: out}.Build())
	})
}

func (s *ApprovalService) DecideApproval(_ context.Context, req *dbselectv1.DecideApprovalRequest) (*dbselectv1.DecideApprovalResponse, error) {
	var err error
	switch req.WhichDecision() {
	case dbselectv1.DecideApprovalRequest_Approve_case:
		err = s.approvals.Approve(req.GetId(), req.GetText())
	case dbselectv1.DecideApprovalRequest_Refuse_case:
		reason := strings.TrimSpace(req.GetRefuse().GetReason())
		if len(reason) > maxReason {
			return nil, connect.NewError(connect.CodeInvalidArgument, "the reason is too long: say it in fewer words")
		}
		err = s.approvals.Refuse(req.GetId(), reason)
	default:
		return nil, connect.NewError(connect.CodeInvalidArgument, "a decision approves or refuses")
	}
	if err != nil {
		return nil, approvalError(err)
	}
	return &dbselectv1.DecideApprovalResponse{}, nil
}

func (s *ApprovalService) StopApproval(_ context.Context, req *dbselectv1.StopApprovalRequest) (*dbselectv1.StopApprovalResponse, error) {
	if err := s.approvals.Stop(req.GetId()); err != nil {
		return nil, approvalError(err)
	}
	return &dbselectv1.StopApprovalResponse{}, nil
}

func approvalError(err error) *connect.Error {
	switch {
	case errors.Is(err, approval.ErrNotFound):
		return connect.NewError(connect.CodeNotFound, "no request has that id: it may be of an earlier start of dbSelect")
	case errors.Is(err, approval.ErrNotWaiting):
		return connect.NewError(connect.CodeFailedPrecondition, "the request no longer waits: nothing was approved")
	case errors.Is(err, approval.ErrNotRunning):
		return connect.NewError(connect.CodeFailedPrecondition, "the request does not run: there is nothing to stop")
	case errors.Is(err, approval.ErrOtherText):
		return connect.NewError(connect.CodeFailedPrecondition, "the text shown is not the request's: nothing was approved")
	case errors.Is(err, approval.ErrChanged):
		return connect.NewError(connect.CodeFailedPrecondition, "the connection changed after the request was shown: nothing was approved, and the AI client was told")
	}
	return connect.NewError(connect.CodeInternal, "the decision was not taken")
}

func approvalProto(a approval.Approval) *dbselectv1.Approval {
	outcomes := make([]*dbselectv1.StatementOutcome, len(a.Outcomes))
	for i, o := range a.Outcomes {
		outcomes[i] = dbselectv1.StatementOutcome_builder{
			Statement:    proto.Uint32(uint32(o.Statement)),
			Command:      proto.String(o.Command),
			RowsAffected: proto.Uint64(o.RowsAffected),
			Error:        proto.String(o.Error),
		}.Build()
	}
	return dbselectv1.Approval_builder{
		Id:         &a.ID,
		Kind:       a.Kind.Enum(),
		State:      a.State.Enum(),
		Connection: &a.Connection,
		Engine:     a.Engine.Enum(),
		Host:       proto.String(a.Host),
		Database:   proto.String(a.Database),
		Username:   proto.String(a.Username),
		Client:     proto.String(a.Client),
		Text:       &a.Text,
		CreateTime: timestamppb.New(a.Asked),
		ExpireTime: timestamppb.New(a.Expires),
		DecideTime: stamp(a.Decided),
		Reason:     proto.String(a.Reason),
		Outcomes:   outcomes,
		Failure:    proto.String(a.Failure),
		ClientLeft: proto.Bool(a.ClientLeft),
	}.Build()
}

// stamp is a time as the API carries it, unset where it has not come.
func stamp(t time.Time) *timestamppb.Timestamp {
	if t.IsZero() {
		return nil
	}
	return timestamppb.New(t)
}
