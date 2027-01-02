package mysql

import (
	"bufio"
	"io"
	"net"
	neturl "net/url"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// auroraSQLs are the tables that stand in for what Amazon Aurora adds to MySQL's own, which no login can, and a reader's
// counters of its indexes.
var auroraSQLs = []string{
	"CREATE DATABASE aurora",
	"CREATE TABLE aurora.replica_host_status (SERVER_ID VARCHAR(100), SESSION_ID VARCHAR(100), LAST_UPDATE_TIMESTAMP DATETIME(6), CPU DOUBLE)",
	"CREATE TABLE aurora.orders (id INT PRIMARY KEY, a INT, b INT, c INT, KEY unused_a (a), KEY reader_b (b), KEY first_c (c), KEY second_c (c))",
	"CREATE TABLE aurora.reader_use AS SELECT OBJECT_SCHEMA, OBJECT_NAME, INDEX_NAME, IF(INDEX_NAME = 'reader_b', 7, 0) COUNT_STAR, 7 COUNT_READ, 0 COUNT_WRITE, 0 COUNT_DELETE" +
		" FROM performance_schema.table_io_waits_summary_by_index_usage WHERE OBJECT_SCHEMA = 'aurora' AND OBJECT_NAME = 'orders'",
}

// auroraInstance is the server at raw by a proxy that gives each statement the names of an Aurora instance's own: names
// in turn, one a connection.
func auroraInstance(t *testing.T, raw string, names ...string) string {
	t.Helper()
	u, err := neturl.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	server := u.Host
	var turn atomic.Int64
	go func() {
		for {
			client, err := listener.Accept()
			if err != nil {
				return
			}
			name := names[int(turn.Add(1)-1)%len(names)]
			use := "performance_schema.table_io_waits_summary_by_index_usage"
			if name == "orders-2" {
				use = "aurora.reader_use"
			}
			go rewrite(client, server, strings.NewReplacer(
				"information_schema.replica_host_status", "aurora.replica_host_status",
				"information_schema.aurora_global_db_instance_status", "aurora.aurora_global_db_instance_status",
				"TABLE_SCHEMA IN ('information_schema', 'INFORMATION_SCHEMA')", "TABLE_SCHEMA = 'aurora'",
				"VARIABLE_NAME = 'aurora_version'", "VARIABLE_NAME = 'version'",
				"@@aurora_server_id", "'"+name+"'",
				"@@hostname", "'"+name+"'",
				"performance_schema.table_io_waits_summary_by_index_usage", use,
			))
		}
	}()
	u.Host = listener.Addr().String()
	return u.String() + "?tls=disabled"
}

// rewrite passes a client's packets on to the server, the text of each statement changed.
func rewrite(client net.Conn, address string, words *strings.Replacer) {
	defer client.Close()
	server, err := net.Dial("tcp", address)
	if err != nil {
		return
	}
	defer server.Close()
	go func() {
		_, _ = io.Copy(client, server)
		_ = client.Close()
	}()
	in := bufio.NewReader(client)
	head := make([]byte, 4)
	for {
		if _, err := io.ReadFull(in, head); err != nil {
			return
		}
		body := make([]byte, int(head[0])|int(head[1])<<8|int(head[2])<<16)
		if _, err := io.ReadFull(in, body); err != nil {
			return
		}
		// The first packet of a command is numbered zero, and one that prepares a statement or runs it begins so.
		if head[3] == 0 && len(body) > 0 && (body[0] == 0x03 || body[0] == 0x16) {
			body = append(body[:1:1], words.Replace(string(body[1:]))...)
			head[0], head[1], head[2] = byte(len(body)), byte(len(body)>>8), byte(len(body)>>16)
		}
		if _, err := server.Write(append(slices.Clone(head), body...)); err != nil {
			return
		}
	}
}

// TestAuroraReaders reads the report of a stand-in for an Aurora cluster: an index that only a reader uses has no DROP.
func TestAuroraReaders(t *testing.T) {
	for _, env := range []string{"DBSELECT_TEST_MYSQL_URL", "DBSELECT_TEST_MYSQL80_URL"} {
		t.Run(env, func(t *testing.T) {
			raw := os.Getenv(env)
			if raw == "" {
				t.Skipf("%s is not set", env)
			}
			raw = enginetest.As(t, raw, "root", "dbselect")
			admin := enginetest.OpenURL(t, Driver{}, raw)
			set := func(statements ...string) { t.Helper(); enginetest.ExecCommitted(t, admin, statements...) }
			enginetest.Try(t, admin, "DROP DATABASE IF EXISTS aurora")
			t.Cleanup(func() { enginetest.Try(t, admin, "DROP DATABASE IF EXISTS aurora") })
			set(auroraSQLs...)
			set("INSERT INTO aurora.orders VALUES (1, 1, 1, 1)", "SELECT COUNT(id) FROM aurora.orders FORCE INDEX (PRIMARY) WHERE id > 0")
			instance := func(names ...string) *MySQL {
				return enginetest.OpenURL(t, Driver{}, auroraInstance(t, raw, names...)).(*MySQL)
			}
			writer, reader := instance("orders-1"), instance("orders-2")
			schemas := []string{"aurora"}
			report := func(t *testing.T, beside ...*MySQL) (found []string, said string) {
				t.Helper()
				facts := enginetest.Facts(t, writer, schemas)
				if !facts.UseRead {
					t.Fatalf("the counters were not read: %v", facts.Gaps)
				}
				for _, db := range beside {
					if err := facts.AddServer("reader", enginetest.Facts(t, db, schemas)); err != nil {
						t.Fatal(err)
					}
				}
				r := enginetest.Judged(t, writer, schemas, facts)
				for _, gap := range r.GetGaps() {
					said += gap.GetMessage() + "\n"
				}
				for _, f := range r.GetFindings() {
					if f.GetIndex() == "unused_a" && !slices.ContainsFunc(f.GetCautions(), func(s string) bool { return strings.Contains(s, "last cleared") }) {
						t.Errorf("an unused index has the cautions %q", f.GetCautions())
					}
				}
				return enginetest.Told(r, "orders"), said + r.GetIndexUse().GetHeld() + "\n" + strings.Join(r.GetNotes(), "\n")
			}
			want := func(t *testing.T, found []string, said string, findings []string, words ...string) {
				t.Helper()
				if !slices.Equal(found, findings) {
					t.Errorf("found %q, want %q", found, findings)
				}
				for _, w := range words {
					if !strings.Contains(said, w) {
						t.Errorf("says %q, want %q", said, w)
					}
				}
			}
			held := []string{"duplicate second_c for first_c", "unused first_c", "unused reader_b", "unused unused_a"}

			found, said := report(t)
			want(t, found, said, held, "could not be listed", "does not have this one")
			set("INSERT INTO aurora.replica_host_status VALUES ('orders-1', 'MASTER_SESSION_ID', NULL, 1), ('orders-gone', 'uuid-gone', UTC_TIMESTAMP() - INTERVAL 2 DAY, 1)")
			found, said = report(t)
			want(t, found, said, []string{"+duplicate second_c for first_c", "+unused reader_b", "+unused unused_a", "unused first_c"})
			if strings.TrimSpace(said) != "" {
				t.Errorf("with no reader it says %q", said)
			}
			// Its time may be another zone's.
			set("INSERT INTO aurora.replica_host_status VALUES ('orders-2', 'uuid-2', UTC_TIMESTAMP() - INTERVAL 12 HOUR, 1)")
			found, said = report(t)
			want(t, found, said, held, "1 replica attached", "orders-2. Save a connection to each by its own endpoint")
			found, said = report(t, reader)
			counted := []string{"+duplicate second_c for first_c", "+unused unused_a", "unused first_c"}
			want(t, found, said, counted)

			if !enginetest.Facts(t, reader, schemas).Standby {
				t.Error("a reader is taken for the writer")
			}
			if err := enginetest.Facts(t, writer, schemas).AddServer("writer", enginetest.Facts(t, instance("orders-1"), schemas)); err != engine.ErrCounted {
				t.Errorf("a second connection to the writer: %v", err)
			}

			set("CREATE TABLE aurora.aurora_global_db_instance_status (SERVER_ID VARCHAR(100), SESSION_ID VARCHAR(100), AWS_REGION VARCHAR(100))")
			found, said = report(t, reader)
			want(t, found, said, counted)
			set("INSERT INTO aurora.aurora_global_db_instance_status VALUES ('orders-1', 'MASTER_SESSION_ID', 'eu-west-1'), ('orders-2', 'uuid-2', 'eu-west-1'), ('orders-2', 'uuid-far', 'us-east-1')")
			found, said = report(t, reader)
			want(t, found, said, []string{"duplicate second_c for first_c", "unused first_c", "unused unused_a"}, "1 of the 2", "orders-2 in us-east-1")

			t.Run("no list", func(t *testing.T) {
				set("RENAME TABLE aurora.replica_host_status TO aurora.gone")
				defer set("RENAME TABLE aurora.gone TO aurora.replica_host_status")
				found, said := report(t)
				want(t, found, said, held, "could not be listed", "doesn't exist")
			})
			t.Run("an address of two instances", func(t *testing.T) {
				db := instance("orders-2", "orders-3")
				facts := enginetest.Facts(t, db, schemas)
				if !slices.ContainsFunc(facts.Gaps, func(g *dbselectv1.ReportGap) bool { return strings.Contains(g.GetMessage(), "more than one server") }) {
					t.Errorf("the counters of two instances passed for one's, with the gaps %v", facts.Gaps)
				}
				if found := enginetest.Told(enginetest.Judged(t, db, schemas, facts), "orders"); slices.ContainsFunc(found, func(s string) bool { return strings.HasPrefix(s, "+unused") }) {
					t.Errorf("found %q", found)
				}
			})
		})
	}
}

// TestReplicasUnlisted reads the report as a login that may read the counters, and not which replicas there are.
func TestReplicasUnlisted(t *testing.T) {
	for _, env := range []string{"DBSELECT_TEST_MYSQL_URL", "DBSELECT_TEST_MYSQL80_URL"} {
		t.Run(env, func(t *testing.T) {
			raw := os.Getenv(env)
			if raw == "" {
				t.Skipf("%s is not set", env)
			}
			admin := enginetest.OpenURL(t, Driver{}, enginetest.As(t, raw, "root", "dbselect"))
			drop := []string{"DROP USER IF EXISTS unlisted", "DROP DATABASE IF EXISTS unlisted"}
			enginetest.Try(t, admin, drop...)
			t.Cleanup(func() { enginetest.Try(t, admin, drop...) })
			enginetest.ExecCommitted(t, admin, "CREATE DATABASE unlisted", "CREATE TABLE unlisted.t (id INT PRIMARY KEY, a INT, KEY unused_a (a), KEY twin_a (a))",
				"INSERT INTO unlisted.t VALUES (1, 1)", "SELECT COUNT(id) FROM unlisted.t FORCE INDEX (PRIMARY) WHERE id > 0",
				"CREATE USER unlisted IDENTIFIED BY 'plain'", "GRANT ALL ON unlisted.* TO unlisted")
			for _, table := range []string{"setup_instruments", "setup_consumers", "setup_objects", "table_io_waits_summary_by_index_usage"} {
				enginetest.ExecCommitted(t, admin, "GRANT SELECT ON performance_schema."+table+" TO unlisted")
			}
			u, err := neturl.Parse(enginetest.As(t, raw, "unlisted", "plain"))
			if err != nil {
				t.Fatal(err)
			}
			u.Path = "/unlisted"
			db := enginetest.OpenURL(t, Driver{}, u.String())
			facts := enginetest.Facts(t, db, []string{"unlisted"})
			if !facts.UseRead || len(facts.Gaps) != 1 || !strings.Contains(facts.Gaps[0].GetRemedy(), "GRANT SELECT ON performance_schema.*") {
				t.Errorf("read %t, with the gaps %v", facts.UseRead, facts.Gaps)
			}
			if found := enginetest.Told(enginetest.Judged(t, db, []string{"unlisted"}, facts), "t"); !slices.Equal(found, []string{"duplicate unused_a for twin_a", "unused twin_a"}) {
				t.Errorf("found %q", found)
			}
		})
	}
}
