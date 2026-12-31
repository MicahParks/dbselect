package service

import (
	"context"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

const dumpFiles = "database dumps"

func (s *Service) FindDumps(_ context.Context, req *dbselectv1.FindDumpsRequest) (*dbselectv1.FindDumpsResponse, error) {
	driver, _ := s.drivers.For(dbselectv1.Engine_ENGINE_FILES)
	finder, ok := driver.(engine.DumpFinder)
	if !ok {
		return nil, errUnsupported(dumpFiles)
	}
	var found []string
	for _, path := range req.GetPaths() {
		if finder.IsDump(path) {
			found = append(found, path)
		}
	}
	return dbselectv1.FindDumpsResponse_builder{Paths: found}.Build(), nil
}

func dumpFile(ctx context.Context, connectionID string) (engine.DumpFile, error) {
	conn, err := openConn(ctx, connectionID)
	if err != nil {
		return nil, err
	}
	return has[engine.DumpFile](conn.DB, dumpFiles)
}

func (s *Service) GetDump(ctx context.Context, req *dbselectv1.GetDumpRequest) (*dbselectv1.GetDumpResponse, error) {
	dump, err := dumpFile(ctx, req.GetConnectionId())
	if err != nil {
		return nil, err
	}
	return dbselectv1.GetDumpResponse_builder{Dump: dump.Dump()}.Build(), nil
}

func (s *Service) ListDumpItems(ctx context.Context, req *dbselectv1.ListDumpItemsRequest) (*dbselectv1.ListDumpItemsResponse, error) {
	dump, err := dumpFile(ctx, req.GetConnectionId())
	if err != nil {
		return nil, err
	}
	return dbselectv1.ListDumpItemsResponse_builder{Items: dump.DumpItems(req.GetKind())}.Build(), nil
}

func (s *Service) GetDumpDefinition(ctx context.Context, req *dbselectv1.GetDumpDefinitionRequest) (*dbselectv1.GetDumpDefinitionResponse, error) {
	dump, err := dumpFile(ctx, req.GetConnectionId())
	if err != nil {
		return nil, err
	}
	kind, name := engine.DumpRelation, req.GetRelation()
	switch req.WhichObject() {
	case dbselectv1.GetDumpDefinitionRequest_Sequence_case:
		kind, name = engine.DumpSequence, req.GetSequence()
	case dbselectv1.GetDumpDefinitionRequest_Routine_case:
		kind, name = engine.DumpRoutine, req.GetRoutine()
	}
	text, line, err := dump.DumpDefinition(req.GetSchema(), kind, name)
	if err != nil {
		return nil, rpcError(dump, err)
	}
	return dbselectv1.GetDumpDefinitionResponse_builder{Definition: &text, Line: &line}.Build(), nil
}

func (s *Service) SetDumpReading(ctx context.Context, req *dbselectv1.SetDumpReadingRequest) (*dbselectv1.SetDumpReadingResponse, error) {
	dump, err := dumpFile(ctx, req.GetConnectionId())
	if err != nil {
		return nil, err
	}
	dump.SetReading(req.GetReading())
	return dbselectv1.SetDumpReadingResponse_builder{Dump: dump.Dump()}.Build(), nil
}
