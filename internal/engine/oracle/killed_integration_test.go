package oracle

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

const killedProgram = "dbselect/killed"

// stopsSQL has the test's sessions stop before one of the statements they change the schema with, counted from 1.
var stopsSQL = []string{
	"CREATE TABLE killed_at (run NUMBER, at NUMBER, seen NUMBER)", "INSERT INTO killed_at VALUES (0, 0, 0)", "COMMIT",
	`CREATE PROCEDURE killed_step IS
  PRAGMA AUTONOMOUS_TRANSACTION;
  this NUMBER;
  stop NUMBER;
  n NUMBER;
BEGIN
  UPDATE killed_at SET seen = seen + 1 RETURNING run, at, seen INTO this, stop, n;
  COMMIT;
  IF n = stop THEN
    DBMS_APPLICATION_INFO.SET_CLIENT_INFO('stopped ' || this);
    FOR i IN 1 .. 600 LOOP
      DBMS_SESSION.SLEEP(0.1);
    END LOOP;
  END IF;
END;`,
	`CREATE TRIGGER killed_stops BEFORE DDL ON SCHEMA WHEN (SYS_CONTEXT('USERENV', 'CLIENT_PROGRAM_NAME') = '` + killedProgram + `')
BEGIN
  killed_step;
END;`,
}

var killedSQL = []string{
	"CREATE TABLE killed_p (id NUMBER(10) CONSTRAINT killed_p_pk PRIMARY KEY, code NUMBER(10) NOT NULL, far NUMBER(10) NOT NULL CONSTRAINT killed_p_u UNIQUE)",
	"CREATE TABLE killed_o (id NUMBER(10) CONSTRAINT killed_o_pk PRIMARY KEY, code NUMBER(10) NOT NULL)",
	"CREATE TABLE killed_t (id NUMBER(10) CONSTRAINT killed_t_pk PRIMARY KEY, p NUMBER(10) CONSTRAINT killed_t_f REFERENCES killed_p (id), a NUMBER(10))",
	"CREATE TRIGGER killed_tr BEFORE INSERT ON killed_t FOR EACH ROW BEGIN :NEW.a := 1; END;", "ALTER TRIGGER killed_tr DISABLE",
	"CREATE VIEW killed_v (id, a CONSTRAINT killed_v_u UNIQUE RELY DISABLE NOVALIDATE, CONSTRAINT killed_v_pk PRIMARY KEY (id) RELY DISABLE NOVALIDATE) AS SELECT id, a FROM killed_t",
	"COMMENT ON TABLE killed_v IS 'it''s the view'", "COMMENT ON COLUMN killed_v.a IS 'it''s a'",
	"CREATE TRIGGER killed_v_tr INSTEAD OF INSERT ON killed_v FOR EACH ROW BEGIN NULL; END;",
	"CREATE TRIGGER killed_v_tr2 INSTEAD OF DELETE ON killed_v FOR EACH ROW BEGIN NULL; END;", "ALTER TRIGGER killed_v_tr2 DISABLE",
}

// killing changes the test's schema in a session that stops before each of its statements in turn.
type killing struct {
	db, admin, changer *DB
	gate               *gate
	runs               int
}

func newKilling(t *testing.T, s server, within time.Duration) *killing {
	t.Helper()
	k := &killing{db: open(t, s), admin: openAs(t, s, "dbselect_admin", ""), gate: &gate{}}
	opened, err := Driver{}.Open(t.Context(), engine.Params{URL: k.gate.before(t, s.url()), PoolSize: 2, ConnectTimeout: 3 * time.Second, ApplicationName: killedProgram})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(opened.Close)
	k.changer = opened.(*DB)
	k.changer.putsBackWithin = within
	stops := []string{"DROP TRIGGER killed_stops", "DROP PROCEDURE killed_step", "DROP TABLE killed_at PURGE"}
	enginetest.Try(t, k.db, stops...)
	enginetest.ExecCommitted(t, k.db, stopsSQL...)
	t.Cleanup(func() { enginetest.Try(t, k.db, stops...); k.drop(t) })
	return k
}

func (k *killing) drop(t *testing.T) {
	enginetest.Try(t, k.db, "DROP VIEW killed_v", "DROP TABLE killed_t PURGE", "DROP TABLE killed_p PURGE", "DROP TABLE killed_o PURGE")
}

// before makes the schema anew and the changes, whose session stops before its statement at. end ends it, and failed is
// what the change says then. over is a change of fewer statements.
func (k *killing) before(t *testing.T, at int, changes []*dbselectv1.SchemaChange, end func(session string)) (failed error, over bool) {
	t.Helper()
	k.drop(t)
	enginetest.ExecCommitted(t, k.db, killedSQL...)
	enginetest.ExecCommitted(t, k.db, fmt.Sprintf("UPDATE killed_at SET run = run + 1, at = %d, seen = 0", at))
	k.runs++
	stmts, err := engine.PlanSchema(t.Context(), k.changer, schema, changes)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := engine.ApplySchema(t.Context(), k.changer, k.changer, stmts)
		done <- err
	}()
	for {
		select {
		case err := <-done:
			return err, true
		case <-time.After(20 * time.Millisecond):
		}
		if session := read(t, k.db, "SELECT MAX(sid || ',' || serial#) FROM v$session WHERE program = '"+killedProgram+"' AND client_info = 'stopped "+strconv.Itoa(k.runs)+"' AND status = 'ACTIVE'"); session != "" {
			end(session)
			err := <-done
			// A session that had its answer before it was ended is back in the pool, and refuses what runs on it next.
			k.changer.db.SetMaxIdleConns(0)
			k.changer.db.SetMaxIdleConns(2)
			return err, false
		}
	}
}

func (k *killing) kill(t *testing.T, session string) {
	t.Helper()
	// ORA-00031: it is marked, and ends a moment later.
	if _, err := k.admin.db.ExecContext(t.Context(), "ALTER SYSTEM KILL SESSION '"+session+"' IMMEDIATE"); err != nil && k.admin.Describe(err).GetCode() != "ORA-00031" {
		t.Fatal(err)
	}
}

// missing are the beginnings of has that no line of what the schema has begins with.
func (k *killing) missing(t *testing.T, has []string) []string {
	t.Helper()
	left := strings.Split(read(t, k.db, `SELECT LISTAGG(x, CHR(10)) WITHIN GROUP (ORDER BY x) FROM (
SELECT c.table_name || ' ' || c.constraint_type || ' ' || c.constraint_name || ' ' || c.status x FROM user_constraints c WHERE c.table_name LIKE 'KILLED\__' ESCAPE '\' AND c.constraint_type IN ('P', 'U', 'R')
UNION ALL SELECT t.table_name || ' trigger ' || t.status || ' ' || o.status || ' ' || t.trigger_name FROM user_triggers t JOIN user_objects o ON o.object_name = t.trigger_name AND o.object_type = 'TRIGGER'
UNION ALL SELECT c.table_name || ' comment ' || c.comments FROM user_tab_comments c WHERE c.table_name = 'KILLED_V' AND c.comments IS NOT NULL
UNION ALL SELECT c.table_name || ' comment on ' || c.column_name || c.comments FROM user_col_comments c WHERE c.table_name = 'KILLED_V' AND c.comments IS NOT NULL)`), "\n")
	return slices.DeleteFunc(slices.Clone(has), func(begins string) bool {
		return slices.ContainsFunc(left, func(line string) bool { return strings.HasPrefix(line, begins) })
	})
}

type killedCase struct {
	changes []*dbselectv1.SchemaChange
	// has begins a line of what there is of each that is to be there, whatever becomes of the change.
	has []string
	// apart is a change that can't be one statement, whose failure says what to run.
	apart bool
}

func killedCases() map[string]killedCase {
	table := func(name string, changes ...*dbselectv1.TableChange) *dbselectv1.SchemaChange {
		return dbselectv1.SchemaChange_builder{AlterTable: dbselectv1.TableChanges_builder{Name: new(name), Changes: changes}.Build()}.Build()
	}
	typed := func(column, to string) *dbselectv1.TableChange {
		return dbselectv1.TableChange_builder{AlterColumn: dbselectv1.AlterColumn_builder{Name: new(column), DataType: new(to)}.Build()}.Build()
	}
	trigger := func(definition string) *dbselectv1.SchemaChange {
		off := dbselectv1.TableChange_builder{SetTriggerEnabled: dbselectv1.TriggerEnabled_builder{Name: new("KILLED_TR"), Enabled: new(false)}.Build()}.Build()
		return table("KILLED_T", enginetest.ReplaceTrigger("KILLED_TR", definition), off)
	}
	out := map[string]killedCase{
		"a primary key": {[]*dbselectv1.SchemaChange{table("KILLED_O", drops("KILLED_O_PK", ofPrimary), adds("KILLED_O_PK", ofPrimary, "", "CODE"))},
			[]string{"KILLED_O P ", "KILLED_P P ", "KILLED_P U ", "KILLED_T P ", "KILLED_T R "}, false},
		"a key and the foreign key that holds it": {[]*dbselectv1.SchemaChange{
			table("KILLED_P", drops("KILLED_P_PK", ofPrimary), adds("KILLED_P_PK", ofPrimary, "", "CODE")),
			table("KILLED_T", drops("KILLED_T_F", ofForeign), refers("KILLED_T_F", "CASCADE", "", "P", "KILLED_P", "CODE"))}, nil, false},
		"a foreign key": {[]*dbselectv1.SchemaChange{
			table("KILLED_T", drops("KILLED_T_F", ofForeign), refers("KILLED_T_F", "CASCADE", "", "P", "KILLED_P", "ID"))}, nil, false},
		"a foreign key that goes to another table as its key changes": {[]*dbselectv1.SchemaChange{
			table("KILLED_P", drops("KILLED_P_PK", ofPrimary), adds("KILLED_P_PK", ofPrimary, "", "CODE")),
			table("KILLED_T", drops("KILLED_T_F", ofForeign), refers("KILLED_T_F", "", "", "P", "KILLED_O", "ID"))}, nil, false},
		"a foreign key that goes to a new key as its key changes": {[]*dbselectv1.SchemaChange{
			table("KILLED_P", drops("KILLED_P_PK", ofPrimary), adds("KILLED_P_PK", ofPrimary, "", "CODE")),
			table("KILLED_O", adds("KILLED_O_U", ofUnique, "", "CODE")),
			table("KILLED_T", drops("KILLED_T_F", ofForeign), refers("KILLED_T_F", "", "", "P", "KILLED_O", "CODE"))}, nil, false},
		"a foreign key that goes to a key that changes as its own does": {[]*dbselectv1.SchemaChange{
			table("KILLED_P", drops("KILLED_P_PK", ofPrimary), adds("KILLED_P_PK", ofPrimary, "", "CODE")),
			table("KILLED_O", drops("KILLED_O_PK", ofPrimary), adds("KILLED_O_PK", ofPrimary, "", "CODE")),
			table("KILLED_T", drops("KILLED_T_F", ofForeign), refers("KILLED_T_F", "", "", "P", "KILLED_O", "CODE"))}, nil, false},
		"a foreign key that goes to another key as its own is dropped": {[]*dbselectv1.SchemaChange{
			table("KILLED_P", drops("KILLED_P_PK", ofPrimary)),
			table("KILLED_T", drops("KILLED_T_F", ofForeign), refers("KILLED_T_F", "", "", "P", "KILLED_P", "FAR"))},
			[]string{"KILLED_O P ", "KILLED_P U ", "KILLED_T P ", "KILLED_T R "}, false},
		"a foreign key whose columns get room": {[]*dbselectv1.SchemaChange{
			table("KILLED_P", typed("ID", "NUMBER(12)")),
			table("KILLED_T", typed("P", "NUMBER(12)"), drops("KILLED_T_F", ofForeign), refers("KILLED_T_F", "CASCADE", "", "P", "KILLED_P", "ID"))}, nil, false},
		"a key that changes, and a foreign key whose columns get room": {[]*dbselectv1.SchemaChange{
			table("KILLED_P", typed("ID", "NUMBER(12)"), drops("KILLED_P_PK", ofPrimary), adds("KILLED_P_PK", ofPrimary, "", "CODE")),
			table("KILLED_T", typed("P", "NUMBER(12)"), drops("KILLED_T_F", ofForeign), refers("KILLED_T_F", "CASCADE", "", "P", "KILLED_P", "CODE"))}, nil, false},
		"a foreign key whose columns become text": {[]*dbselectv1.SchemaChange{
			table("KILLED_P", typed("ID", "VARCHAR2(20)")),
			table("KILLED_T", typed("P", "VARCHAR2(20)"), drops("KILLED_T_F", ofForeign), refers("KILLED_T_F", "", "", "P", "KILLED_P", "ID"))}, nil, true},
		"a trigger":                    {[]*dbselectv1.SchemaChange{trigger("CREATE TRIGGER killed_tr BEFORE INSERT ON killed_t FOR EACH ROW BEGIN :NEW.a := 2; END;")}, nil, false},
		"a trigger given another name": {[]*dbselectv1.SchemaChange{trigger("CREATE TRIGGER killed_tn BEFORE INSERT ON killed_t FOR EACH ROW BEGIN :NEW.a := 2; END;")}, nil, false},
		"a view":                       {[]*dbselectv1.SchemaChange{table("KILLED_V", dbselectv1.TableChange_builder{SetViewQuery: new("SELECT id, a FROM killed_t WHERE id > 0")}.Build())}, nil, false},
		"a foreign key to columns that had no key": {[]*dbselectv1.SchemaChange{
			table("KILLED_P", drops("KILLED_P_PK", ofPrimary), adds("KILLED_P_PK", ofPrimary, "", "CODE"), adds("KILLED_P_I", ofUnique, "", "ID")),
			table("KILLED_T", drops("KILLED_T_F", ofForeign), refers("KILLED_T_F", "CASCADE", "", "P", "KILLED_P", "ID"))}, nil, true},
	}
	for name, c := range out {
		if c.has == nil {
			c.has = []string{"KILLED_O P ", "KILLED_P P ", "KILLED_P U ", "KILLED_T P ", "KILLED_T R "}
		}
		c.has = append(c.has, "KILLED_T trigger DISABLED VALID ", "KILLED_V P ", "KILLED_V U ", "KILLED_V trigger ENABLED VALID KILLED_V_TR", "KILLED_V trigger DISABLED VALID KILLED_V_TR2",
			"KILLED_V comment it's the view", "KILLED_V comment on Ait's a")
		out[name] = c
	}
	return out
}

// TestKilled ends the session before each statement of a change of a key, a foreign key, a trigger, or a view, whose
// handlers Oracle then doesn't run: nothing is gone for it.
func TestKilled(t *testing.T) {
	eachServer(t, func(t *testing.T, s server) {
		k := newKilling(t, s, putBackWithin)
		for name, c := range killedCases() {
			t.Run(name, func(t *testing.T) {
				for at := 1; ; at++ {
					failed, over := k.before(t, at, c.changes, func(session string) { k.kill(t, session) })
					if over != (failed == nil) {
						t.Fatalf("before %d: the change is over: %t, %v", at, over, failed)
					}
					if over {
						return
					}
					missing := k.missing(t, c.has)
					if lost, ok := errors.AsType[*engine.LeftOut](failed); len(missing) > 0 && (!c.apart || !ok || !strings.Contains(lost.Error(), `ADD CONSTRAINT "KILLED_T_F"`)) || len(missing) == 0 && ok {
						t.Errorf("before %d: %q is gone: %v", at, missing, failed)
					}
				}
			})
		}
	})
}

// TestKilledOtherwise ends the change as others may: by a kill that waits for the session, and by a cancel from another
// session, which no handler hears either.
func TestKilledOtherwise(t *testing.T) {
	eachServer(t, func(t *testing.T, s server) {
		k := newKilling(t, s, putBackWithin)
		for how, end := range map[string]string{"killed when it can be": "KILL SESSION", "canceled": "CANCEL SQL"} {
			for _, name := range []string{"a key and the foreign key that holds it", "a trigger"} {
				c := killedCases()[name]
				t.Run(name+" "+how, func(t *testing.T) {
					for at := 1; ; at++ {
						failed, over := k.before(t, at, c.changes, func(session string) {
							if _, err := k.admin.db.ExecContext(t.Context(), "ALTER SYSTEM "+end+" '"+session+"'"); err != nil && k.admin.Describe(err).GetCode() != "ORA-00031" {
								t.Fatal(err)
							}
						})
						if over {
							if failed != nil {
								t.Errorf("the change: %v", failed)
							}
							return
						}
						if missing := k.missing(t, c.has); len(missing) > 0 {
							t.Errorf("before %d: %q is gone: %v", at, missing, failed)
						}
					}
				})
			}
		}
	})
}

// TestKilledUnreached is TestKilled where the database can't be reached after either: what the failure says to run puts
// back what is gone.
func TestKilledUnreached(t *testing.T) {
	eachServer(t, func(t *testing.T, s server) {
		k := newKilling(t, s, time.Second)
		cases := killedCases()
		for _, name := range []string{"a key and the foreign key that holds it", "a trigger given another name", "a view"} {
			t.Run(name, func(t *testing.T) {
				for at := 1; ; at++ {
					failed, over := k.before(t, at, cases[name].changes, func(session string) {
						k.gate.shut()
						k.kill(t, session)
					})
					k.gate.open()
					if over {
						return
					}
					missing := k.missing(t, cases[name].has)
					lost, ok := errors.AsType[*engine.LeftOut](failed)
					if !ok {
						if len(missing) > 0 {
							t.Errorf("before %d: %q is gone: %v", at, missing, failed)
						}
						continue
					}
					if !lost.Unsure {
						t.Errorf("before %d: the failure is sure: %v", at, lost)
					}
					for _, o := range lost.Owed {
						enginetest.Try(t, k.db, slices.Concat(o.Back, o.Next)...)
					}
					if missing := k.missing(t, cases[name].has); len(missing) > 0 {
						t.Errorf("before %d: %q is gone once this has run: %v", at, missing, failed)
					}
				}
			})
		}
	})
}

// gate is a proxy that loses its connections, and takes no more, while it is shut.
type gate struct {
	mu     sync.Mutex
	closed bool
	conns  []net.Conn
}

func (g *gate) before(t *testing.T, raw string) string {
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
	go func() {
		for {
			client, err := listener.Accept()
			if err != nil {
				return
			}
			conn, err := net.Dial("tcp", server)
			if err != nil || !g.passes(client, conn) {
				_ = client.Close()
				continue
			}
			for _, way := range [][2]net.Conn{{client, conn}, {conn, client}} {
				go func() {
					_, _ = io.Copy(way[0], way[1])
					_ = way[0].Close()
				}()
			}
		}
	}()
	return u.String()
}

func (g *gate) passes(conns ...net.Conn) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.conns = append(g.conns, conns...)
	return !g.closed
}

func (g *gate) shut() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.closed = true
	for _, conn := range g.conns {
		_ = conn.Close()
	}
	g.conns = nil
}

func (g *gate) open() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.closed = false
}
