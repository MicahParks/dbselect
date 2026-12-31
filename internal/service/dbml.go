package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"unicode/utf8"

	"connectrpc.com/connect/v2"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/dbml"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/outfile"
)

func (s *Service) exportDBML(ctx context.Context, req *dbselectv1.ExportSchemaDiagramRequest) (*dbselectv1.ExportSchemaDiagramResponse, error) {
	conn, err := openConn(ctx, req.GetConnectionId())
	if err != nil {
		return nil, err
	}
	if _, err := has[engine.SchemaDiagrammer](conn.DB, "an ER diagram"); err != nil {
		return nil, err
	}
	ctx, cancel := queryContext(ctx, s.store)
	defer cancel()
	listed, snapshot, err := readSchema(ctx, conn, req.GetSchema())
	if err != nil {
		return nil, err
	}
	text, report, err := engine.DBMLText(snapshot, listed, req.GetTables(), engine.ComparisonOf(conn.DB), engine.WordsOf(conn.DB))
	if err != nil {
		return nil, connect.NewError(connect.CodeInvalidArgument, err.Error())
	}
	return dbselectv1.ExportSchemaDiagramResponse_builder{Text: &text, Dbml: report}.Build(), nil
}

// compareDBML compares a schema with what a DBML file says. A file that cannot be is the answer's problem, not
// an error: the person mends it and compares again.
func (s *Service) compareDBML(ctx context.Context, req *dbselectv1.CompareSchemasRequest) (*dbselectv1.CompareSchemasResponse, error) {
	target, err := openConn(ctx, req.GetTarget().GetConnectionId())
	if err != nil {
		return nil, err
	}
	comparer, err := has[engine.SchemaComparer](target.DB, "comparing schemas")
	if err != nil {
		return nil, err
	}
	if req.GetTarget().GetSchema() == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, "a compare needs a schema on each side")
	}
	file, problem, err := readDBML(req.GetDbml().GetPath())
	if err != nil {
		return nil, err
	}
	if problem != nil {
		return dbselectv1.CompareSchemasResponse_builder{File: dbselectv1.SchemaFileReport_builder{Problem: problem}.Build()}.Build(), nil
	}
	ctx, cancel := queryContext(ctx, s.store)
	defer cancel()
	listed, snapshot, err := readSchema(ctx, target, req.GetTarget().GetSchema())
	if err != nil {
		return nil, err
	}
	schemas := file.Schemas()
	schema := schemas[0]
	switch wanted := req.GetDbml(); {
	case wanted.HasSchema():
		if schema = wanted.GetSchema(); !slices.Contains(schemas, schema) {
			return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Sprintf("the file has no schema %s", schema))
		}
	case slices.Contains(schemas, req.GetTarget().GetSchema()):
		schema = req.GetTarget().GetSchema()
	case slices.Contains(schemas, ""):
		schema = ""
	}
	_, comments := target.DB.(engine.CommentAlterer)
	differences, report := engine.CompareDBML(file, schema, engine.FileTarget{
		Schema: snapshot, Listed: listed, Comparison: comparer.Comparison(), Words: engine.WordsOf(target.DB), Comments: comments,
	})
	return dbselectv1.CompareSchemasResponse_builder{Differences: differences, File: report}.Build(), nil
}

// readDBML reads the file at path, or is what keeps it from being compared.
func readDBML(path string) (*dbml.File, *dbselectv1.SchemaFileProblem, error) {
	path, err := outfile.FullPath(path)
	if err != nil {
		return nil, nil, connect.NewError(connect.CodeInvalidArgument, err.Error())
	}
	problem := func(kind dbselectv1.SchemaFileProblemKind, message string) (*dbml.File, *dbselectv1.SchemaFileProblem, error) {
		return nil, dbselectv1.SchemaFileProblem_builder{Kind: kind.Enum(), Message: new(message)}.Build(), nil
	}
	const unreadable = dbselectv1.SchemaFileProblemKind_SCHEMA_FILE_PROBLEM_KIND_UNREADABLE
	// A pipe or a device would be read without end.
	info, err := os.Stat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return problem(dbselectv1.SchemaFileProblemKind_SCHEMA_FILE_PROBLEM_KIND_GONE, "the file is not there")
	case err != nil:
		return problem(unreadable, err.Error())
	case !info.Mode().IsRegular():
		return problem(unreadable, "it is not a file")
	}
	in, err := os.Open(path)
	if err != nil {
		return problem(unreadable, err.Error())
	}
	defer in.Close()
	text, err := io.ReadAll(io.LimitReader(in, dbml.MaxSize+1))
	switch {
	case err != nil:
		return problem(unreadable, err.Error())
	case !utf8.Valid(text):
		return problem(unreadable, "it is not UTF-8 text")
	}
	file, err := dbml.Parse(string(text))
	var place *dbml.Error
	switch {
	case errors.As(err, &place):
		_, found, _ := problem(unreadable, place.Message)
		found.SetLine(uint32(place.Line))
		found.SetColumn(uint32(place.Column))
		return nil, found, nil
	case err != nil:
		return problem(unreadable, err.Error())
	case len(file.Tables) == 0:
		return problem(dbselectv1.SchemaFileProblemKind_SCHEMA_FILE_PROBLEM_KIND_EMPTY, "the file names no table")
	}
	return file, nil, nil
}
