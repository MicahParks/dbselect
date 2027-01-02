package mysql

import (
	"context"
	"database/sql"
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// address names the server as a report's first read does.
func address(t *testing.T, d *MySQL) string {
	t.Helper()
	var s string
	if err := d.db.QueryRowContext(t.Context(), addressSQL).Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

// testReplicas follows the server's binary log as a replica does and as other programs do. It is part of
// TestIndexReport, since a replica holds back the DROPs that one wants.
func testReplicas(t *testing.T, d *MySQL, raw string) {
	replicas := func(t *testing.T) uint32 {
		t.Helper()
		f := &engine.IndexFacts{Instance: address(t, d)}
		if err := d.replicas(t.Context(), f); err != nil {
			t.Fatal(err)
		}
		n := f.Replicas
		if len(f.LogReaders) != n {
			t.Errorf("%d replicas are named %v", n, f.LogReaders)
		}
		for _, r := range f.LogReaders {
			if !strings.HasPrefix(r.Name, "root@") || strings.Contains(r.Name, ":") || !r.Replica {
				t.Errorf("a reader is named %q", r.Name)
			}
			f.NotReplicas([]string{"another@host", r.Name})
		}
		if f.Replicas != 0 {
			t.Errorf("%d replicas are left of those said to be none", f.Replicas)
		}
		return uint32(n)
	}
	if n := replicas(t); n != 0 {
		t.Fatalf("%d replicas before any is attached", n)
	}
	for name, test := range map[string]struct {
		attributes, setup string
		want              uint32
	}{
		"a replica":             {"program_name:mysqld", "", 1},
		"a replica of MariaDB":  {"", "SET @mariadb_slave_capability = 4", 1},
		"a name cut short":      {"program_name:mysqld,rest:" + strings.Repeat("x", 600), "", 1},
		"a backup":              {"program_name:mysqlbinlog", "", 0},
		"a program unnamed":     {"", "", 0},
		"a change data capture": {"program_name:capture", "SET @replica_uuid = UUID(), @slave_uuid = UUID()", 0},
	} {
		t.Run(name, func(t *testing.T) {
			follow(t, d, raw, test.attributes, test.setup)
			if n := replicas(t); n != test.want {
				t.Errorf("%d replicas, want %d", n, test.want)
			}
		})
	}
}

// TestIndexReportCountsACluster needs a server of a Galera cluster, of any size: its other nodes serve reads, and none
// reads its log.
func TestIndexReportCountsACluster(t *testing.T) {
	raw := os.Getenv("DBSELECT_TEST_GALERA_URL")
	if raw == "" {
		t.Skip("DBSELECT_TEST_GALERA_URL is not set")
	}
	d := &enginetest.OpenURL(t, Driver{}, raw).(*MariaDB).MySQL
	var name string
	var size int
	if err := d.db.QueryRowContext(t.Context(), "SHOW GLOBAL STATUS LIKE 'wsrep_cluster_size'").Scan(&name, &size); err != nil {
		t.Fatal(err)
	}
	f := &engine.IndexFacts{Instance: address(t, d)}
	if err := d.replicas(t.Context(), f); err != nil {
		t.Fatal(err)
	}
	if f.Group == "" || f.Peers != size-1 || f.Standby {
		t.Errorf("a node of %d is one of the group %q with %d others, a standby: %t", size, f.Group, f.Peers, f.Standby)
	}
}

// follow asks for the binary log from its end on a connection of its own until the test ends.
func follow(t *testing.T, d *MySQL, raw, attributes, setup string) {
	t.Helper()
	ctx := t.Context()
	var file string
	var position uint32
	logs, err := d.db.QueryContext(ctx, "SHOW BINARY LOGS")
	if err != nil {
		t.Fatal(err)
	}
	defer logs.Close()
	for logs.Next() {
		if err := logs.Scan(&file, &position, new(sql.RawBytes)); err != nil {
			t.Fatal(err)
		}
	}
	if err := logs.Err(); err != nil {
		t.Fatal(err)
	}

	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	cfg := mysql.NewConfig()
	cfg.User, cfg.Net, cfg.Addr, cfg.ConnectionAttributes = u.User.Username(), "tcp", u.Host, attributes
	cfg.Passwd, _ = u.User.Password()
	var wire net.Conn
	cfg.DialFunc = func(ctx context.Context, network, addr string) (net.Conn, error) {
		var err error
		wire, err = new(net.Dialer).DialContext(ctx, network, addr)
		return wire, err
	}
	connector, err := mysql.NewConnector(cfg)
	if err != nil {
		t.Fatal(err)
	}
	db := sql.OpenDB(connector)
	t.Cleanup(func() { _ = db.Close() })
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var id uint64
	if err := conn.QueryRowContext(ctx, "SELECT CONNECTION_ID()").Scan(&id); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"SET @source_binlog_checksum = @@global.binlog_checksum, @master_binlog_checksum = @@global.binlog_checksum", setup} {
		if s == "" {
			continue
		}
		if _, err := conn.ExecContext(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	// COM_BINLOG_DUMP: the position, no flags, a server ID, and the file.
	command := []byte{0x12}
	command = append(command, byte(position), byte(position>>8), byte(position>>16), byte(position>>24), 0, 0)
	command = append(append(command, 0xf0, 0xff, 0xff, 0x7f), file...)
	if _, err := wire.Write(append([]byte{byte(len(command)), 0, 0, 0}, command...)); err != nil {
		t.Fatal(err)
	}
	attached := func(ctx context.Context) bool {
		var n int
		err := d.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM performance_schema.threads WHERE PROCESSLIST_ID = ? AND PROCESSLIST_COMMAND = 'Binlog Dump'", id).Scan(&n)
		if err != nil {
			t.Fatal(err)
		}
		return n == 1
	}
	wait := func(ctx context.Context, want bool) {
		for until := time.Now().Add(10 * time.Second); attached(ctx) != want; time.Sleep(10 * time.Millisecond) {
			if time.Now().After(until) {
				t.Fatalf("a reader of the binary log: attached is not %t", want)
			}
		}
	}
	// The server sees that a reader has gone only once it has something to send.
	t.Cleanup(func() {
		_, _ = d.db.ExecContext(context.Background(), fmt.Sprintf("KILL %d", id))
		wait(context.Background(), false)
	})
	wait(ctx, true)
}
