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
	ctx, cancel := queryContext(ctx, s.store)
	defer cancel()
	file, problem, err := readDBML(ctx, req.GetDbml().GetPath())
	if err != nil {
		return nil, err
	}
	if problem != nil {
		return dbselectv1.CompareSchemasResponse_builder{File: dbselectv1.SchemaFileReport_builder{Problem: problem}.Build()}.Build(), nil
	}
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
	differences, report, err := engine.CompareDBML(ctx, file, schema, engine.FileTarget{
		Schema: snapshot, Listed: listed, Comparison: comparer.Comparison(), Words: engine.WordsOf(target.DB), Comments: comments,
	})
	if err != nil {
		return nil, err
	}
	return dbselectv1.CompareSchemasResponse_builder{Differences: differences, File: report}.Build(), nil
}

// readDBML reads the file at path, or is what keeps it from being compared.
func readDBML(ctx context.Context, path string) (*dbml.File, *dbselectv1.SchemaFileProblem, error) {
	text, problem, err := readSideFile(path, dbml.MaxSize)
	if text == nil {
		return nil, problem, err
	}
	if !utf8.Valid(text) {
		return nil, fileProblem(unreadable, "it is not UTF-8 text"), nil
	}
	file, err := dbml.Parse(ctx, string(text))
	var place *dbml.Error
	switch {
	case err != nil && ctx.Err() != nil:
		return nil, nil, ctx.Err()
	case errors.As(err, &place):
		found := fileProblem(unreadable, place.Message)
		found.SetLine(uint32(place.Line))
		found.SetColumn(uint32(place.Column))
		return nil, found, nil
	case err != nil:
		return nil, fileProblem(unreadable, err.Error()), nil
	case len(file.Tables) == 0:
		return nil, fileProblem(dbselectv1.SchemaFileProblemKind_SCHEMA_FILE_PROBLEM_KIND_EMPTY, "the file names no table"), nil
	}
	return file, nil, nil
}

const unreadable = dbselectv1.SchemaFileProblemKind_SCHEMA_FILE_PROBLEM_KIND_UNREADABLE

func fileProblem(kind dbselectv1.SchemaFileProblemKind, message string) *dbselectv1.SchemaFileProblem {
	return dbselectv1.SchemaFileProblem_builder{Kind: kind.Enum(), Message: new(message)}.Build()
}

// readSideFile reads a compare's file, at most a byte more than limit of it, or is what keeps it from being read.
// The text is nil unless it was read.
func readSideFile(path string, limit int64) ([]byte, *dbselectv1.SchemaFileProblem, error) {
	path, err := outfile.FullPath(path)
	if err != nil {
		return nil, nil, connect.NewError(connect.CodeInvalidArgument, err.Error())
	}
	// A pipe or a device would be read without end.
	info, err := os.Stat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, fileProblem(dbselectv1.SchemaFileProblemKind_SCHEMA_FILE_PROBLEM_KIND_GONE, "the file is not there"), nil
	case err != nil:
		return nil, fileProblem(unreadable, err.Error()), nil
	case !info.Mode().IsRegular():
		return nil, fileProblem(unreadable, "it is not a file"), nil
	}
	in, err := os.Open(path)
	if err != nil {
		return nil, fileProblem(unreadable, err.Error()), nil
	}
	defer in.Close()
	text, err := io.ReadAll(io.LimitReader(in, limit+1))
	if err != nil {
		return nil, fileProblem(unreadable, err.Error()), nil
	}
	return text, nil, nil
}
