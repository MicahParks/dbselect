package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// document runs an export of a schema document to its end, telling each of its events.
func (b *browser) document(ctx context.Context, req *dbselectv1.ExportSchemaDocumentRequest, told func(*dbselectv1.ExportSchemaDocumentResponse)) (*dbselectv1.SchemaDocumentDone, error) {
	stream, err := b.db.ExportSchemaDocument(ctx, req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = stream.Close() }()
	var done *dbselectv1.SchemaDocumentDone
	for {
		event, err := stream.Receive()
		if errors.Is(err, io.EOF) {
			return done, nil
		}
		if err != nil {
			return done, err
		}
		if told != nil {
			told(event)
		}
		if event.HasDone() {
			done = event.GetDone()
		}
	}
}

func TestExportSchemaDocument(t *testing.T) {
	b, id := sqliteBrowser(t)
	request := func(path, schema string, format dbselectv1.SchemaDocumentFormat) *dbselectv1.ExportSchemaDocumentRequest {
		return dbselectv1.ExportSchemaDocumentRequest_builder{
			ConnectionId: proto.String(id),
			Schemas:      []*dbselectv1.SchemaDocumentPart{dbselectv1.SchemaDocumentPart_builder{Schema: proto.String(schema)}.Build()},
			Format:       format.Enum(),
			Path:         proto.String(path),
		}.Build()
	}
	gone := func(t *testing.T, path string) {
		t.Helper()
		for _, file := range []string{path, path + ".part"} {
			if _, err := os.Stat(file); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("%s is left behind: %v", file, err)
			}
		}
	}
	const page, markdown = dbselectv1.SchemaDocumentFormat_SCHEMA_DOCUMENT_FORMAT_HTML, dbselectv1.SchemaDocumentFormat_SCHEMA_DOCUMENT_FORMAT_MARKDOWN

	for name, tt := range map[string]struct {
		format dbselectv1.SchemaDocumentFormat
		start  string
	}{
		"a page":   {page, "<!doctype html>"},
		"Markdown": {markdown, "# main: database documentation\n"},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "schema")
			done, err := b.document(t.Context(), request(path, "main", tt.format), nil)
			if err != nil {
				t.Fatal(err)
			}
			file, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.HasPrefix(string(file), tt.start) || done.GetPath() != path || done.GetBytes() != uint64(len(file)) || done.GetTables() == 0 {
				t.Errorf("%v, and a file of %d bytes that starts %.40q", done, len(file), file)
			}
			// A second export never replaces the file unless the save dialog asked.
			_, err = b.document(t.Context(), request(path, "main", tt.format), nil)
			wantCode(t, err, connect.CodeAlreadyExists)
			again := request(path, "main", tt.format)
			again.SetOverwrite(true)
			if _, err := b.document(t.Context(), again, nil); err != nil {
				t.Fatal(err)
			}
			if second, err := os.ReadFile(path); err != nil || string(second) != string(file) {
				t.Errorf("a second export is not the same bytes: %v", err)
			}
		})
	}

	refused := map[string]struct {
		request func(path string) *dbselectv1.ExportSchemaDocumentRequest
		want    connect.Code
	}{
		"an unknown schema": {func(path string) *dbselectv1.ExportSchemaDocumentRequest { return request(path, "nowhere", page) }, connect.CodeNotFound},
		"no format": {func(path string) *dbselectv1.ExportSchemaDocumentRequest {
			return request(path, "main", dbselectv1.SchemaDocumentFormat_SCHEMA_DOCUMENT_FORMAT_UNSPECIFIED)
		}, connect.CodeInvalidArgument},
		"no schema": {func(path string) *dbselectv1.ExportSchemaDocumentRequest {
			r := request(path, "main", page)
			r.SetSchemas(nil)
			return r
		}, connect.CodeInvalidArgument},
	}
	for name, tt := range refused {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "schema.html")
			_, err := b.document(t.Context(), tt.request(path), nil)
			wantCode(t, err, tt.want)
			gone(t, path)
		})
	}

	t.Run("a stream closed leaves no file", func(t *testing.T) {
		var tables strings.Builder
		for i := range 400 {
			fmt.Fprintf(&tables, "CREATE TABLE IF NOT EXISTS many_%d (id INTEGER PRIMARY KEY);", i)
		}
		if _, err := b.execute(t.Context(), query(id, tables.String())); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), "schema.html")
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done, err := b.document(ctx, request(path, "main", page), func(event *dbselectv1.ExportSchemaDocumentResponse) {
			if event.GetProgress().GetTotal() == 0 {
				t.Errorf("the first event is %v", event)
			}
			cancel()
		})
		if err == nil || done != nil {
			t.Fatalf("done = %v, err = %v", done, err)
		}
		waitFor(t, func() bool {
			_, err := os.Stat(path + ".part")
			return errors.Is(err, os.ErrNotExist)
		})
		gone(t, path)
	})
}
