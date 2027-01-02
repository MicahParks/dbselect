package server

import (
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/config"
)

// A dump of a saved connection reaches its tool until the connection is saved with another database, and again once it
// is opened anew.
func TestDumpOfAnEditedConnection(t *testing.T) {
	cfg := sqliteConfig(newFile(t))
	cfg.ToolPaths = map[string]string{"sqlite3": filepath.Join(t.TempDir(), "sqlite3")}
	s := start(t, cfg)
	b := s.browser(t)
	dump := func(id string) string {
		t.Helper()
		stream, err := b.db.DumpDatabase(t.Context(), dbselectv1.DumpDatabaseRequest_builder{
			ConnectionId: &id, RunId: proto.String("run"), Path: proto.String(filepath.Join(t.TempDir(), "notes.sql")),
		}.Build())
		if err == nil {
			err = drain(stream, func(*dbselectv1.DumpDatabaseResponse) {})
		}
		if err == nil {
			t.Fatal("a tool that is not there ran")
		}
		return err.Error()
	}
	const changed = "connect again"
	id := b.connect(t, saved("notes")).GetId()
	if said := dump(id); strings.Contains(said, changed) || !strings.Contains(said, "sqlite3") {
		t.Errorf("an open connection's dump: %s", said)
	}
	if _, err := s.store.Update(func(c *config.Config) error {
		c.Connections[0].File = newFile(t)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if said := dump(id); !strings.Contains(said, changed) {
		t.Errorf("a dump of a connection edited since: %s", said)
	}
	if said := dump(b.connect(t, saved("notes")).GetId()); strings.Contains(said, changed) {
		t.Errorf("a dump of one opened anew: %s", said)
	}
}
