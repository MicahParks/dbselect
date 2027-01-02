package sqlserver

import (
	"context"
	"database/sql"
	"net/url"
	"testing"
	"time"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// plain is raw without TLS, for a test that reads what is sent.
func plain(t *testing.T, raw string) string {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	settings := u.Query()
	settings.Set("encrypt", "disable")
	u.RawQuery = settings.Encode()
	return u.String()
}

func TestCommitHeard(t *testing.T) {
	eachServer(t, func(t *testing.T, _, raw string) {
		db := openAs(t, raw, "dbselect")
		const drop = "DROP TABLE IF EXISTS commit_heard"
		enginetest.Exec(t, db, drop, "CREATE TABLE commit_heard (id INT PRIMARY KEY)")
		t.Cleanup(func() { enginetest.Exec(t, db, drop) })
		enginetest.CommitHeard(t, enginetest.Commits{Driver: Driver{}, URL: plain(t, raw), Schema: "dbo", Name: "commit_heard", ID: "id", Begin: "BEGIN TRANSACTION",
			Create: "CREATE TABLE %s (id INT PRIMARY KEY)", Sent: func(sent []byte) bool {
				// A batch is a packet of type 1, its text in UTF-16. The driver's own commit is a request of type 14, whose
				// number, 7, follows the packet's 8 bytes of header and the request's 22.
				const batch, request, number, commit = 1, 14, 30, 7
				text := []byte("C\x00O\x00M\x00M\x00I\x00T\x00")
				return len(sent) >= len(text) && sent[0] == batch && string(sent[len(sent)-len(text):]) == string(text) ||
					len(sent) > number && sent[0] == request && sent[number] == commit
			}})
	})
}

// A session that is killed as it commits is told of an error, once its commit is kept.
func TestCommitKilled(t *testing.T) {
	eachOwned(t, func(t *testing.T, _, raw string) {
		enginetest.Exec(t, openAs(t, raw, "dbselect"), "CREATE TABLE commit_killed (id INT PRIMARY KEY)")
		admin, err := sql.Open("sqlserver", enginetest.As(t, raw, "sa", "Dbselect-sa-1"))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = admin.Close() }()
		// The commit waits for the log's disk, as a customer's does.
		if _, err := admin.ExecContext(t.Context(), "ALTER DATABASE CURRENT SET DELAYED_DURABILITY = DISABLED"); err != nil {
			t.Fatal(err)
		}
		enginetest.CommitCut(t, enginetest.Commits{Driver: Driver{}, URL: plain(t, raw), Schema: "dbo", Name: "commit_killed", ID: "id"}, 30, time.Millisecond, func() {
			_, _ = admin.ExecContext(context.WithoutCancel(t.Context()), `DECLARE @kill nvarchar(max) = '';
				SELECT @kill += CONCAT('KILL ', s.session_id, ';') FROM sys.dm_exec_sessions s
				WHERE s.database_id = DB_ID() AND s.login_name = 'dbselect'
				AND EXISTS (SELECT 1 FROM sys.dm_tran_session_transactions t WHERE t.session_id = s.session_id);
				EXEC (@kill)`)
		})
	})
}
