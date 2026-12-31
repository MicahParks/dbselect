package service

import (
	"context"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/session"
)

func openPipelines(ctx context.Context, connectionID string) (*session.Conn, engine.PipelineEditor, error) {
	conn, err := openConn(ctx, connectionID)
	if err != nil {
		return nil, nil, err
	}
	editor, err := has[engine.PipelineEditor](conn.DB, "a pipeline's stages")
	return conn, editor, err
}

func (s *Service) ReadPipeline(ctx context.Context, req *dbselectv1.ReadPipelineRequest) (*dbselectv1.ReadPipelineResponse, error) {
	_, editor, err := openPipelines(ctx, req.GetConnectionId())
	if err != nil {
		return nil, err
	}
	pipeline, places := editor.ReadPipeline(req.GetSql(), int(req.GetCursor()))
	return dbselectv1.ReadPipelineResponse_builder{Pipeline: pipeline, Pipelines: places}.Build(), nil
}

func (s *Service) EditPipeline(ctx context.Context, req *dbselectv1.EditPipelineRequest) (*dbselectv1.EditPipelineResponse, error) {
	conn, editor, err := openPipelines(ctx, req.GetConnectionId())
	if err != nil {
		return nil, err
	}
	sql, err := editor.EditPipeline(req.GetSql(), int(req.GetCursor()), req.GetEdit())
	if err != nil {
		return nil, rpcError(conn.DB, err)
	}
	pipeline, _ := editor.ReadPipeline(sql, int(req.GetCursor()))
	return dbselectv1.EditPipelineResponse_builder{Sql: proto.String(sql), Pipeline: pipeline}.Build(), nil
}

func (s *Service) PreviewPipeline(ctx context.Context, req *dbselectv1.PreviewPipelineRequest) (*dbselectv1.PreviewPipelineResponse, error) {
	conn, editor, err := openPipelines(ctx, req.GetConnectionId())
	if err != nil {
		return nil, err
	}
	preview, err := editor.PreviewPipeline(ctx, engine.PreviewParams{
		SQL:       req.GetSql(),
		Cursor:    int(req.GetCursor()),
		Database:  conn.ConsoleDatabase(req.GetConsoleId()),
		Stage:     int(req.GetStage()),
		Sample:    req.GetSample(),
		DrawAgain: req.GetDrawAgain(),
		Count:     req.GetCount(),
	})
	if err != nil {
		return nil, rpcError(conn.DB, err)
	}
	return dbselectv1.PreviewPipelineResponse_builder{Preview: preview}.Build(), nil
}

func (s *Service) ListPipelineOperators(ctx context.Context, req *dbselectv1.ListPipelineOperatorsRequest) (*dbselectv1.ListPipelineOperatorsResponse, error) {
	_, editor, err := openPipelines(ctx, req.GetConnectionId())
	if err != nil {
		return nil, err
	}
	return dbselectv1.ListPipelineOperatorsResponse_builder{
		Operators:        editor.PipelineOperators(),
		SampleSize:       proto.Uint32(engine.PipelineSampleSize),
		TimeLimitSeconds: proto.Uint32(uint32(engine.PipelinePreviewTime.Seconds())),
	}.Build(), nil
}
