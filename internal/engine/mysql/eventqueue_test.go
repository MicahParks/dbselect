package mysql

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"io"
	"strings"
	"testing"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// putBack is a MariaDB whose scheduler writes ENABLED over the first disables, each before the server has read the
// event again, so that it stays in the queue.
type putBack struct {
	disables, over int
	ran            int64
}

func (s *putBack) Connect(context.Context) (driver.Conn, error) { return putBackConn{s}, nil }
func (s *putBack) Driver() driver.Driver                        { return nil }

type putBackConn struct{ *putBack }

func (putBackConn) Prepare(string) (driver.Stmt, error) { return nil, driver.ErrSkip }
func (putBackConn) Begin() (driver.Tx, error)           { return nil, driver.ErrSkip }
func (putBackConn) Close() error                        { return nil }

func (c putBackConn) ExecContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Result, error) {
	if strings.HasSuffix(query, " DISABLE") {
		c.disables++
	}
	return driver.RowsAffected(0), nil
}

func (c putBackConn) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	now := time.Now().UTC().Format(clockLayout)
	switch {
	case query == heldEventSQL:
		status := "ENABLED"
		if c.disables > c.over {
			status = "DISABLED"
		}
		return &someRows{{"root@%", status, "utf8mb4", "utf8mb4_bin", nil, "1", "SECOND", "2026-01-01T00:00:00", nil, now, now, now, now, now, now, now, now}}, nil
	case strings.Contains(query, "@@SESSION.character_set_client"):
		return &someRows{{"utf8mb4", "utf8mb4_bin"}}, nil
	case strings.Contains(query, "Executed_events"):
		c.ran++
		return &someRows{{"Executed_events", c.ran}}, nil
	case query == schedulerSQL:
		return &someRows{{"ON", int64(1)}}, nil
	}
	return &someRows{}, nil
}

type someRows [][]driver.Value

func (r *someRows) Columns() []string {
	if len(*r) == 0 {
		return nil
	}
	return make([]string, len((*r)[0]))
}
func (r *someRows) Close() error { return nil }
func (r *someRows) Next(row []driver.Value) error {
	if len(*r) == 0 {
		return io.EOF
	}
	copy(row, (*r)[0])
	*r = (*r)[1:]
	return nil
}

func TestEventPutBackInTheQueue(t *testing.T) {
	tests := map[string]struct {
		over, sent int
		refused    bool
	}{
		"never":   {over: 0, sent: 1},
		"once":    {over: 1, sent: 2},
		"twice":   {over: 2, sent: 3},
		"forever": {over: eventDisables, sent: eventDisables, refused: true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			server := &putBack{over: tt.over}
			pool := sql.OpenDB(server)
			defer func() { _ = pool.Close() }()
			db := &DB{db: pool, info: engine.Info{Engine: dbselectv1.Engine_ENGINE_MARIADB}}
			said, err := db.SetJobEnabled(t.Context(), dbselectv1.ServerJobKey_builder{Schema: new("s"), Name: new("e")}.Build(), false)
			if (err != nil) != tt.refused || said != "" || server.disables != tt.sent {
				t.Errorf("sent %d disables and said %q, %v", server.disables, said, err)
			}
		})
	}
}
