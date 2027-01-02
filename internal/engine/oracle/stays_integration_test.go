package oracle

import (
	"slices"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// staysSQL is what the dictionary has of the test's tables and views, a line each.
const staysSQL = `SELECT x FROM (
SELECT 'constraint ' || c.table_name || ' ' || c.constraint_name || ' ' || c.status || ' ' || c.rely || ' ' || c.r_constraint_name || ' ' || c.delete_rule || ' ' ||
  (SELECT LISTAGG(k.column_name, ',') WITHIN GROUP (ORDER BY k.position) FROM user_cons_columns k WHERE k.constraint_name = c.constraint_name) x
FROM user_constraints c WHERE c.table_name LIKE 'STAYS%' AND c.generated = 'USER NAME'
UNION ALL SELECT 'index ' || i.table_name || ' ' || i.index_name || ' ' || i.index_type || ' ' || i.uniqueness || ' ' || i.visibility || ' ' || i.compression FROM user_indexes i WHERE i.table_name LIKE 'STAYS%' AND i.index_name LIKE 'STAYS%'
UNION ALL SELECT 'trigger ' || t.table_name || ' ' || t.trigger_name || ' ' || t.status || ' ' || o.status || ' ' || REGEXP_REPLACE(t.description, '\s+$') FROM user_triggers t JOIN user_objects o ON o.object_name = t.trigger_name AND o.object_type = 'TRIGGER' WHERE t.trigger_name LIKE 'STAYS%'
UNION ALL SELECT 'comment ' || m.table_name || ' ' || m.column_name || ' ' || m.comments FROM user_col_comments m WHERE m.table_name LIKE 'STAYS%' AND m.comments IS NOT NULL
UNION ALL SELECT 'comment ' || m.table_name || ' ' || m.comments FROM user_tab_comments m WHERE m.table_name LIKE 'STAYS%' AND m.comments IS NOT NULL
UNION ALL SELECT 'view ' || v.view_name || ' ' || v.text_vc FROM user_views v WHERE v.view_name LIKE 'STAYS%'
) ORDER BY x`

// TestStays: a change of a trigger, an index, a key, or a view that is refused leaves all there was, and one that goes
// through loses nothing else. What is made again is one statement, which no cancel cuts.
func TestStays(t *testing.T) { eachServer(t, testStays) }

func testStays(t *testing.T, s server) {
	db := open(t, s)
	drop := []string{"DROP VIEW stays_v", "DROP VIEW stays_k", "DROP VIEW stays_b", "DROP TABLE stays_t PURGE", "DROP TABLE stays_p CASCADE CONSTRAINTS PURGE"}
	setup := []string{
		"CREATE TABLE stays_p (id NUMBER(10) CONSTRAINT stays_p_pk PRIMARY KEY, code NUMBER(10) NOT NULL CONSTRAINT stays_p_u UNIQUE, other NUMBER(10) NOT NULL)",
		"INSERT INTO stays_p SELECT LEVEL, LEVEL + 10, LEVEL FROM dual CONNECT BY LEVEL <= 3",
		"CREATE TABLE stays_t (id NUMBER(10), p NUMBER(10) CONSTRAINT stays_t_f REFERENCES stays_p (id) ON DELETE CASCADE, a NUMBER(10), b VARCHAR2(20))",
		"INSERT INTO stays_t VALUES (1, 1, 1, 'b')",
		"CREATE INDEX stays_i ON stays_t (a, b) COMPRESS 1 INVISIBLE", "CREATE INDEX stays_d ON stays_t (id, a DESC)", "CREATE INDEX stays_taken ON stays_p (other)",
		"CREATE TRIGGER stays_tr BEFORE INSERT ON stays_t FOR EACH ROW BEGIN :NEW.b := 'a'; END;",
		"CREATE TRIGGER stays_tr2 BEFORE INSERT ON stays_t FOR EACH ROW BEGIN :NEW.b := 'b'; END;",
		"CREATE TRIGGER stays_p_tr BEFORE INSERT ON stays_p FOR EACH ROW BEGIN NULL; END;",
		"CREATE VIEW stays_v AS SELECT id, a, b FROM stays_t", "COMMENT ON TABLE stays_v IS 'it''s the view'", "COMMENT ON COLUMN stays_v.b IS 'it''s b'",
		"CREATE TRIGGER stays_v_tr INSTEAD OF INSERT ON stays_v FOR EACH ROW BEGIN INSERT INTO stays_t (id, b) VALUES (:NEW.id, :NEW.b); END;", "ALTER TRIGGER stays_v_tr DISABLE",
		"CREATE TRIGGER stays_v_tr2 INSTEAD OF DELETE ON stays_v FOR EACH ROW BEGIN DELETE FROM stays_t WHERE id = :OLD.id; END;",
		"CREATE VIEW stays_k (id, a CONSTRAINT stays_k_u UNIQUE RELY DISABLE NOVALIDATE, CONSTRAINT stays_k_pk PRIMARY KEY (id) RELY DISABLE NOVALIDATE) AS SELECT id, a FROM stays_t",
		"CREATE VIEW stays_b AS SELECT id, a FROM stays_t", "CREATE TRIGGER stays_b_tr INSTEAD OF INSERT ON stays_b FOR EACH ROW BEGIN missing; END;",
	}
	view := func(query string) *dbselectv1.TableChange {
		return dbselectv1.TableChange_builder{SetViewQuery: new(query)}.Build()
	}
	trigger := func(definition string) *dbselectv1.TableChange {
		return dbselectv1.TableChange_builder{AddTrigger: new(definition)}.Build()
	}
	off := func(name string) *dbselectv1.TableChange {
		return dbselectv1.TableChange_builder{SetTriggerEnabled: dbselectv1.TriggerEnabled_builder{Name: new(name), Enabled: new(false)}.Build()}.Build()
	}
	long := "/* " + strings.Repeat("it's long ", 4000) + "*/ "
	cases := map[string]struct {
		relation string
		changes  []*dbselectv1.TableChange
		// refused is in the refusal, which changes nothing. Else gone and made are the lines that differ after.
		refused    string
		gone, made []string
	}{
		"a trigger given another's name":                     {"STAYS_T", []*dbselectv1.TableChange{enginetest.ReplaceTrigger("STAYS_TR", "CREATE TRIGGER stays_tr2 BEFORE INSERT ON stays_t FOR EACH ROW BEGIN NULL; END;")}, "a trigger DBSELECT.STAYS_TR2 already", nil, nil},
		"a trigger that replaces another":                    {"STAYS_T", []*dbselectv1.TableChange{enginetest.ReplaceTrigger("STAYS_TR", "CREATE OR REPLACE TRIGGER stays_tr2 BEFORE INSERT ON stays_t FOR EACH ROW BEGIN NULL; END;")}, "a trigger DBSELECT.STAYS_TR2 already", nil, nil},
		"a trigger given another table's":                    {"STAYS_T", []*dbselectv1.TableChange{enginetest.ReplaceTrigger("STAYS_TR", "CREATE OR REPLACE TRIGGER stays_p_tr BEFORE INSERT ON stays_t FOR EACH ROW BEGIN NULL; END;")}, "a trigger DBSELECT.STAYS_P_TR already", nil, nil},
		"a new trigger in one's place that does not compile": {"STAYS_T", []*dbselectv1.TableChange{trigger("CREATE OR REPLACE TRIGGER stays_tr BEFORE INSERT ON stays_t FOR EACH ROW BEGIN missing; END;")}, "MISSING", nil, nil},
		"a long trigger that does not compile":               {"STAYS_T", []*dbselectv1.TableChange{enginetest.ReplaceTrigger("STAYS_TR", "CREATE TRIGGER stays_tr BEFORE INSERT ON stays_t FOR EACH ROW BEGIN "+long+"missing; END;")}, "MISSING", nil, nil},
		"a trigger renamed, and off": {"STAYS_T", []*dbselectv1.TableChange{enginetest.ReplaceTrigger("STAYS_TR", "CREATE TRIGGER stays_n BEFORE INSERT ON stays_t FOR EACH ROW BEGIN NULL; END;"), off("STAYS_N")}, "",
			[]string{"trigger STAYS_T STAYS_TR ENABLED VALID"}, []string{"trigger STAYS_T STAYS_N DISABLED VALID"}},
		"a trigger renamed, and off by its old name": {"STAYS_T", []*dbselectv1.TableChange{enginetest.ReplaceTrigger("STAYS_TR", "CREATE TRIGGER stays_n BEFORE INSERT ON stays_t FOR EACH ROW BEGIN NULL; END;"), off("STAYS_TR")}, "",
			[]string{"trigger STAYS_T STAYS_TR ENABLED VALID"}, []string{"trigger STAYS_T STAYS_N DISABLED VALID"}},
		"an index given a name that is taken": {"STAYS_T", []*dbselectv1.TableChange{dropsIndex("STAYS_I"), addsIndex("STAYS_TAKEN", false, "A", "B")}, "ORA-00955", nil, nil},
		"an index renamed": {"STAYS_T", []*dbselectv1.TableChange{dropsIndex("STAYS_I"), addsIndex("STAYS_N", false, "A", "B")}, "",
			[]string{"index STAYS_T STAYS_I NORMAL NONUNIQUE INVISIBLE ENABLED"}, []string{"index STAYS_T STAYS_N NORMAL NONUNIQUE INVISIBLE ENABLED"}},
		"a descending index renamed": {"STAYS_T", []*dbselectv1.TableChange{dropsIndex("STAYS_D"), dbselectv1.TableChange_builder{AddIndex: dbselectv1.IndexSpec_builder{
			Name: new("STAYS_N"), Columns: []string{"ID", "A"}, Descending: []string{"A"}}.Build()}.Build()}, "",
			[]string{"index STAYS_T STAYS_D FUNCTION-BASED NORMAL NONUNIQUE VISIBLE DISABLED"}, []string{"index STAYS_T STAYS_N FUNCTION-BASED NORMAL NONUNIQUE VISIBLE DISABLED"}},
		"a view without a column of its trigger": {"STAYS_V", []*dbselectv1.TableChange{view("SELECT id, a FROM stays_t")}, "trigger STAYS_V_TR does not compile", nil, nil},
		"a view's query that Oracle refuses":     {"STAYS_V", []*dbselectv1.TableChange{view("SELECT id, a, b FROM stays_gone")}, "ORA-00942", nil, nil},
		"a view":                                 {"STAYS_V", []*dbselectv1.TableChange{view("SELECT id, a, b FROM stays_t WHERE id > 0")}, "", []string{"view STAYS_V SELECT id, a, b FROM stays_t"}, []string{"view STAYS_V SELECT id, a, b FROM stays_t WHERE id > 0"}},
		"a view and its triggers": {"STAYS_V", []*dbselectv1.TableChange{
			enginetest.ReplaceTrigger("STAYS_V_TR", "CREATE TRIGGER stays_v_tr INSTEAD OF INSERT ON stays_v FOR EACH ROW BEGIN INSERT INTO stays_t (id, b) VALUES (:NEW.id, :NEW.c); END;"),
			dbselectv1.TableChange_builder{DropTrigger: new("STAYS_V_TR2")}.Build(),
			trigger("CREATE TRIGGER stays_v_tr3 INSTEAD OF UPDATE ON stays_v FOR EACH ROW BEGIN NULL; END;"), view("SELECT id, a, b AS c FROM stays_t")}, "",
			[]string{"comment STAYS_V B it's b", "trigger STAYS_V STAYS_V_TR DISABLED VALID", "trigger STAYS_V STAYS_V_TR2 ENABLED VALID", "view STAYS_V SELECT id, a, b FROM stays_t"},
			[]string{"trigger STAYS_V STAYS_V_TR ENABLED VALID", "trigger STAYS_V STAYS_V_TR3 ENABLED VALID", "view STAYS_V SELECT id, a, b AS c FROM stays_t"}},
		"a view with keys":                    {"STAYS_K", []*dbselectv1.TableChange{view("SELECT id, a FROM stays_t WHERE id > 0")}, "", []string{"view STAYS_K SELECT id, a FROM stays_t"}, []string{"view STAYS_K SELECT id, a FROM stays_t WHERE id > 0"}},
		"a view whose trigger never compiled": {"STAYS_B", []*dbselectv1.TableChange{view("SELECT id, a FROM stays_t WHERE id > 0")}, "", []string{"view STAYS_B SELECT id, a FROM stays_t"}, []string{"view STAYS_B SELECT id, a FROM stays_t WHERE id > 0"}},
	}
	t.Cleanup(func() { enginetest.Try(t, db, drop...) })
	// before is nil once a change has gone through.
	var before []string
	for name, c := range cases {
		for way, plan := range map[string]func() ([]engine.Statement, error){
			"alone": func() ([]engine.Statement, error) {
				return engine.PlanAlterAround(t.Context(), db, schema, c.relation, c.changes, nil)
			},
			"compare": func() ([]engine.Statement, error) {
				return engine.PlanSchema(t.Context(), db, schema, []*dbselectv1.SchemaChange{dbselectv1.SchemaChange_builder{
					AlterTable: dbselectv1.TableChanges_builder{Name: new(c.relation), Changes: c.changes}.Build()}.Build()})
			},
		} {
			t.Run(name+", "+way, func(t *testing.T) {
				if before == nil {
					enginetest.Try(t, db, drop...)
					enginetest.ExecCommitted(t, db, setup...)
					before = stays(t, db)
				}
				stmts, err := plan()
				if err != nil {
					t.Fatal(err)
				}
				_, err = db.ApplyDDL(t.Context(), stmts)
				after := stays(t, db)
				if c.refused == "" && err != nil || c.refused != "" && (err == nil || !strings.Contains(err.Error(), c.refused)) {
					t.Errorf("the change: %v", err)
				}
				begins(t, "gone", missing(before, after), c.gone)
				begins(t, "made", missing(after, before), c.made)
				if !slices.Equal(before, after) {
					before = nil
				}
			})
		}
	}
}

func stays(t *testing.T, db *DB) []string {
	t.Helper()
	rows, err := db.db.QueryContext(t.Context(), staysSQL)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		out = append(out, line)
	}
	if rows.Err() != nil {
		t.Fatal(rows.Err())
	}
	return out
}

// missing are the lines of some that are not among others.
func missing(some, others []string) []string {
	return slices.DeleteFunc(slices.Clone(some), func(line string) bool { return slices.Contains(others, line) })
}

func begins(t *testing.T, what string, got, want []string) {
	t.Helper()
	if !slices.EqualFunc(got, want, strings.HasPrefix) {
		t.Errorf("%s: %q, want %q", what, got, want)
	}
}

// TestHeldKeyStays: a key that changes with the foreign key that holds it in a compare is one change: where the key or
// the foreign key is refused, both are as they were.
func TestHeldKeyStays(t *testing.T) {
	eachServer(t, func(t *testing.T, s server) {
		db := open(t, s)
		drop := []string{"DROP TABLE staysheld_t PURGE", "DROP TABLE staysheld_p PURGE"}
		setup := []string{
			"CREATE TABLE staysheld_p (id NUMBER(10) CONSTRAINT staysheld_pk PRIMARY KEY, code NUMBER(10) NOT NULL CONSTRAINT staysheld_u UNIQUE, other NUMBER(10) NOT NULL, far NUMBER(10) NOT NULL)",
			"INSERT INTO staysheld_p SELECT LEVEL, LEVEL, LEVEL, LEVEL + 10 FROM dual CONNECT BY LEVEL <= 3",
			"CREATE TABLE staysheld_t (id NUMBER(10), p NUMBER(10) CONSTRAINT staysheld_f REFERENCES staysheld_p (id) ON DELETE CASCADE, self NUMBER(10) CONSTRAINT staysheld_f2 REFERENCES staysheld_p (id))",
			"INSERT INTO staysheld_t VALUES (1, 1, NULL)",
		}
		enginetest.Try(t, db, drop...)
		t.Cleanup(func() { enginetest.Try(t, db, drop...) })
		for name, c := range map[string]struct{ column, foreign, refused string }{
			"rows that do not fit the foreign key": {"FAR", "STAYSHELD_F", "do not fit the foreign key (P)"},
			"a key that Oracle refuses":            {"CODE", "STAYSHELD_F", "ORA-02261"},
			"a foreign key that Oracle refuses":    {"OTHER", "STAYSHELD_U", "ORA-02264"},
			"both":                                 {"OTHER", "STAYSHELD_N", ""},
		} {
			t.Run(name, func(t *testing.T) {
				enginetest.Try(t, db, drop...)
				enginetest.ExecCommitted(t, db, setup...)
				before := stays(t, db)
				table := func(name string, changes ...*dbselectv1.TableChange) *dbselectv1.SchemaChange {
					return dbselectv1.SchemaChange_builder{AlterTable: dbselectv1.TableChanges_builder{Name: new(name), Changes: changes}.Build()}.Build()
				}
				stmts, err := engine.PlanSchema(t.Context(), db, schema, []*dbselectv1.SchemaChange{
					table("STAYSHELD_P", drops("STAYSHELD_PK", ofPrimary), adds("STAYSHELD_PK", ofPrimary, "", c.column)),
					table("STAYSHELD_T", drops("STAYSHELD_F", ofForeign), refers(c.foreign, "CASCADE", "", "P", "STAYSHELD_P", c.column),
						drops("STAYSHELD_F2", ofForeign), refers("STAYSHELD_F2", "", "", "SELF", "STAYSHELD_P", c.column)),
				})
				if err != nil {
					t.Fatal(err)
				}
				for _, st := range stmts {
					if !st.Checks && !st.Uncut {
						t.Errorf("a cancel cuts %s", st.SQL)
					}
				}
				_, err = db.ApplyDDL(t.Context(), stmts)
				if c.refused == "" && err != nil || c.refused != "" && (err == nil || !strings.Contains(err.Error(), c.refused)) {
					t.Errorf("the change: %v", err)
				}
				after := stays(t, db)
				if c.refused != "" {
					begins(t, "gone", missing(before, after), nil)
					begins(t, "made", missing(after, before), nil)
					return
				}
				begins(t, "made", missing(after, before), []string{"constraint STAYSHELD_P STAYSHELD_PK ENABLED    OTHER", "constraint STAYSHELD_T STAYSHELD_N ENABLED  STAYSHELD_PK CASCADE P"})
			})
		}
	})
}

// TestViewDefinition: a view's definition names its columns where its query gives them other names, or one is invisible.
func TestViewDefinition(t *testing.T) {
	eachServer(t, func(t *testing.T, s server) {
		db := open(t, s)
		enginetest.Exec(t, db, "CREATE OR REPLACE VIEW defined_v (one, two INVISIBLE) AS SELECT 1 AS a, 2 AS b FROM dual")
		t.Cleanup(func() { enginetest.Exec(t, db, "DROP VIEW defined_v") })
		r, err := db.Relation(t.Context(), schema, "DEFINED_V")
		if want := `CREATE VIEW "DBSELECT"."DEFINED_V" ("ONE", "TWO" INVISIBLE) AS` + "\nSELECT 1 AS a, 2 AS b FROM dual"; err != nil || r.GetDefinition() != want {
			t.Errorf("the view is defined by %s, %v", r.GetDefinition(), err)
		}
	})
}
