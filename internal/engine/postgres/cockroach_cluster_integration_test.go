package postgres

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

const cockroachClusterEnv = "DBSELECT_TEST_COCKROACHDB_CLUSTER_URL"

// cockroachHosts is a URL's list of hosts between what comes before it and what comes after.
var cockroachHosts = regexp.MustCompile(`^([a-z]+://(?:[^@/]*@)?)([^/?]*)(.*)$`)

// cancelRequestCode opens a PostgreSQL cancel request, where a startup message has its protocol's version.
const cancelRequestCode = 80877102

// cockroachBalancer is a load balancer in front of a cluster that sends each session to the node at session and
// each cancel request to the node at cancel, as one that picks a node a connection may: a cancel reaches its
// statement only through another node. It counts the cancel requests it sent.
func cockroachBalancer(t *testing.T, session, cancel string) (string, *atomic.Int32) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	var cancels atomic.Int32
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				head := make([]byte, 8)
				if _, err := io.ReadFull(c, head); err != nil {
					return
				}
				to := session
				if binary.BigEndian.Uint32(head[4:]) == cancelRequestCode {
					to = cancel
					cancels.Add(1)
				}
				up, err := net.Dial("tcp", to)
				if err != nil {
					return
				}
				defer up.Close()
				if _, err := up.Write(head); err != nil {
					return
				}
				go func() {
					_, _ = io.Copy(up, c)
					_ = up.Close()
				}()
				_, _ = io.Copy(c, up)
			}()
		}
	}()
	return l.Addr().String(), &cancels
}

// TestCockroachCluster runs on a cluster of three nodes what a single node cannot show: its URL names every node,
// one host each.
func TestCockroachCluster(t *testing.T) {
	t.Parallel()
	raw := os.Getenv(cockroachClusterEnv)
	if raw == "" {
		t.Skipf("%s is not set", cockroachClusterEnv)
	}
	m := cockroachHosts.FindStringSubmatch(raw)
	if m == nil {
		t.Fatalf("%s names no hosts", cockroachClusterEnv)
	}
	before, after := m[1], m[3]
	hosts := strings.Split(m[2], ",")
	if len(hosts) < 3 {
		t.Fatalf("%s names %d nodes, not three", cockroachClusterEnv, len(hosts))
	}
	nodes := make([]*DB, len(hosts))
	ids := make([]string, len(hosts))
	for i, host := range hosts {
		if i == 0 {
			nodes[i] = cockroachDB(t, before+host+after)
		} else {
			nodes[i] = cockroachOpen(t, before+host+after)
		}
		ids[i] = cockroachNode(t, nodes[i])
	}
	if distinct := slices.Compact(slices.Sorted(slices.Values(ids))); len(distinct) != len(ids) {
		t.Fatalf("the hosts are nodes %v", ids)
	}
	ctx := t.Context()

	t.Run("a URL of every node opens the first", func(t *testing.T) {
		for _, u := range []string{raw, "cockroachdb://" + strings.TrimPrefix(raw, "postgresql://")} {
			db, err := Driver{}.Open(ctx, engine.Params{URL: u})
			if err != nil {
				t.Fatal(err)
			}
			opened, ok := db.(*Cockroach)
			if !ok {
				t.Fatalf("%s opened %T", u, db)
			}
			if node := cockroachNode(t, opened.DB); node != ids[0] {
				t.Errorf("%s opened on node %s, not %s", u, node, ids[0])
			}
			db.Close()
		}
	})

	t.Run("activity, a cancel, and an end from another node", func(t *testing.T) {
		cockroachCancels(t, nodes[0], nodes[1])
	})

	t.Run("lock waits between two nodes, from each", func(t *testing.T) {
		for i, id := range ids {
			t.Run("node "+id, func(t *testing.T) {
				enginetest.LockWaits(t, cockroachChain(nodes[i], nodes[(i+1)%len(nodes)]))
			})
		}
	})

	t.Run("a schema change held open keeps the lock waits, not the sessions", func(t *testing.T) {
		tx, err := nodes[0].pool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
		for _, statement := range []string{"SET LOCAL autocommit_before_ddl = off", "CREATE TABLE crtest.held_open (id INT8 PRIMARY KEY)"} {
			if _, err := tx.Exec(ctx, statement); err != nil {
				t.Fatalf("%s: %v", statement, err)
			}
		}
		// The lock waits are read only once a statement has run a while.
		slept := make(chan struct{})
		go func() {
			defer close(slept)
			_, _ = nodes[2].pool.Exec(ctx, "SELECT pg_sleep(5)")
		}()
		defer func() { <-slept }()
		time.Sleep(cockroachWaitsAfter + 500*time.Millisecond)
		start := time.Now()
		activity, err := nodes[1].Activity(ctx)
		if err != nil || len(activity.Backends) < 2 {
			t.Fatalf("%d sessions, %v", len(activity.Backends), err)
		}
		if took := time.Since(start); took < cockroachWaitsLimit || took > 2*cockroachWaitsLimit {
			t.Errorf("took %s, not the limit %s", took, cockroachWaitsLimit)
		}
	})

	t.Run("a console's cancel reaches its node", func(t *testing.T) {
		balancer, cancels := cockroachBalancer(t, hosts[1], hosts[2])
		closed, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		down := closed.Addr().String()
		_ = closed.Close()
		tests := map[string]struct {
			hosts   string
			node    string
			cancels *atomic.Int32
		}{
			"through a balancer that sends it to another node": {hosts: balancer, node: ids[1], cancels: cancels},
			"by a URL whose first host is down":                {hosts: down + "," + hosts[2], node: ids[2]},
		}
		for name, tt := range tests {
			t.Run(name, func(t *testing.T) {
				db := cockroachOpen(t, before+tt.hosts+after)
				if node := cockroachNode(t, db); node != tt.node {
					t.Fatalf("the sessions are on node %s, not %s", node, tt.node)
				}
				enginetest.Console(t, enginetest.Consoles{
					DB:        db.wrap(),
					Schema:    "crtest",
					Name:      "nokey",
					Table:     "crtest.nokey",
					Sleep:     "SELECT pg_sleep(30)",
					Cancelled: dbselectv1.TransactionState_TRANSACTION_STATE_FAILED,
					ReadsWait: true,
					Many:      manyRows,
					Returning: "INSERT INTO crtest.nokey (v) SELECT 'console' FROM generate_series(1, 10) RETURNING v",
				})
				if tt.cancels != nil && tt.cancels.Load() == 0 {
					t.Error("no cancel request went through the balancer")
				}
			})
		}
	})

	t.Run("a read of a range another node leads", func(t *testing.T) {
		var ranges int
		if err := nodes[0].pool.QueryRow(ctx, "SELECT count(*) FROM [SHOW RANGES FROM TABLE crtest.people]").Scan(&ranges); err != nil || ranges != 1 {
			t.Fatalf("people is in %d ranges, %v", ranges, err)
		}
		leaseholder := func() string {
			t.Helper()
			var holder string
			if err := nodes[0].pool.QueryRow(ctx, "SELECT lease_holder::STRING FROM [SHOW RANGE FROM TABLE crtest.people FOR ROW (1)]").Scan(&holder); err != nil {
				t.Fatal(err)
			}
			return holder
		}
		for attempt := 1; ; attempt++ {
			holder := leaseholder()
			i := slices.IndexFunc(ids, func(id string) bool { return id != holder })
			reader := nodes[i]
			rows, _, err := reader.Rows(ctx, engine.RowsParams{Schema: "crtest", Name: "people", Limit: 100})
			if err != nil || len(rows.GetRows()) != 50 {
				t.Fatalf("a browse on node %s: %d rows, %v", ids[i], len(rows.GetRows()), err)
			}
			if n, err := reader.Count(ctx, "crtest", "people", nil, "mood = 'happy'"); err != nil || n != 25 {
				t.Fatalf("a count on node %s: %d, %v", ids[i], n, err)
			}
			got := collect(t, reader, ctx, engine.ExecParams{SQL: "SELECT sum(id) FROM crtest.people", MaxRows: 1})
			if sum := got[2].GetRows().GetRows()[0].GetCells()[0].GetText(); sum != "1275" {
				t.Fatalf("a query on node %s: %s", ids[i], sum)
			}
			if leaseholder() == holder {
				return
			}
			if attempt == 3 {
				t.Fatal("the lease moved during each read")
			}
		}
	})
}
