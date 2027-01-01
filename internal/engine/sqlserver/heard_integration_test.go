package sqlserver

import (
	"os"
	"runtime"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// TestRefusedEdit holds that an edit the server refuses says why, however far behind the driver's reader is. On one
// processor the reader stops at every few tokens of the answer, and the statements before the edit move where.
func TestRefusedEdit(t *testing.T) {
	url := os.Getenv(servers["2025"])
	if url == "" {
		t.Skipf("%s is not set", servers["2025"])
	}
	db := openAs(t, owned(t, url), "dbselect")
	enginetest.Exec(t, db, "CREATE TABLE heard (name NVARCHAR(20) NOT NULL UNIQUE)", "INSERT INTO heard VALUES (N'b')",
		"CREATE TABLE loud (name NVARCHAR(20) NOT NULL)", "CREATE TRIGGER loudly ON loud AFTER INSERT AS SELECT name, 7 AS n FROM inserted; RAISERROR(N'not today', 16, 1)")
	conn, err := db.db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(1))
	for before := range 12 {
		lead := "DECLARE @x INT; " + strings.Repeat("SELECT @x = 1; ", before)
		for table, want := range map[string]string{"heard": "duplicate key", "loud": "not today"} {
			st := engine.Statement{SQL: lead + "INSERT INTO " + table + " (name) VALUES (@p1)", Args: []*dbselectv1.Cell{dbselectv1.Cell_builder{Text: proto.String("b")}.Build()}}
			for range 5 {
				tx, err := conn.BeginTx(t.Context(), nil)
				if err != nil {
					t.Fatal(err)
				}
				if n, err := changed(t.Context(), tx, st); err == nil || !strings.Contains(err.Error(), want) {
					t.Errorf("%s after %d statements: %d rows, %v", table, before, n, err)
				}
				if err := tx.Rollback(); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
}
