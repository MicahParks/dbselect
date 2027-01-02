package oracle

import (
	"cmp"
	"context"
	"io"
	"net"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// cutter is a proxy that ends a connection some time after it has passed on a block with handlers, or what at is in.
type cutter struct {
	at string
	// after is asked once the block is sent, and returns when the connection is to end.
	after func()
	reset bool
	armed atomic.Bool
}

func (c *cutter) before(t *testing.T, raw string) string {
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
	u.Host = listener.Addr().String()
	pass := func(client net.Conn) {
		defer client.Close()
		conn, err := net.Dial("tcp", server)
		if err != nil {
			return
		}
		defer conn.Close()
		go func() {
			defer client.Close()
			_, _ = io.Copy(client, conn)
		}()
		buf := make([]byte, 64<<10)
		for {
			n, err := client.Read(buf)
			if err != nil {
				return
			}
			if _, err := conn.Write(buf[:n]); err != nil {
				return
			}
			if strings.Contains(string(buf[:n]), cmp.Or(c.at, "EXCEPTION WHEN OTHERS")) && c.armed.Swap(false) {
				c.after()
				if c.reset {
					_ = conn.(*net.TCPConn).SetLinger(0)
				}
				return
			}
		}
	}
	go func() {
		for {
			client, err := listener.Accept()
			if err != nil {
				return
			}
			go pass(client)
		}
	}()
	return u.String()
}

// TestKeyCut loses the connection as a key changes: Oracle stops where it is and runs no handler, and the table has the
// old key or the new one, and each foreign key.
func TestKeyCut(t *testing.T) {
	eachServer(t, func(t *testing.T, s server) {
		db := open(t, s)
		const application = "dbselect/cut"
		c := &cutter{}
		opened, err := Driver{}.Open(t.Context(), engine.Params{URL: c.before(t, s.url()), PoolSize: 2, ConnectTimeout: 10 * time.Second, ApplicationName: application})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(opened.Close)
		cut := opened.(*DB)
		undo := []string{"DROP TABLE cut_t PURGE", "DROP TABLE cut_p PURGE"}
		t.Cleanup(func() { enginetest.Try(t, db, undo...) })
		setup := []string{
			"CREATE TABLE cut_p (id CONSTRAINT cut_p_pk PRIMARY KEY, code NOT NULL) NOLOGGING AS SELECT CAST(LEVEL AS NUMBER(10)), CAST(LEVEL AS NUMBER(10)) FROM dual CONNECT BY LEVEL <= 300000",
			"CREATE TABLE cut_t (id CONSTRAINT cut_t_pk PRIMARY KEY, p, a, n NOT NULL) NOLOGGING AS SELECT id, id, CAST(RPAD('x', 20, 'x') AS VARCHAR2(20)), id FROM cut_p",
			"ALTER TABLE cut_t ADD CONSTRAINT cut_t_f FOREIGN KEY (p) REFERENCES cut_p (id)",
		}
		table := func(name string, changes ...*dbselectv1.TableChange) *dbselectv1.SchemaChange {
			return dbselectv1.SchemaChange_builder{AlterTable: dbselectv1.TableChanges_builder{Name: new(name), Changes: changes}.Build()}.Build()
		}
		// keys are the constraints that hold, each with the columns it is on, its action, and whether its rows are checked.
		keys := func() []string {
			return strings.Split(read(t, db, `SELECT LISTAGG(c.constraint_name || ' ' || (SELECT LISTAGG(k.column_name, ',') WITHIN GROUP (ORDER BY k.position) FROM user_cons_columns k WHERE k.constraint_name = c.constraint_name) ||
' ' || c.deferrable || ' ' || c.delete_rule || ' ' || c.validated, CHR(10)) WITHIN GROUP (ORDER BY c.constraint_name)
FROM user_constraints c WHERE c.table_name IN ('CUT_T', 'CUT_P') AND c.constraint_type IN ('P', 'U', 'R') AND c.status = 'ENABLED'`), "\n")
		}
		shape := func() string {
			return read(t, db, "SELECT LISTAGG(i.index_name, ',') WITHIN GROUP (ORDER BY i.index_name) FROM user_indexes i WHERE i.table_name IN ('CUT_T', 'CUT_P')") + strings.Join(keys(), ",")
		}
		was := ""
		for name, test := range map[string]struct {
			changes []*dbselectv1.SchemaChange
			// last is the one made last, before its rows are looked at.
			last string
		}{
			"a primary key": {last: "CUT_T_PK N,A ", changes: []*dbselectv1.SchemaChange{table("CUT_T", drops("CUT_T_PK", ofPrimary), adds("CUT_T_PK", ofPrimary, "", "N", "A"))}},
			"a primary key made one that waits": {last: "CUT_T_PK ID DEFERRABLE ", changes: []*dbselectv1.SchemaChange{
				table("CUT_T", drops("CUT_T_PK", ofPrimary), adds("CUT_T_PK", ofPrimary, "DEFERRABLE", "ID"))}},
			"a primary key and the foreign key that holds it": {last: "CUT_T_F P NOT DEFERRABLE CASCADE ", changes: []*dbselectv1.SchemaChange{
				table("CUT_P", drops("CUT_P_PK", ofPrimary), adds("CUT_P_PK", ofPrimary, "", "CODE")),
				table("CUT_T", drops("CUT_T_F", ofForeign), refers("CUT_T_F", "CASCADE", "", "P", "CUT_P", "CODE"))}},
			"a foreign key": {last: "CUT_T_F P NOT DEFERRABLE CASCADE ", changes: []*dbselectv1.SchemaChange{
				table("CUT_T", drops("CUT_T_F", ofForeign), refers("CUT_T_F", "CASCADE", "", "P", "CUT_P", "ID"))}},
		} {
			last := func(key string) bool { return strings.HasPrefix(key, test.last) }
			for moment, after := range map[string]func(){
				"at once":     func() {},
				"soon":        func() { time.Sleep(50 * time.Millisecond) },
				"soon after":  func() { time.Sleep(200 * time.Millisecond) },
				"once it has": nil,
			} {
				t.Run(name+", "+moment, func(t *testing.T) {
					if got := shape(); was == "" || got != was {
						enginetest.Try(t, db, undo...)
						enginetest.ExecCommitted(t, db, setup...)
						was = shape()
					}
					stmts, err := engine.PlanSchema(t.Context(), cut, schema, test.changes)
					if err != nil {
						t.Fatal(err)
					}
					if c.after = after; after == nil {
						c.after = func() {
							for range 6000 {
								if slices.ContainsFunc(keys(), last) {
									return
								}
								time.Sleep(5 * time.Millisecond)
							}
						}
					}
					c.reset = !c.reset
					c.armed.Store(true)
					_, err = cut.ApplyDDL(t.Context(), stmts)
					if c.armed.Swap(false) {
						t.Fatalf("the connection was not cut: %v", err)
					}
					for read(t, db, "SELECT COUNT(*) FROM v$session WHERE program = '"+application+"' AND status = 'ACTIVE'") != "0" {
						time.Sleep(50 * time.Millisecond)
					}
					left := keys()
					for _, key := range []string{"CUT_P_PK ", "CUT_T_F ", "CUT_T_PK "} {
						if !slices.ContainsFunc(left, func(k string) bool { return strings.HasPrefix(k, key) }) {
							t.Errorf("%sis gone, and %q are left", key, left)
						}
					}
				})
			}
		}
	})
}

// TestCancelUnheard loses the connection that cancels a statement, before its answer: the statement ends all the same,
// and the cancel, whenever it comes, ends none of the pool's that follow.
func TestCancelUnheard(t *testing.T) {
	eachServer(t, func(t *testing.T, s server) {
		owner := open(t, s)
		enginetest.Try(t, owner, "DROP TABLE unheard PURGE")
		enginetest.ExecCommitted(t, owner, "CREATE TABLE unheard (id NUMBER PRIMARY KEY)", "INSERT INTO unheard VALUES (1)", "GRANT SELECT, INSERT, UPDATE, DELETE ON unheard TO dbselect_admin")
		t.Cleanup(func() { enginetest.Exec(t, owner, "DROP TABLE unheard PURGE") })
		c := &cutter{after: func() {}, at: "CANCEL SQL"}
		opened, err := Driver{}.Open(t.Context(), engine.Params{URL: c.before(t, strings.Replace(s.url(), "//dbselect:", "//dbselect_admin:", 1)), PoolSize: 1, ConnectTimeout: 10 * time.Second, ApplicationName: "dbselect/test"})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(opened.Close)
		db := opened.(*DB)
		session := read(t, db, "SELECT SYS_CONTEXT('USERENV', 'SESSIONID') FROM sys.dual")
		holder, err := owner.db.BeginTx(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = holder.Rollback() }()
		if _, err := holder.ExecContext(t.Context(), "DELETE FROM unheard"); err != nil {
			t.Fatal(err)
		}
		c.armed.Store(true)
		short, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		at := time.Now()
		_, err = db.db.ExecContext(short, "UPDATE "+schema+".unheard SET id = 2")
		if took := time.Since(at); err == nil || took > 10*time.Second {
			t.Errorf("the statement ended after %s: %v", took.Round(time.Millisecond), err)
		}
		if c.armed.Load() {
			t.Fatal("no cancel was cut")
		}
		for range 5 {
			if now := read(t, db, "SELECT SYS_CONTEXT('USERENV', 'SESSIONID') FROM sys.dual"); now == session {
				t.Error("the session that a cancel may still reach is used again")
			}
		}
	})
}
