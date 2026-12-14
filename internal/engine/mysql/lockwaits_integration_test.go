package mysql

import (
	"os"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// TestLockWaits builds a lock chain as root, who may read the server's lock waits. A schema change's wait is
// tied to its holders on MySQL, and on MariaDB only where its metadata_lock_info plugin is loaded.
func TestLockWaits(t *testing.T) {
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			raw := os.Getenv(server.env)
			if raw == "" {
				t.Skipf("%s is not set", server.env)
			}
			root := enginetest.OpenURL(t, Driver{}, enginetest.As(t, raw, "root", "dbselect"))
			chain := enginetest.Chain{
				DB:     root,
				Make:   []string{"CREATE TABLE dbselect.lock_chain (id INT PRIMARY KEY, n INT NOT NULL)", "INSERT INTO dbselect.lock_chain VALUES (1, 0)"},
				Drop:   []string{"DROP TABLE IF EXISTS dbselect.lock_chain"},
				Begin:  "BEGIN",
				ID:     "SELECT CONNECTION_ID()",
				Update: "UPDATE dbselect.lock_chain SET n = n + 1 WHERE id = 1",
				Every:  true,
			}
			if server.want == dbselectv1.Engine_ENGINE_MYSQL || metadataLockInfo(t, root) {
				chain.Alter = []string{"ALTER TABLE dbselect.lock_chain ADD COLUMN extra INT"}
			}
			enginetest.LockWaits(t, chain)

			t.Run("a login that may not read them lists none", func(t *testing.T) {
				listed, err := enginetest.OpenURL(t, Driver{}, raw).(engine.ActivityLister).Activity(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				for _, b := range listed.Backends {
					if len(b.GetBlockedBy()) > 0 {
						t.Errorf("thread %d waits for %v", b.GetPid(), b.GetBlockedBy())
					}
				}
			})
		})
	}
}

// metadataLockInfo reports a MariaDB server with the plugin that lists the metadata locks held.
func metadataLockInfo(t *testing.T, root engine.DB) bool {
	t.Helper()
	console, err := root.Console(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer console.Close()
	return enginetest.Value(t, console, "SELECT COUNT(*) FROM information_schema.PLUGINS WHERE PLUGIN_NAME = 'METADATA_LOCK_INFO' AND PLUGIN_STATUS = 'ACTIVE'") == "1"
}
