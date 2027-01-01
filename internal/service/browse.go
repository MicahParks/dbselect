package service

import (
	"context"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

func (s *Service) ListDatabases(ctx context.Context, req *dbselectv1.ListDatabasesRequest) (*dbselectv1.ListDatabasesResponse, error) {
	conn, err := openConn(ctx, req.GetConnectionId())
	if err != nil {
		return nil, err
	}
	var list func(context.Context) ([]*dbselectv1.Database, error)
	switch lister := conn.DB.(type) {
	case engine.DatabaseLister:
		list = lister.Databases
	case engine.RunDatabaseLister:
		list = lister.RunDatabases
	default:
		return nil, errUnsupported("listing other databases")
	}
	ctx, cancel := queryContext(ctx, s.store)
	defer cancel()
	databases, err := list(ctx)
	if err != nil {
		return nil, rpcError(conn.DB, err)
	}
	return dbselectv1.ListDatabasesResponse_builder{Databases: databases}.Build(), nil
}

func (s *Service) GetCatalog(ctx context.Context, req *dbselectv1.GetCatalogRequest) (*dbselectv1.GetCatalogResponse, error) {
	conn, err := openConn(ctx, req.GetConnectionId())
	if err != nil {
		return nil, err
	}
	ctx, cancel := queryContext(ctx, s.store)
	defer cancel()
	schemas, err := conn.DB.Catalog(ctx, req.GetIncludeSystem())
	if err != nil {
		return nil, rpcError(conn.DB, err)
	}
	return dbselectv1.GetCatalogResponse_builder{Schemas: schemas}.Build(), nil
}

func (s *Service) GetRelation(ctx context.Context, req *dbselectv1.GetRelationRequest) (*dbselectv1.GetRelationResponse, error) {
	conn, err := openConn(ctx, req.GetConnectionId())
	if err != nil {
		return nil, err
	}
	ctx, cancel := queryContext(ctx, s.store)
	defer cancel()
	relation, err := conn.DB.Relation(ctx, req.GetSchema(), req.GetName())
	if err != nil {
		return nil, rpcError(conn.DB, err)
	}
	if relation.GetRowEdits() == dbselectv1.RowEdits_ROW_EDITS_UNSPECIFIED {
		relation.SetRowEdits(rowEdits(conn.DB, relation))
	}
	return dbselectv1.GetRelationResponse_builder{Relation: relation}.Build(), nil
}

func (s *Service) GetSchemaDiagram(ctx context.Context, req *dbselectv1.GetSchemaDiagramRequest) (*dbselectv1.GetSchemaDiagramResponse, error) {
	diagram, err := s.schemaDiagram(ctx, req.GetConnectionId(), req.GetSchema())
	if err != nil {
		return nil, err
	}
	return dbselectv1.GetSchemaDiagramResponse_builder{Diagram: diagram}.Build(), nil
}

func (s *Service) ExportSchemaDiagram(ctx context.Context, req *dbselectv1.ExportSchemaDiagramRequest) (*dbselectv1.ExportSchemaDiagramResponse, error) {
	if req.GetFormat() == dbselectv1.DiagramFormat_DIAGRAM_FORMAT_DBML {
		return s.exportDBML(ctx, req)
	}
	diagram, err := s.schemaDiagram(ctx, req.GetConnectionId(), req.GetSchema())
	if err != nil {
		return nil, err
	}
	text, err := engine.DiagramText(diagram, req.GetSchema(), req.GetTables(), req.GetFormat())
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err.Error())
	}
	return dbselectv1.ExportSchemaDiagramResponse_builder{Text: &text, Truncated: new(diagram.GetTruncated())}.Build(), nil
}

func (s *Service) schemaDiagram(ctx context.Context, connectionID, schema string) (*dbselectv1.SchemaDiagram, error) {
	conn, err := openConn(ctx, connectionID)
	if err != nil {
		return nil, err
	}
	diagrammer, err := has[engine.SchemaDiagrammer](conn.DB, "an ER diagram")
	if err != nil {
		return nil, err
	}
	ctx, cancel := queryContext(ctx, s.store)
	defer cancel()
	diagram, err := diagrammer.SchemaDiagram(ctx, schema)
	if err != nil {
		return nil, rpcError(conn.DB, err)
	}
	return diagram, nil
}

func (s *Service) GetRelationDefinition(ctx context.Context, req *dbselectv1.GetRelationDefinitionRequest) (*dbselectv1.GetRelationDefinitionResponse, error) {
	conn, err := openConn(ctx, req.GetConnectionId())
	if err != nil {
		return nil, err
	}
	ctx, cancel := queryContext(ctx, s.store)
	defer cancel()
	definition, err := engine.Definition(ctx, conn.DB, req.GetSchema(), req.GetName())
	if err != nil {
		return nil, rpcError(conn.DB, err)
	}
	return dbselectv1.GetRelationDefinitionResponse_builder{Definition: proto.String(definition)}.Build(), nil
}

// rowEdits is what an engine that leaves it unset may do to a relation's rows: a new row needs no key, and a
// change or a deletion finds its row by one.
func rowEdits(db engine.DB, r *dbselectv1.RelationDetails) dbselectv1.RowEdits {
	if _, ok := db.(engine.Editor); !ok {
		return dbselectv1.RowEdits_ROW_EDITS_NONE
	}
	switch r.GetKind() {
	case dbselectv1.RelationKind_RELATION_KIND_TABLE, dbselectv1.RelationKind_RELATION_KIND_PARTITIONED_TABLE, dbselectv1.RelationKind_RELATION_KIND_FOREIGN_TABLE:
	default:
		return dbselectv1.RowEdits_ROW_EDITS_NONE
	}
	if len(r.GetRowKey()) == 0 {
		return dbselectv1.RowEdits_ROW_EDITS_INSERT
	}
	return dbselectv1.RowEdits_ROW_EDITS_ALL
}

// merged refuses rows read merged on an engine whose tables never merge them.
func merged(db engine.DB, asked bool) (engine.MergedCounter, error) {
	counter, ok := db.(engine.MergedCounter)
	if asked && !ok {
		return nil, errUnsupported("reading rows merged")
	}
	return counter, nil
}

func (s *Service) GetRows(ctx context.Context, req *dbselectv1.GetRowsRequest) (*dbselectv1.GetRowsResponse, error) {
	conn, err := openConn(ctx, req.GetConnectionId())
	if err != nil {
		return nil, err
	}
	if _, err := merged(conn.DB, req.GetMerged()); err != nil {
		return nil, err
	}
	cfg := s.store.Config()
	limit := req.GetPageSize()
	if limit == 0 {
		limit = cfg.DefaultPageSize
	}
	ctx, cancel := queryContext(ctx, s.store)
	defer cancel()
	p := engine.RowsParams{
		Schema:              req.GetSchema(),
		Name:                req.GetName(),
		Limit:               min(limit, cfg.MaxPageSize),
		Offset:              req.GetOffset(),
		Sort:                req.GetSort(),
		Filters:             req.GetFilters(),
		Where:               req.GetWhere(),
		ExactCountThreshold: cfg.ExactCountThreshold,
		Merged:              req.GetMerged(),
		PageToken:           req.GetPageToken(),
		Total:               req.GetTotal(),
	}
	var result *dbselectv1.ResultSet
	var total *dbselectv1.RowCount
	var next string
	if pager, ok := conn.DB.(engine.TokenPager); ok {
		result, total, next, err = pager.RowsPage(ctx, p)
	} else {
		result, total, err = conn.DB.Rows(ctx, p)
	}
	if err != nil {
		return nil, rpcError(conn.DB, err)
	}
	resp := dbselectv1.GetRowsResponse_builder{Result: result, Total: total}
	if next != "" {
		resp.NextPageToken = &next
	}
	return resp.Build(), nil
}

func (s *Service) CountRows(ctx context.Context, req *dbselectv1.CountRowsRequest) (*dbselectv1.CountRowsResponse, error) {
	conn, err := openConn(ctx, req.GetConnectionId())
	if err != nil {
		return nil, err
	}
	counter, err := merged(conn.DB, req.GetMerged())
	if err != nil {
		return nil, err
	}
	ctx, cancel := queryContext(ctx, s.store)
	defer cancel()
	count := conn.DB.Count
	if req.GetMerged() {
		count = counter.CountMerged
	}
	n, err := count(ctx, req.GetSchema(), req.GetName(), req.GetFilters(), req.GetWhere())
	if err != nil {
		return nil, rpcError(conn.DB, err)
	}
	return dbselectv1.CountRowsResponse_builder{Count: proto.Uint64(n)}.Build(), nil
}

func (s *Service) GetRowsProgress(ctx context.Context, req *dbselectv1.GetRowsProgressRequest) (*dbselectv1.GetRowsProgressResponse, error) {
	conn, err := openConn(ctx, req.GetConnectionId())
	if err != nil {
		return nil, err
	}
	reader, err := has[engine.RowsProgresser](conn.DB, "the progress of a read")
	if err != nil {
		return nil, err
	}
	resp := &dbselectv1.GetRowsProgressResponse{}
	if share, looking := reader.RowsProgress(req.GetSchema(), req.GetName()); looking {
		resp.SetShare(share)
	}
	return resp, nil
}

func (s *Service) ListDistinctValues(ctx context.Context, req *dbselectv1.ListDistinctValuesRequest) (*dbselectv1.ListDistinctValuesResponse, error) {
	conn, err := openConn(ctx, req.GetConnectionId())
	if err != nil {
		return nil, err
	}
	limit := req.GetLimit()
	if limit == 0 || limit > 500 {
		limit = 100
	}
	ctx, cancel := queryContext(ctx, s.store)
	defer cancel()
	values, truncated, err := conn.DB.DistinctValues(ctx, req.GetSchema(), req.GetName(), req.GetColumn(), limit)
	if err != nil {
		return nil, rpcError(conn.DB, err)
	}
	return dbselectv1.ListDistinctValuesResponse_builder{Values: values, Truncated: proto.Bool(truncated)}.Build(), nil
}
