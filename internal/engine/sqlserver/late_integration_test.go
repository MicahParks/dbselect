package sqlserver

import (
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/url"
	"strconv"
	"testing"
	"time"

	mssql "github.com/microsoft/go-mssqldb"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

const (
	// smallPacket is the smallest the server sends, so that an answer is in several.
	smallPacket  = 512
	duplicateKey = 2627
)

// late is the server at raw, each packet of whose answers comes a moment after the one before it, as from a server or to
// a client under load.
func late(t *testing.T, raw string) string {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	server := u.Host
	go func() {
		for {
			client, err := listener.Accept()
			if err != nil {
				return
			}
			go passLate(client, server)
		}
	}()
	settings := u.Query()
	settings.Set("encrypt", "disable")
	settings.Set("packet size", strconv.Itoa(smallPacket))
	u.Host, u.RawQuery = listener.Addr().String(), settings.Encode()
	return u.String()
}

func passLate(client net.Conn, server string) {
	defer client.Close()
	conn, err := net.Dial("tcp", server)
	if err != nil {
		return
	}
	defer conn.Close()
	go func() {
		_, _ = io.Copy(conn, client)
		_ = conn.Close()
	}()
	const headed, last = 8, 1
	for first := true; ; {
		packet := make([]byte, headed, smallPacket)
		if _, err := io.ReadFull(conn, packet); err != nil {
			return
		}
		packet = append(packet, make([]byte, int(binary.BigEndian.Uint16(packet[2:]))-headed)...)
		if _, err := io.ReadFull(conn, packet[headed:]); err != nil {
			return
		}
		if !first {
			time.Sleep(3 * time.Millisecond)
		}
		first = packet[1]&last != 0
		if _, err := client.Write(packet); err != nil {
			return
		}
	}
}

// TestLateAnswer: what the server says of an edit is read to its end, whichever packet of the answer it comes in, so a
// refusal is never zero rows and no error.
func TestLateAnswer(t *testing.T) {
	eachServer(t, func(t *testing.T, _, raw string) {
		direct := openAs(t, raw, "dbselect")
		const drop = "DROP TABLE IF EXISTS late_rows"
		enginetest.Exec(t, direct, drop, "CREATE TABLE late_rows (id INT IDENTITY PRIMARY KEY, name VARCHAR(20) UNIQUE)", "INSERT INTO late_rows (name) VALUES ('b')")
		t.Cleanup(func() { enginetest.Exec(t, direct, drop) })
		db := openAs(t, late(t, raw), "dbselect")
		insert := func(pad int, name string) engine.Statement {
			return engine.Statement{SQL: "PRINT REPLICATE('x', " + strconv.Itoa(pad) + "); INSERT INTO late_rows (name) VALUES (@p1)", Args: []*dbselectv1.Cell{cell(name)}}
		}
		edits := map[string]func(st engine.Statement) (int64, error){
			"a commit": func(st engine.Statement) (int64, error) {
				tx, err := db.db.BeginTx(t.Context(), nil)
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = tx.Rollback() }()
				n, err := changed(t.Context(), tx, st)
				if err != nil {
					return n, err
				}
				return n, tx.Commit()
			},
			"a commit that can be undone, a new row": func(st engine.Statement) (int64, error) {
				tx, err := db.EditTx(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				defer tx.Rollback()
				_, n, err := tx.InsertRow(t.Context(), "late_rows", st, nil)
				if err != nil {
					return n, err
				}
				return n, tx.Commit(t.Context())
			},
			"a sync": func(st engine.Statement) (int64, error) {
				tx, err := db.DataWriter(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				defer tx.Rollback()
				n, err := tx.ExecData(t.Context(), []engine.DataStatement{{SQL: st.SQL, Args: engine.DataArgs(st)}})
				if err != nil {
					return 0, err
				}
				return n[0], tx.Commit(t.Context())
			},
		}
		// The server's text before it moves the end of the answer across the packets.
		taken := 0
		for name, edit := range edits {
			lost, wrong := 0, 0
			for pad := 1; pad <= smallPacket/2; pad += 10 {
				n, err := edit(insert(pad, "b"))
				var refused mssql.Error
				if !errors.As(err, &refused) || refused.Number != duplicateKey {
					lost++
					t.Logf("%s, %d: %d rows, %v", name, pad, n, err)
				}
				taken++
				if n, err = edit(insert(pad, "row "+strconv.Itoa(taken))); n != 1 || err != nil {
					wrong++
					t.Logf("%s, %d: a row that is taken: %d rows, %v", name, pad, n, err)
				}
			}
			if lost > 0 || wrong > 0 {
				t.Errorf("%s: %d refusals were lost, and %d rows that the server takes", name, lost, wrong)
			}
		}

		// A trigger may answer with rows of its own, which come before the count and may look like one.
		enginetest.Exec(t, direct, "CREATE TRIGGER late_says ON late_rows AFTER INSERT, UPDATE AS SELECT 1 AS one")
		for name, edit := range edits {
			for sql, want := range map[string]int64{
				"UPDATE late_rows SET name = @p1 WHERE id = -1":                      0,
				"INSERT INTO late_rows (name) SELECT LEFT(CONCAT(NEWID(), @p1), 20)": 1,
			} {
				if n, err := edit(engine.Statement{SQL: sql, Args: []*dbselectv1.Cell{cell("z")}}); err != nil || n != want {
					t.Errorf("%s, %s: %d rows and not %d, %v", name, sql, n, want, err)
				}
			}
		}
	})
}
