package service

import (
	"context"

	"connectrpc.com/connect/v2"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// previewedRows is how many of a file's first rows a preview shows.
const previewedRows = 20

func (s *Service) SetOpenFiles(ctx context.Context, req *dbselectv1.SetOpenFilesRequest) (*dbselectv1.SetOpenFilesResponse, error) {
	conn, err := openConn(ctx, req.GetConnectionId())
	if err != nil {
		return nil, err
	}
	files, err := has[engine.DataFiles](conn.DB, "data files")
	if err != nil {
		return nil, err
	}
	if err := files.SetFiles(ctx, req.GetFiles(), req.GetFilePasswords()); err != nil {
		return nil, rpcError(conn.DB, err)
	}
	_, unopened := files.OpenFiles()
	return dbselectv1.SetOpenFilesResponse_builder{Connection: connectionProto(conn), UnopenedFiles: unopened}.Build(), nil
}

func (s *Service) GetOpenFile(ctx context.Context, req *dbselectv1.GetOpenFileRequest) (*dbselectv1.GetOpenFileResponse, error) {
	conn, err := openConn(ctx, req.GetConnectionId())
	if err != nil {
		return nil, err
	}
	files, err := has[engine.DataFiles](conn.DB, "data files")
	if err != nil {
		return nil, err
	}
	file, err := files.OpenFile(req.GetTable())
	if err != nil {
		return nil, rpcError(conn.DB, err)
	}
	return dbselectv1.GetOpenFileResponse_builder{File: file}.Build(), nil
}

func (s *Service) ListFileProblems(ctx context.Context, req *dbselectv1.ListFileProblemsRequest) (*dbselectv1.ListFileProblemsResponse, error) {
	conn, err := openConn(ctx, req.GetConnectionId())
	if err != nil {
		return nil, err
	}
	files, err := has[engine.DataFiles](conn.DB, "data files")
	if err != nil {
		return nil, err
	}
	ctx, cancel := queryContext(ctx, s.store)
	defer cancel()
	problems, err := files.FileProblems(ctx, req.GetTable())
	if err != nil {
		return nil, rpcError(conn.DB, err)
	}
	return dbselectv1.ListFileProblemsResponse_builder{Problems: problems}.Build(), nil
}

func (s *Service) SummarizeFileColumn(ctx context.Context, req *dbselectv1.SummarizeFileColumnRequest) (*dbselectv1.SummarizeFileColumnResponse, error) {
	conn, err := openConn(ctx, req.GetConnectionId())
	if err != nil {
		return nil, err
	}
	files, err := has[engine.DataFiles](conn.DB, "data files")
	if err != nil {
		return nil, err
	}
	ctx, cancel := queryContext(ctx, s.store)
	defer cancel()
	summary, err := files.SummarizeColumn(ctx, req.GetTable(), req.GetColumn())
	if err != nil {
		return nil, rpcError(conn.DB, err)
	}
	return dbselectv1.SummarizeFileColumnResponse_builder{Summary: summary}.Build(), nil
}

func (s *Service) FindFileRow(ctx context.Context, req *dbselectv1.FindFileRowRequest) (*dbselectv1.FindFileRowResponse, error) {
	conn, err := openConn(ctx, req.GetConnectionId())
	if err != nil {
		return nil, err
	}
	files, err := has[engine.DataFiles](conn.DB, "data files")
	if err != nil {
		return nil, err
	}
	ctx, cancel := queryContext(ctx, s.store)
	defer cancel()
	place, found, err := files.FindRow(ctx, req.GetTable(), req.GetNumber())
	if err != nil {
		return nil, rpcError(conn.DB, err)
	}
	return dbselectv1.FindFileRowResponse_builder{Place: &place, Found: &found}.Build(), nil
}

func (s *Service) PreviewFile(ctx context.Context, req *dbselectv1.PreviewFileRequest) (*dbselectv1.PreviewFileResponse, error) {
	driver, _ := s.drivers.For(dbselectv1.Engine_ENGINE_FILES)
	previewer, ok := driver.(engine.FilePreviewer)
	if !ok {
		return nil, errUnsupported("data files")
	}
	if req.GetConnectionId() != "" {
		// It knows the password of a file it has open.
		conn, err := openConn(ctx, req.GetConnectionId())
		if err != nil {
			return nil, err
		}
		if open, ok := conn.DB.(engine.FilePreviewer); ok {
			previewer = open
		}
	}
	ctx, cancel := queryContext(ctx, s.store)
	defer cancel()
	preview, err := previewer.PreviewFile(ctx, req.GetFile(), previewedRows)
	if err != nil {
		if qe := driver.Describe(err); qe != nil {
			return nil, refusedError(qe)
		}
		return nil, connect.NewError(connect.CodeInvalidArgument, err.Error())
	}
	return dbselectv1.PreviewFileResponse_builder{Preview: preview}.Build(), nil
}
