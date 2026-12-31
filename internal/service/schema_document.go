package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/gen/dbselect/v1/dbselectv1connect"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/outfile"
	"github.com/MicahParks/dbselect/internal/schemadoc"
)

// ExportSchemaDocument reads the schemas whole, then writes their document. It runs past the query timeout, until it
// ends or the client closes the stream.
func (s *Service) ExportSchemaDocument(ctx context.Context, req *dbselectv1.ExportSchemaDocumentRequest, stream dbselectv1connect.DbSelectServiceExportSchemaDocumentServerStream) error {
	conn, err := openConn(ctx, req.GetConnectionId())
	if err != nil {
		return err
	}
	db, err := has[schemadoc.Database](conn.DB, "documenting a schema")
	if err != nil {
		return err
	}
	var write func(*schemadoc.Document, io.Writer) error
	switch req.GetFormat() {
	case dbselectv1.SchemaDocumentFormat_SCHEMA_DOCUMENT_FORMAT_HTML:
		write = (*schemadoc.Document).HTML
	case dbselectv1.SchemaDocumentFormat_SCHEMA_DOCUMENT_FORMAT_MARKDOWN:
		write = (*schemadoc.Document).Markdown
	default:
		return connect.NewError(connect.CodeInvalidArgument, "a document is written as HTML or Markdown")
	}
	path, err := outfile.FullPath(req.GetPath())
	if err != nil {
		return exportFileError(err)
	}
	file, finish, err := outfile.Create(path, path+".part", req.GetOverwrite())
	if err != nil {
		return exportFileError(err)
	}
	defer func() { _ = finish(false) }()

	start := time.Now()
	var sent time.Time
	progress := func(read, total int) error {
		if time.Since(sent) < exportProgress {
			return nil
		}
		sent = time.Now()
		return stream.Send(dbselectv1.ExportSchemaDocumentResponse_builder{
			Progress: dbselectv1.SchemaDocumentProgress_builder{Read: proto.Uint32(uint32(read)), Total: proto.Uint32(uint32(total))}.Build(),
		}.Build())
	}
	doc, err := schemadoc.Read(ctx, db, s.engineName(db.Info().Engine), req.GetSchemas(), progress)
	switch {
	case errors.Is(err, schemadoc.ErrPart):
		return connect.NewError(connect.CodeInvalidArgument, err.Error())
	case errors.Is(err, engine.ErrSchemaNotFound):
		return connect.NewError(connect.CodeNotFound, err.Error())
	case err != nil:
		return rpcError(db, err)
	}
	out := &countingWriter{w: file}
	err = write(doc, out)
	if err == nil {
		err = ctx.Err()
	}
	if err == nil {
		err = finish(true)
	}
	if err != nil {
		if ctx.Err() != nil {
			return rpcError(db, ctx.Err())
		}
		return connect.NewError(connect.CodeFailedPrecondition, fmt.Sprintf("the file %s was not written: %v", path, err))
	}
	tables, views := 0, 0
	for _, schema := range doc.Schemas {
		tables += len(schema.Tables)
		views += len(schema.Views)
	}
	return stream.Send(dbselectv1.ExportSchemaDocumentResponse_builder{
		Done: dbselectv1.SchemaDocumentDone_builder{
			Path:           proto.String(path),
			Bytes:          proto.Uint64(out.n),
			Tables:         proto.Uint32(uint32(tables)),
			Views:          proto.Uint32(uint32(views)),
			Refused:        proto.Uint32(uint32(doc.Refused)),
			DurationMillis: proto.Uint64(uint64(time.Since(start).Milliseconds())),
		}.Build(),
	}.Build())
}
