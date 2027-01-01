package server

import (
	"testing"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

func TestDebugUnsupported(t *testing.T) {
	_, b, id := seeded(t)
	ctx := t.Context()
	call := dbselectv1.DebugCall_builder{Statement: proto.String("SELECT 1")}.Build()
	_, check := b.debug.CheckDebug(ctx, dbselectv1.CheckDebugRequest_builder{ConnectionId: proto.String(id), Call: call}.Build())
	_, source := b.debug.GetDebugSource(ctx, dbselectv1.GetDebugSourceRequest_builder{ConnectionId: proto.String(id)}.Build())
	_, prepare := b.debug.PrepareDebug(ctx, dbselectv1.PrepareDebugRequest_builder{ConnectionId: proto.String(id)}.Build())
	_, end := b.debug.EndDebug(ctx, dbselectv1.EndDebugRequest_builder{ConnectionId: proto.String(id), DebugId: proto.String("one")}.Build())
	stream, start := b.debug.StartDebug(ctx, dbselectv1.StartDebugRequest_builder{ConnectionId: proto.String(id), DebugId: proto.String("one"), Call: call}.Build())
	if start == nil {
		_, start = stream.Receive()
		_ = stream.Close()
	}
	for name, err := range map[string]error{"check": check, "source": source, "prepare": prepare, "end": end, "start": start} {
		t.Run(name, func(t *testing.T) { wantCode(t, err, connect.CodeUnimplemented) })
	}
}
