package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"connectrpc.com/connect/v2"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/license"
	"github.com/MicahParks/dbselect/internal/outfile"
	"github.com/MicahParks/dbselect/internal/snapshot"
)

// SaveSchemaSnapshot reads a schema whole, then writes its file. One that holds the same structure is left as it
// is, so its date and its history say when the structure changed.
func (s *Service) SaveSchemaSnapshot(ctx context.Context, req *dbselectv1.SaveSchemaSnapshotRequest) (*dbselectv1.SaveSchemaSnapshotResponse, error) {
	conn, err := openConn(ctx, req.GetConnectionId())
	if err != nil {
		return nil, err
	}
	db, err := has[engine.Snapshotter](conn.DB, "a schema snapshot")
	if err != nil {
		return nil, err
	}
	var path string
	if !req.GetValidateOnly() {
		if path, err = outfile.FullPath(req.GetPath()); err != nil {
			return nil, exportFileError(err)
		}
	}
	ctx, cancel := queryContext(ctx, s.store)
	defer cancel()
	file, err := engine.TakeSnapshot(ctx, db, req.GetSchema(), time.Now(), license.Version())
	if err != nil {
		return nil, schemaError(conn.DB, err)
	}
	resp := dbselectv1.SaveSchemaSnapshotResponse_builder{Path: new(path), Contents: engine.Contents(file)}.Build()
	if req.GetValidateOnly() {
		return resp, nil
	}
	if text, _, _ := readSideFile(path, snapshot.MaxSize); text != nil {
		if there, err := snapshot.Decode(text); err == nil && snapshot.Same(there, file) {
			resp.SetUnchanged(true)
			return resp, nil
		}
	}
	text, err := snapshot.Encode(file)
	if err != nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, fmt.Sprintf("the schema cannot be written as a snapshot: %v", err))
	}
	if len(text) > snapshot.MaxSize {
		return nil, connect.NewError(connect.CodeFailedPrecondition, fmt.Sprintf("the snapshot is larger than %d MB, which no compare would read", snapshot.MaxSize>>20))
	}
	if err := writeFile(path, text, req.GetOverwrite()); err != nil {
		return nil, exportFileError(err)
	}
	return resp, nil
}

// writeFile writes a file whole or not at all.
func writeFile(path string, text []byte, overwrite bool) error {
	out, finish, err := outfile.Create(path, path+".part", overwrite)
	if err != nil {
		return err
	}
	defer func() { _ = finish(false) }()
	if _, err := out.Write(text); err != nil {
		return err
	}
	return finish(true)
}

// readSnapshot reads the snapshot at path, or is what keeps it from being compared.
func readSnapshot(path string) (*snapshot.File, *dbselectv1.SchemaFileProblem, error) {
	text, problem, err := readSideFile(path, snapshot.MaxSize)
	if text == nil {
		return nil, problem, err
	}
	file, err := snapshot.Decode(text)
	var place *snapshot.Error
	switch {
	case errors.As(err, &place):
		kind := unreadable
		if place.Newer {
			kind = dbselectv1.SchemaFileProblemKind_SCHEMA_FILE_PROBLEM_KIND_NEWER
		}
		found := fileProblem(kind, place.Message)
		found.SetLine(uint32(place.Line))
		return nil, found, nil
	case err != nil:
		return nil, fileProblem(unreadable, err.Error()), nil
	}
	return file, nil, nil
}

// snapshotEngine is a snapshot's engine as a person names it, or its own word where this version has none.
func (s *Service) snapshotEngine(f *snapshot.File) string {
	if e, ok := engine.ByName(f.Engine); ok {
		return s.engineName(e)
	}
	return f.Engine
}

func (s *Service) compareSnapshot(ctx context.Context, req *dbselectv1.CompareSchemasRequest) (*dbselectv1.CompareSchemasResponse, error) {
	target, err := openConn(ctx, req.GetTarget().GetConnectionId())
	if err != nil {
		return nil, err
	}
	if req.GetTarget().GetSchema() == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, "a compare needs a schema on each side")
	}
	db, err := has[engine.Snapshotter](target.DB, "comparing a schema with a snapshot")
	if err != nil {
		return nil, err
	}
	refused := func(problem *dbselectv1.SchemaFileProblem) *dbselectv1.CompareSchemasResponse {
		return dbselectv1.CompareSchemasResponse_builder{File: dbselectv1.SchemaFileReport_builder{Problem: problem}.Build()}.Build()
	}
	file, problem, err := readSnapshot(req.GetSnapshot().GetPath())
	if err != nil {
		return nil, err
	}
	if problem != nil {
		return refused(problem), nil
	}
	name := s.engineName(db.Info().Engine)
	if file.Engine != engine.Name(db.Info().Engine) {
		return refused(fileProblem(dbselectv1.SchemaFileProblemKind_SCHEMA_FILE_PROBLEM_KIND_OTHER_ENGINE,
			fmt.Sprintf("this snapshot is of %s, and the target is %s", s.snapshotEngine(file), name))), nil
	}
	ctx, cancel := queryContext(ctx, s.store)
	defer cancel()
	to, err := readCompared(ctx, target, req.GetTarget().GetSchema())
	if err != nil {
		return nil, err
	}
	differences, absent, uncompared := engine.CompareSnapshot(file, to, db.Comparison(), db.SnapshotWords(), engine.WordsOf(db))
	return dbselectv1.CompareSchemasResponse_builder{
		Differences: differences,
		Uncompared:  uncompared,
		File: dbselectv1.SchemaFileReport_builder{
			Snapshot: engine.SnapshotHead(file, name, db.Info().ServerVersion, db.SnapshotWords()),
			Absent:   absent,
		}.Build(),
	}.Build(), nil
}

// schemaError is a schema that could not be read, one the catalog does not list not_found.
func schemaError(db engine.DB, err error) error {
	if errors.Is(err, engine.ErrSchemaNotFound) {
		return connect.NewError(connect.CodeNotFound, err.Error())
	}
	return rpcError(db, err)
}
