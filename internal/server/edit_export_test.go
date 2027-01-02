package server

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

func TestExportForEditing(t *testing.T) {
	folder := t.TempDir()
	browser := start(t, sqliteConfig(newFile(t))).browser(t)
	database := newFile(t)
	id := browser.connect(t, byFile(database)).GetId()
	if _, err := browser.execute(t.Context(), query(id, comparedSQL+"INSERT INTO people VALUES (1, 'Ann'), (2, NULL); INSERT INTO loose VALUES ('a', 1)")); err != nil {
		t.Fatal(err)
	}
	export := func(table, path string, overwrite bool) (*dbselectv1.EditableExport, error) {
		stream, err := browser.db.ExportForEditing(t.Context(), dbselectv1.ExportForEditingRequest_builder{
			ConnectionId: &id, Schema: proto.String("main"), Table: &table, Path: &path, Overwrite: &overwrite,
		}.Build())
		if err != nil {
			return nil, err
		}
		var done *dbselectv1.EditableExport
		err = drain(stream, func(event *dbselectv1.ExportForEditingResponse) {
			if event.HasDone() {
				done = event.GetDone()
			}
		})
		return done, err
	}

	to := filepath.Join(folder, "people.xlsx")
	done, err := export("people", to, false)
	if err != nil || done.GetRows() != 2 || done.GetPath() != to || done.GetBytes() == 0 {
		t.Fatalf("an export: %v, %v", done, err)
	}
	edited := []byte("a colleague's edits")
	if err := os.WriteFile(to, edited, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = export("people", to, false)
	wantCode(t, err, connect.CodeAlreadyExists)
	_, err = export("loose", to, true)
	wantCode(t, err, connect.CodeFailedPrecondition)
	_, err = export("people", database, true)
	wantCode(t, err, connect.CodeInvalidArgument)
	if text, err := os.ReadFile(to); err != nil || string(text) != string(edited) {
		t.Errorf("a refused export left %q, %v", text, err)
	}
	if _, err := os.Stat(to + ".part"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a refused export left its part: %v", err)
	}
}
