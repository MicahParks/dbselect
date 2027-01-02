package oracle

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

const ofCheck = dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK

func drops(name string, kind dbselectv1.ConstraintKind) *dbselectv1.TableChange {
	return dbselectv1.TableChange_builder{DropConstraint: dbselectv1.DropConstraint_builder{Name: proto.String(name), Kind: kind.Enum()}.Build()}.Build()
}

func adds(name string, kind dbselectv1.ConstraintKind, beyond string, columns ...string) *dbselectv1.TableChange {
	return dbselectv1.TableChange_builder{AddConstraint: dbselectv1.ConstraintSpec_builder{Name: proto.String(name), Kind: kind.Enum(), Columns: columns, Beyond: proto.String(beyond)}.Build()}.Build()
}

func refers(name, action, beyond, column, table string, to ...string) *dbselectv1.TableChange {
	return dbselectv1.TableChange_builder{AddConstraint: dbselectv1.ConstraintSpec_builder{Name: proto.String(name), Kind: ofForeign.Enum(), Columns: []string{column},
		ReferencedSchema: proto.String("DBSELECT"), ReferencedTable: proto.String(table), ReferencedColumns: to, OnDelete: proto.String(action), Beyond: proto.String(beyond)}.Build()}.Build()
}

func checks(name, condition, beyond string) *dbselectv1.TableChange {
	return dbselectv1.TableChange_builder{AddConstraint: dbselectv1.ConstraintSpec_builder{Name: proto.String(name), Kind: ofCheck.Enum(), Check: proto.String(condition), Beyond: proto.String(beyond)}.Build()}.Build()
}

func addsIndex(name string, unique bool, columns ...string) *dbselectv1.TableChange {
	return dbselectv1.TableChange_builder{AddIndex: dbselectv1.IndexSpec_builder{Name: proto.String(name), Columns: columns, Unique: proto.Bool(unique)}.Build()}.Build()
}

func dropsIndex(name string) *dbselectv1.TableChange {
	return dbselectv1.TableChange_builder{DropIndex: proto.String(name)}.Build()
}

// TestKeyReplaced changes each kind of a constraint and an index, on rows that take the new one and on rows that do not.
func TestKeyReplaced(t *testing.T) { eachServer(t, testKeyReplaced) }

func testKeyReplaced(t *testing.T, s server) {
	db := open(t, s)
	// n is on each row its own, two is alike on two rows, some is missing in one, and far is on no row of the parent.
	setup := []string{
		"CREATE TABLE swapped_p (id NUMBER(10) CONSTRAINT swapped_p_pk PRIMARY KEY, code NUMBER(10) CONSTRAINT swapped_p_u UNIQUE)",
		"INSERT INTO swapped_p SELECT LEVEL, LEVEL + 10 FROM dual CONNECT BY LEVEL <= 3",
		`CREATE TABLE swapped (id NUMBER(10) CONSTRAINT swapped_pk PRIMARY KEY, n NUMBER(10) CONSTRAINT swapped_u UNIQUE, two NUMBER(10), some NUMBER(10),
far NUMBER(10), p NUMBER(10) CONSTRAINT swapped_f REFERENCES swapped_p (id), plain NUMBER(10),
CONSTRAINT swapped_c CHECK (n > 0), CONSTRAINT swapped_off UNIQUE (two, p) DISABLE, CONSTRAINT swapped_late UNIQUE (n, two) DEFERRABLE)`,
		"INSERT INTO swapped SELECT LEVEL, LEVEL, TRUNC(LEVEL / 2), NULLIF(LEVEL, 2), LEVEL + 90, 1, LEVEL FROM dual CONNECT BY LEVEL <= 3",
		"INSERT INTO swapped VALUES (4, 4, 1, 4, 94, 1, 4)",
		"CREATE INDEX swapped_i ON swapped (two)",
		"CREATE INDEX swapped_plain ON swapped (plain)",
		"CREATE TABLE swapped_k (id NUMBER(10), p NUMBER(10) CONSTRAINT swapped_k_f REFERENCES swapped (n))",
	}
	undo := []string{"DROP TRIGGER swapped_no", "DROP TABLE swapped_k PURGE", "DROP TABLE swapped PURGE", "DROP TABLE swapped_p PURGE"}
	// Every constraint and index of the table, as the dictionary has them, and the names Oracle gave as one.
	state := func() string {
		return read(t, db, `SELECT LISTAGG(x, CHR(10)) WITHIN GROUP (ORDER BY x) FROM (
SELECT REGEXP_REPLACE(c.constraint_name, '^SYS_C\d+$', 'SYS') || ' ' || c.constraint_type || ' ' || c.status || ' ' || c.validated || ' ' || c.deferrable || ' ' || c.deferred || ' ' || c.delete_rule || ' ' || c.index_name || ' ' || c.search_condition_vc || ' ' ||
(SELECT LISTAGG(k.column_name, ',') WITHIN GROUP (ORDER BY k.position, k.column_name) FROM user_cons_columns k WHERE k.constraint_name = c.constraint_name) x FROM user_constraints c WHERE c.table_name = 'SWAPPED'
UNION ALL SELECT 'index ' || i.index_name || ' ' || i.uniqueness || ' ' || i.visibility || ' ' ||
(SELECT LISTAGG(k.column_name, ',') WITHIN GROUP (ORDER BY k.column_position) FROM user_ind_columns k WHERE k.index_name = i.index_name) FROM user_indexes i WHERE i.table_name = 'SWAPPED')`)
	}
	const notToday = `CREATE TRIGGER swapped_no BEFORE ALTER ON SCHEMA DECLARE t ora_name_list_t; n PLS_INTEGER := ora_sql_txt(t); s VARCHAR2(4000);
BEGIN FOR i IN 1 .. n LOOP s := s || t(i); END LOOP; IF INSTR(s, 'PRIMARY KEY ("ID", "N")') > 0 THEN RAISE_APPLICATION_ERROR(-20001, 'not today'); END IF; END;`
	const stillNotNull = `SYS C ENABLED VALIDATED NOT DEFERRABLE IMMEDIATE   "ID" IS NOT NULL ID`
	primary := []string{"SWAPPED_PK P ENABLED VALIDATED NOT DEFERRABLE IMMEDIATE  SWAPPED_PK  ID", "index SWAPPED_PK UNIQUE VISIBLE ID"}
	made := false
	for name, c := range map[string]struct {
		// first runs before the change, and refused is what the database says to it, where it says so.
		first   []string
		changes []*dbselectv1.TableChange
		refused string
		// has and hasNot are lines of the state after, which is the one before but for them.
		has, hasNot []string
		// once is one change too many to make both ways.
		once bool
	}{
		"a unique key on other columns": {
			once:    true,
			changes: []*dbselectv1.TableChange{drops("SWAPPED_LATE", ofUnique), adds("SWAPPED_LATE", ofUnique, "", "PLAIN")},
			has:     []string{"SWAPPED_LATE U ENABLED VALIDATED NOT DEFERRABLE IMMEDIATE  SWAPPED_PLAIN  PLAIN"},
			hasNot:  []string{"SWAPPED_LATE U ENABLED VALIDATED DEFERRABLE IMMEDIATE  SWAPPED_LATE  N,TWO", "index SWAPPED_LATE NONUNIQUE VISIBLE N,TWO"},
		},
		"a unique key on other columns, with an index of its own": {
			changes: []*dbselectv1.TableChange{drops("SWAPPED_LATE", ofUnique), adds("SWAPPED_LATE", ofUnique, "", "ID", "TWO")},
			has:     []string{"SWAPPED_LATE U ENABLED VALIDATED NOT DEFERRABLE IMMEDIATE  SWAPPED_LATE  ID,TWO", "index SWAPPED_LATE UNIQUE VISIBLE ID,TWO"},
			hasNot:  []string{"SWAPPED_LATE U ENABLED VALIDATED DEFERRABLE IMMEDIATE  SWAPPED_LATE  N,TWO", "index SWAPPED_LATE NONUNIQUE VISIBLE N,TWO"},
		},
		"a unique key on the first of its columns": {
			changes: []*dbselectv1.TableChange{drops("SWAPPED_LATE", ofUnique), adds("SWAPPED_LATE", ofUnique, "", "TWO")}, refused: "ORA-02299",
		},
		"a unique key that two rows share": {
			changes: []*dbselectv1.TableChange{drops("SWAPPED_LATE", ofUnique), adds("SWAPPED_LATE", ofUnique, "", "TWO", "P")}, refused: "ORA-02261",
		},
		"a unique key under another name": {
			changes: []*dbselectv1.TableChange{drops("SWAPPED_LATE", ofUnique), adds("OTHER", ofUnique, "", "TWO")}, refused: "ORA-02299",
		},
		"a unique key under no name": {
			changes: []*dbselectv1.TableChange{drops("SWAPPED_LATE", ofUnique), adds("", ofUnique, "", "TWO")}, refused: "ORA-02299",
		},
		"a unique key that a foreign key references": {
			changes: []*dbselectv1.TableChange{drops("SWAPPED_U", ofUnique), adds("SWAPPED_U", ofUnique, "", "ID", "P")}, refused: "ORA-02273",
		},
		"a unique key that waits no more": {
			once:    true,
			changes: []*dbselectv1.TableChange{drops("SWAPPED_LATE", ofUnique), adds("SWAPPED_LATE", ofUnique, "", "N", "TWO")},
			has:     []string{"SWAPPED_LATE U ENABLED VALIDATED NOT DEFERRABLE IMMEDIATE  SWAPPED_LATE  N,TWO", "index SWAPPED_LATE UNIQUE VISIBLE N,TWO"},
			hasNot:  []string{"SWAPPED_LATE U ENABLED VALIDATED DEFERRABLE IMMEDIATE  SWAPPED_LATE  N,TWO", "index SWAPPED_LATE NONUNIQUE VISIBLE N,TWO"},
		},
		"a unique key turned on": {
			changes: []*dbselectv1.TableChange{drops("SWAPPED_OFF", ofUnique), adds("SWAPPED_OFF", ofUnique, "", "TWO", "P")}, refused: "ORA-02299",
		},
		"a unique key that is off made one that waits": {
			changes: []*dbselectv1.TableChange{drops("SWAPPED_OFF", ofUnique), adds("SWAPPED_OFF", ofUnique, "DEFERRABLE", "TWO", "P")}, refused: "The rows of SWAPPED do not fit the unique key (TWO, P)",
		},
		"a unique key turned off": {
			once:    true,
			changes: []*dbselectv1.TableChange{drops("SWAPPED_LATE", ofUnique), adds("SWAPPED_LATE", ofUnique, "DEFERRABLE INITIALLY DEFERRED DISABLE", "N", "TWO")},
			has:     []string{"SWAPPED_LATE U DISABLED NOT VALIDATED DEFERRABLE DEFERRED    N,TWO"},
			hasNot:  []string{"SWAPPED_LATE U ENABLED VALIDATED DEFERRABLE IMMEDIATE  SWAPPED_LATE  N,TWO"},
		},
		"a primary key": {
			changes: []*dbselectv1.TableChange{drops("SWAPPED_PK", ofPrimary), adds("SWAPPED_PK", ofPrimary, "", "ID", "TWO")},
			has:     []string{"SWAPPED_PK P ENABLED VALIDATED NOT DEFERRABLE IMMEDIATE  SWAPPED_PK  ID,TWO", "index SWAPPED_PK UNIQUE VISIBLE ID,TWO"},
			hasNot:  []string{"SWAPPED_PK P ENABLED VALIDATED NOT DEFERRABLE IMMEDIATE  SWAPPED_PK  ID", "index SWAPPED_PK UNIQUE VISIBLE ID"},
		},
		"a primary key under no name": {
			changes: []*dbselectv1.TableChange{drops("SWAPPED_PK", ofPrimary), adds("", ofPrimary, "", "TWO")}, refused: "The rows of SWAPPED do not fit the primary key (TWO)",
		},
		"a primary key that two rows share": {
			changes: []*dbselectv1.TableChange{drops("SWAPPED_PK", ofPrimary), adds("SWAPPED_PK", ofPrimary, "", "TWO")}, refused: "The rows of SWAPPED do not fit the primary key (TWO)",
		},
		"a primary key that one row lacks": {
			changes: []*dbselectv1.TableChange{drops("SWAPPED_PK", ofPrimary), adds("SWAPPED_PK", ofPrimary, "", "SOME")}, refused: "The rows of SWAPPED do not fit the primary key (SOME)",
		},
		"a primary key on no column of the table": {
			changes: []*dbselectv1.TableChange{drops("SWAPPED_PK", ofPrimary), adds("SWAPPED_PK", ofPrimary, "", "MISSING")}, refused: "ORA-00904",
		},
		"a primary key refused once the old one is gone": {
			first:   []string{notToday},
			changes: []*dbselectv1.TableChange{drops("SWAPPED_PK", ofPrimary), adds("SWAPPED_PK", ofPrimary, "", "ID", "N")}, refused: "not today",
		},
		"a primary key made a unique one": {
			once:    true,
			changes: []*dbselectv1.TableChange{drops("SWAPPED_PK", ofPrimary), adds("SWAPPED_PK", ofUnique, "", "ID")},
			has:     []string{"SWAPPED_PK U ENABLED VALIDATED NOT DEFERRABLE IMMEDIATE  SWAPPED_PK  ID", stillNotNull},
			hasNot:  []string{"SWAPPED_PK P ENABLED VALIDATED NOT DEFERRABLE IMMEDIATE  SWAPPED_PK  ID"},
		},
		"a primary key on another column": {
			changes: []*dbselectv1.TableChange{drops("SWAPPED_PK", ofPrimary), adds("SWAPPED_PK", ofPrimary, "", "FAR")},
			has:     []string{"SWAPPED_PK P ENABLED VALIDATED NOT DEFERRABLE IMMEDIATE  SWAPPED_PK  FAR", "index SWAPPED_PK UNIQUE VISIBLE FAR", stillNotNull},
			hasNot:  primary,
		},
		"a primary key on another column, refused once the old one is gone": {
			first:   []string{strings.Replace(notToday, "(\"ID\", \"N\")", "(\"FAR\")", 1)},
			changes: []*dbselectv1.TableChange{drops("SWAPPED_PK", ofPrimary), adds("SWAPPED_PK", ofPrimary, "", "FAR")}, refused: "not today",
		},
		"a primary key that goes": {
			changes: []*dbselectv1.TableChange{drops("SWAPPED_PK", ofPrimary)},
			has:     []string{stillNotNull}, hasNot: primary,
		},
		"a primary key that goes, with a column that is to take NULL": {
			changes: []*dbselectv1.TableChange{drops("SWAPPED_PK", ofPrimary),
				dbselectv1.TableChange_builder{AlterColumn: dbselectv1.AlterColumn_builder{Name: proto.String("ID"), Nullable: proto.Bool(true)}.Build()}.Build()},
			hasNot: primary,
		},
		"a unique key that waits and goes": {
			changes: []*dbselectv1.TableChange{drops("SWAPPED_LATE", ofUnique)},
			hasNot:  []string{"SWAPPED_LATE U ENABLED VALIDATED DEFERRABLE IMMEDIATE  SWAPPED_LATE  N,TWO", "index SWAPPED_LATE NONUNIQUE VISIBLE N,TWO"},
		},
		"a unique key that waits and goes, whose index another has too": {
			first:   []string{"ALTER TABLE swapped ADD CONSTRAINT swapped_w UNIQUE (far, p) DEFERRABLE", "ALTER TABLE swapped ADD CONSTRAINT swapped_far UNIQUE (far)"},
			changes: []*dbselectv1.TableChange{drops("SWAPPED_W", ofUnique)},
			hasNot:  []string{"SWAPPED_W U ENABLED VALIDATED DEFERRABLE IMMEDIATE  SWAPPED_W  FAR,P"},
		},
		"a unique key that goes with an index of another name": {
			first:   []string{"ALTER TABLE swapped ADD CONSTRAINT swapped_w UNIQUE (far, p) USING INDEX (CREATE UNIQUE INDEX swapped_own ON swapped (far, p))"},
			changes: []*dbselectv1.TableChange{drops("SWAPPED_W", ofUnique)},
			hasNot:  []string{"SWAPPED_W U ENABLED VALIDATED NOT DEFERRABLE IMMEDIATE  SWAPPED_OWN  FAR,P", "index SWAPPED_OWN UNIQUE VISIBLE FAR,P"},
		},
		"a unique key that goes without the table's own index": {
			first:   []string{"CREATE INDEX swapped_own ON swapped (far, p)", "ALTER TABLE swapped ADD CONSTRAINT swapped_w UNIQUE (far, p) USING INDEX swapped_own"},
			changes: []*dbselectv1.TableChange{drops("SWAPPED_W", ofUnique)},
			hasNot:  []string{"SWAPPED_W U ENABLED VALIDATED NOT DEFERRABLE IMMEDIATE  SWAPPED_OWN  FAR,P"},
		},
		"a primary key whose new index a lost connection left": {
			first:   []string{"CREATE UNIQUE INDEX swapped_pk_new ON swapped (far)"},
			changes: []*dbselectv1.TableChange{drops("SWAPPED_PK", ofPrimary), adds("SWAPPED_PK", ofPrimary, "", "FAR")},
			has:     []string{"SWAPPED_PK P ENABLED VALIDATED NOT DEFERRABLE IMMEDIATE  SWAPPED_PK  FAR", "index SWAPPED_PK UNIQUE VISIBLE FAR", stillNotNull},
			hasNot:  append([]string{"index SWAPPED_PK_NEW UNIQUE VISIBLE FAR"}, primary...),
		},
		"a primary key beside another index of the new one's name": {
			first:   []string{"CREATE UNIQUE INDEX swapped_pk_new ON swapped (far, p)"},
			changes: []*dbselectv1.TableChange{drops("SWAPPED_PK", ofPrimary), adds("SWAPPED_PK", ofPrimary, "", "FAR")}, refused: "ORA-00955",
		},
		"a foreign key that cascades": {
			changes: []*dbselectv1.TableChange{drops("SWAPPED_F", ofForeign), refers("SWAPPED_F", "CASCADE", "", "P", "SWAPPED_P", "ID")},
			has:     []string{"SWAPPED_F R ENABLED VALIDATED NOT DEFERRABLE IMMEDIATE CASCADE   P"},
			hasNot:  []string{"SWAPPED_F R ENABLED VALIDATED NOT DEFERRABLE IMMEDIATE NO ACTION   P"},
		},
		"a foreign key of another column": {
			changes: []*dbselectv1.TableChange{drops("SWAPPED_F", ofForeign), refers("SWAPPED_F", "", "", "FAR", "SWAPPED_P", "ID")}, refused: "ORA-02298",
		},
		"a foreign key to another key": {
			changes: []*dbselectv1.TableChange{drops("SWAPPED_F", ofForeign), refers("SWAPPED_F", "", "", "P", "SWAPPED_P", "CODE")}, refused: "ORA-02298",
		},
		"a foreign key turned off": {
			once:    true,
			changes: []*dbselectv1.TableChange{drops("SWAPPED_F", ofForeign), refers("SWAPPED_F", "", "DISABLE", "P", "SWAPPED_P", "ID")},
			has:     []string{"SWAPPED_F R DISABLED NOT VALIDATED NOT DEFERRABLE IMMEDIATE NO ACTION   P"},
			hasNot:  []string{"SWAPPED_F R ENABLED VALIDATED NOT DEFERRABLE IMMEDIATE NO ACTION   P"},
		},
		"a check": {
			changes: []*dbselectv1.TableChange{drops("SWAPPED_C", ofCheck), checks("SWAPPED_C", "n > 1", "")}, refused: "ORA-02293",
		},
		"a check that the rows keep": {
			once:    true,
			changes: []*dbselectv1.TableChange{drops("SWAPPED_C", ofCheck), checks("SWAPPED_C", "n < 'it''s' OR n < 9", "DISABLE")},
			has:     []string{"SWAPPED_C C DISABLED NOT VALIDATED NOT DEFERRABLE IMMEDIATE   n < 'it''s' OR n < 9 N"},
			hasNot:  []string{"SWAPPED_C C ENABLED VALIDATED NOT DEFERRABLE IMMEDIATE   n > 0 N"},
		},
		"an index made unique": {
			changes: []*dbselectv1.TableChange{dropsIndex("SWAPPED_I"), addsIndex("SWAPPED_I", true, "TWO")}, refused: "ORA-01452",
		},
		"an index made unique that is": {
			changes: []*dbselectv1.TableChange{dropsIndex("SWAPPED_PLAIN"), addsIndex("SWAPPED_PLAIN", true, "PLAIN")},
			has:     []string{"index SWAPPED_PLAIN UNIQUE VISIBLE PLAIN"}, hasNot: []string{"index SWAPPED_PLAIN NONUNIQUE VISIBLE PLAIN"},
		},
		"an index on other columns": {
			once:    true,
			changes: []*dbselectv1.TableChange{dropsIndex("SWAPPED_I"), addsIndex("SWAPPED_I", true, "FAR")},
			has:     []string{"index SWAPPED_I UNIQUE VISIBLE FAR"}, hasNot: []string{"index SWAPPED_I NONUNIQUE VISIBLE TWO"},
		},
		"an index made again": {once: true, changes: []*dbselectv1.TableChange{dropsIndex("SWAPPED_I"), addsIndex("SWAPPED_I", false, "TWO")}},
		"a key and the column it was on": {
			changes: []*dbselectv1.TableChange{drops("SWAPPED_LATE", ofUnique),
				dbselectv1.TableChange_builder{RenameColumn: dbselectv1.RenameColumn_builder{Name: proto.String("FAR"), NewName: proto.String("NEAR")}.Build()}.Build(),
				adds("SWAPPED_LATE", ofUnique, "", "ID", "NEAR")},
			has:    []string{"SWAPPED_LATE U ENABLED VALIDATED NOT DEFERRABLE IMMEDIATE  SWAPPED_LATE  ID,NEAR", "index SWAPPED_LATE UNIQUE VISIBLE ID,NEAR"},
			hasNot: []string{"SWAPPED_LATE U ENABLED VALIDATED DEFERRABLE IMMEDIATE  SWAPPED_LATE  N,TWO", "index SWAPPED_LATE NONUNIQUE VISIBLE N,TWO"},
		},
		"two keys that take each other's columns": {
			changes: []*dbselectv1.TableChange{drops("SWAPPED_LATE", ofUnique), drops("SWAPPED_OFF", ofUnique), adds("SWAPPED_LATE", ofUnique, "DISABLE", "TWO", "P"), adds("SWAPPED_OFF", ofUnique, "DISABLE", "N", "TWO")},
			has:     []string{"SWAPPED_LATE U DISABLED NOT VALIDATED NOT DEFERRABLE IMMEDIATE    TWO,P", "SWAPPED_OFF U DISABLED NOT VALIDATED NOT DEFERRABLE IMMEDIATE    N,TWO"},
			hasNot: []string{"SWAPPED_LATE U ENABLED VALIDATED DEFERRABLE IMMEDIATE  SWAPPED_LATE  N,TWO", "index SWAPPED_LATE NONUNIQUE VISIBLE N,TWO",
				"SWAPPED_OFF U DISABLED NOT VALIDATED NOT DEFERRABLE IMMEDIATE    TWO,P"},
		},
	} {
		ways := map[string]func() ([]engine.Statement, error){
			"a schema's changes": func() ([]engine.Statement, error) {
				return engine.PlanSchema(t.Context(), db, "DBSELECT", []*dbselectv1.SchemaChange{
					dbselectv1.SchemaChange_builder{AlterTable: dbselectv1.TableChanges_builder{Name: proto.String("SWAPPED"), Changes: c.changes}.Build()}.Build(),
				})
			},
			"a table's": func() ([]engine.Statement, error) {
				return engine.PlanAlterAround(t.Context(), db, "DBSELECT", "SWAPPED", c.changes, nil)
			},
		}
		if c.once {
			delete(ways, "a table's")
		}
		for way, plan := range ways {
			t.Run(name+", "+way, func(t *testing.T) {
				if c.first != nil || !made {
					enginetest.Try(t, db, undo...)
					enginetest.ExecCommitted(t, db, slices.Concat(setup, c.first)...)
				}
				before := strings.Split(state(), "\n")
				stmts, err := plan()
				if err != nil {
					t.Fatal(err)
				}
				_, err = db.ApplyDDL(t.Context(), stmts)
				after := strings.Split(state(), "\n")
				if c.refused == "" && err != nil || c.refused != "" && (err == nil || !strings.Contains(err.Error(), c.refused)) {
					t.Errorf("the change ended in %v, and not %q:\n%s", err, c.refused, strings.Join(engine.Displays(stmts), "\n"))
				}
				// A refused change is to leave the table as it was.
				made = c.refused != "" && c.first == nil && !t.Failed()
				want := slices.DeleteFunc(before, func(line string) bool { return slices.Contains(c.hasNot, line) })
				want = append(want, c.has...)
				slices.Sort(want)
				slices.Sort(after)
				if !slices.Equal(want, after) {
					made = false
					t.Errorf("the table has\n%s\nand not\n%s\nafter\n%s", strings.Join(after, "\n"), strings.Join(want, "\n"), strings.Join(engine.Displays(stmts), "\n"))
				}
			})
		}
	}
	enginetest.Try(t, db, undo...)
}

// TestKeyReplacedHalfWay takes the table, and then the change's context, between the drop of the old key and the addition
// of the new one.
func TestKeyReplacedHalfWay(t *testing.T) { eachServer(t, testKeyReplacedHalfWay) }

func testKeyReplacedHalfWay(t *testing.T, s server) {
	db := open(t, s)
	// The trigger holds the addition of a key of two columns back, before it asks for the table.
	undo := []string{"DROP TRIGGER halved_slow", "DROP TABLE halved PURGE"}
	t.Cleanup(func() { enginetest.Try(t, db, undo...) })
	key := func() string {
		return read(t, db, "SELECT MAX(c.status || ' ' || (SELECT COUNT(*) FROM user_cons_columns k WHERE k.constraint_name = c.constraint_name)) FROM user_constraints c WHERE c.constraint_name = 'HALVED_PK'")
	}
	for name, c := range map[string]struct {
		during func(t *testing.T, cancel func())
		want   string
	}{
		"another session's write": {want: "ENABLED 2", during: func(t *testing.T, _ func()) {
			tx, err := db.db.BeginTx(context.WithoutCancel(t.Context()), nil)
			if err != nil {
				t.Error(err)
				return
			}
			if _, err := tx.Exec("INSERT INTO halved VALUES (9, 9)"); err != nil {
				t.Error(err)
			}
			time.Sleep(4 * time.Second)
			if err := tx.Rollback(); err != nil {
				t.Error(err)
			}
		}},
		"a cancel": {want: "ENABLED 2", during: func(_ *testing.T, cancel func()) { cancel() }},
	} {
		t.Run(name, func(t *testing.T) {
			enginetest.Try(t, db, undo...)
			enginetest.ExecCommitted(t, db, "CREATE TABLE halved (a NUMBER(5) CONSTRAINT halved_pk PRIMARY KEY, b NUMBER(5) NOT NULL)", "INSERT INTO halved VALUES (1, 1)",
				`CREATE TRIGGER halved_slow BEFORE ALTER ON SCHEMA DECLARE t ora_name_list_t; n PLS_INTEGER := ora_sql_txt(t); s VARCHAR2(4000);
BEGIN FOR i IN 1 .. n LOOP s := s || t(i); END LOOP; IF INSTR(s, 'PRIMARY KEY ("A", "B")') > 0 THEN DBMS_SESSION.SLEEP(3); END IF; END;`)
			stmts, err := engine.PlanAlterAround(t.Context(), db, "DBSELECT", "HALVED", []*dbselectv1.TableChange{drops("HALVED_PK", ofPrimary), adds("HALVED_PK", ofPrimary, "", "A", "B")}, nil)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				_, err := db.ApplyDDL(ctx, stmts)
				done <- err
			}()
			for key() != " 0" && key() != "" {
				select {
				case err := <-done:
					t.Fatalf("the change is over: %v", err)
				default:
				}
			}
			c.during(t, cancel)
			if err := <-done; err != nil {
				t.Errorf("the change ended in %v", err)
			}
			if got := key(); got != c.want {
				t.Errorf("the key is %q, want %q", got, c.want)
			}
		})
	}
}
