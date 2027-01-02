package service

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"connectrpc.com/connect/v2"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/crash"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/license"
	"github.com/MicahParks/dbselect/internal/outfile"
	"github.com/MicahParks/dbselect/internal/snapshot"
)

// snapshotSide is a side of a compare read whole, or what keeps a file from being read.
type snapshotSide struct {
	file    *snapshot.File
	name    string
	problem *dbselectv1.SchemaFileProblem
}

// readSide reads a schema as it is, or the snapshot at a path.
func (s *Service) readSide(ctx context.Context, side *dbselectv1.SchemaSide) (snapshotSide, error) {
	switch {
	case side.HasSnapshot():
		file, problem, err := readSnapshot(side.GetSnapshot().GetPath())
		return snapshotSide{file: file, name: "the snapshot " + filepath.Base(side.GetSnapshot().GetPath()), problem: problem}, err
	case side.GetLive().GetSchema() == "":
		return snapshotSide{}, connect.NewError(connect.CodeInvalidArgument, "a compare needs a schema on each side")
	}
	conn, err := openConn(ctx, side.GetLive().GetConnectionId())
	if err != nil {
		return snapshotSide{}, err
	}
	db, err := has[engine.Snapshotter](conn.DB, "comparing a schema with a snapshot")
	if err != nil {
		return snapshotSide{}, err
	}
	file, err := engine.TakeSnapshot(ctx, db, side.GetLive().GetSchema(), time.Now(), license.Version())
	if err != nil {
		return snapshotSide{}, schemaError(conn.DB, err)
	}
	return snapshotSide{file: file, name: "the schema " + side.GetLive().GetSchema() + " of a database"}, nil
}

// readSides reads both sides of a compare at once.
func (s *Service) readSides(ctx context.Context, source, target *dbselectv1.SchemaSide) (from, to snapshotSide, err error) {
	g, gctx := crash.WithContext(ctx)
	g.Go(func() (err error) {
		from, err = s.readSide(gctx, source)
		return err
	})
	g.Go(func() (err error) {
		to, err = s.readSide(gctx, target)
		return err
	})
	return from, to, g.Wait()
}

// offline is the driver that plans a snapshot's engine without its database, and the engine's name in a sentence.
func (s *Service) offline(f *snapshot.File) (engine.OfflineDriver, dbselectv1.Engine, string, error) {
	name := s.snapshotEngine(f)
	e, ok := engine.ByName(f.Engine)
	if ok {
		if driver, opens := s.drivers.For(e); opens {
			if offline, plans := driver.(engine.OfflineDriver); plans {
				return offline, e, name, nil
			}
		}
	}
	return nil, e, name, connect.NewError(connect.CodeFailedPrecondition, "this version of dbSelect does not compare a snapshot of "+name)
}

// sourceSide is a compare's source as a side a migration can have.
func sourceSide(req *dbselectv1.CompareSchemasRequest) (*dbselectv1.SchemaSide, error) {
	switch {
	case req.HasLive():
		return dbselectv1.SchemaSide_builder{Live: req.GetLive()}.Build(), nil
	case req.HasSnapshot():
		return dbselectv1.SchemaSide_builder{Snapshot: req.GetSnapshot()}.Build(), nil
	case req.HasDbml():
		return nil, connect.NewError(connect.CodeInvalidArgument, "a DBML file is compared with a database, not with a snapshot")
	}
	return nil, connect.NewError(connect.CodeInvalidArgument, "a compare needs a schema on each side")
}

func (s *Service) otherEngine(source, target *snapshot.File) *dbselectv1.SchemaFileProblem {
	if source.Engine == target.Engine {
		return nil
	}
	return fileProblem(dbselectv1.SchemaFileProblemKind_SCHEMA_FILE_PROBLEM_KIND_OTHER_ENGINE,
		fmt.Sprintf("the source is %s, and the target is %s", s.snapshotEngine(source), s.snapshotEngine(target)))
}

// compareWithSnapshot compares a schema, as it is or in a file, with a file as the target.
func (s *Service) compareWithSnapshot(ctx context.Context, req *dbselectv1.CompareSchemasRequest) (*dbselectv1.CompareSchemasResponse, error) {
	if req.HasTarget() {
		return nil, connect.NewError(connect.CodeInvalidArgument, "a compare has one target, a schema or a file")
	}
	source, err := sourceSide(req)
	if err != nil {
		return nil, err
	}
	ctx, cancel := queryContext(ctx, s.store)
	defer cancel()
	from, to, err := s.readSides(ctx, source, dbselectv1.SchemaSide_builder{Snapshot: req.GetTargetSnapshot()}.Build())
	if err != nil {
		return nil, err
	}
	res := &dbselectv1.CompareSchemasResponse{}
	if from.problem != nil {
		res.SetFile(dbselectv1.SchemaFileReport_builder{Problem: from.problem}.Build())
	}
	if to.problem != nil {
		res.SetTargetFile(dbselectv1.SchemaFileReport_builder{Problem: to.problem}.Build())
	}
	if from.problem != nil || to.problem != nil {
		return res, nil
	}
	if problem := s.otherEngine(from.file, to.file); problem != nil {
		res.SetTargetFile(dbselectv1.SchemaFileReport_builder{Problem: problem}.Build())
		return res, nil
	}
	driver, e, name, err := s.offline(to.file)
	if err != nil {
		return nil, err
	}
	db, err := driver.Offline(ctx, e, to.file.ServerVersion, &engine.Blueprint{Now: &engine.SchemaSnapshot{}, Becomes: &engine.SchemaSnapshot{}})
	if err != nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, err.Error())
	}
	defer db.Close()
	words := db.SnapshotWords()
	compared := engine.CompareSnapshots(from.file, to.file, db.Comparison(), words, engine.WordsOf(db))
	res.SetDifferences(compared.Differences)
	res.SetUncompared(compared.Uncompared)
	if source.HasSnapshot() {
		res.SetFile(dbselectv1.SchemaFileReport_builder{
			Snapshot: engine.SnapshotHead(from.file, name, to.file.ServerVersion, words), Absent: compared.SourceAbsent,
		}.Build())
	}
	res.SetTargetFile(dbselectv1.SchemaFileReport_builder{
		Snapshot: engine.SnapshotHead(to.file, name, from.file.ServerVersion, words), Absent: compared.TargetAbsent,
	}.Build())
	return res, nil
}

func (s *Service) WriteSchemaMigration(ctx context.Context, req *dbselectv1.WriteSchemaMigrationRequest) (*dbselectv1.WriteSchemaMigrationResponse, error) {
	var upPath, downPath string
	if !req.GetValidateOnly() {
		var err error
		if upPath, err = outfile.FullPath(req.GetUpPath()); err != nil {
			return nil, exportFileError(err)
		}
		if downPath, err = outfile.FullPath(req.GetDownPath()); err != nil {
			return nil, exportFileError(err)
		}
		if upPath == downPath {
			return nil, connect.NewError(connect.CodeInvalidArgument, "the up and the down are two files")
		}
	}
	ctx, cancel := queryContext(ctx, s.store)
	defer cancel()
	from, to, err := s.readSides(ctx, req.GetSource(), req.GetTarget())
	if err != nil {
		return nil, err
	}
	for _, problem := range []*dbselectv1.SchemaFileProblem{from.problem, to.problem} {
		if problem != nil {
			return nil, connect.NewError(connect.CodeFailedPrecondition, "the snapshot was not read: "+problem.GetMessage())
		}
	}
	if problem := s.otherEngine(from.file, to.file); problem != nil {
		return nil, connect.NewError(connect.CodeFailedPrecondition, problem.GetMessage())
	}
	driver, _, name, err := s.offline(to.file)
	if err != nil {
		return nil, err
	}
	migration, err := engine.PlanMigration(ctx, driver, from.file, to.file, req.GetDifferenceIds())
	switch {
	case errors.Is(err, engine.ErrDifferenceGone):
		return nil, connect.NewError(connect.CodeAborted, "the two schemas no longer differ as they did: compare them again")
	case err != nil && ctx.Err() != nil:
		return nil, connect.NewError(connect.CodeDeadlineExceeded, "the migration took longer than the query timeout")
	case err != nil:
		return nil, connect.NewError(connect.CodeFailedPrecondition, fmt.Sprintf("the migration cannot be written: %v", err))
	}
	title := engine.MigrationTitle{
		Source: engine.MigrationSide{Snapshot: from.file, Name: from.name}, Target: engine.MigrationSide{Snapshot: to.file, Name: to.name},
		Engine: name, Version: license.Version(), Written: time.Now(),
	}
	if !req.GetValidateOnly() {
		title.UpName, title.DownName = filepath.Base(upPath), filepath.Base(downPath)
	}
	up, down := migration.Texts(title)
	if !req.GetValidateOnly() {
		if err := writeFiles([]writtenFile{{upPath, up, req.GetOverwriteUp()}, {downPath, down, req.GetOverwriteDown()}}); err != nil {
			return nil, exportFileError(err)
		}
	}
	return dbselectv1.WriteSchemaMigrationResponse_builder{
		Up: migrationFile(migration.Up, upPath, up), Down: migrationFile(migration.Down, downPath, down),
	}.Build(), nil
}

func migrationFile(f engine.MigrationFile, path, text string) *dbselectv1.MigrationFile {
	out := dbselectv1.MigrationFile_builder{Path: new(path), Sql: new(text), Statements: new(uint32(len(f.Statements)))}.Build()
	for _, g := range f.Gaps {
		out.SetGaps(append(out.GetGaps(), dbselectv1.MigrationGap_builder{Kind: g.Kind.Enum(), Text: new(g.Text)}.Build()))
	}
	return out
}

type writtenFile struct {
	path, text string
	overwrite  bool
}

// writeFiles writes every file whole, or none.
func writeFiles(files []writtenFile) error {
	finishes := make([]func(bool) error, 0, len(files))
	defer func() {
		for _, finish := range finishes {
			_ = finish(false)
		}
	}()
	for _, f := range files {
		out, finish, err := outfile.Create(f.path, f.path+".part", f.overwrite)
		if err != nil {
			return err
		}
		finishes = append(finishes, finish)
		if _, err := out.WriteString(f.text); err != nil {
			return err
		}
	}
	for i, finish := range finishes {
		if err := finish(true); err != nil {
			if i > 0 {
				return fmt.Errorf("%s was written, and not %s: %w", files[0].path, files[i].path, err)
			}
			return err
		}
	}
	return nil
}
