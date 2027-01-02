package oracle

import (
	"errors"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// TestMadeAgain: an index, a key, a view, and a trigger that a change makes again keep what Oracle drops with the old
// one, and a trigger stays where the new one is refused.
func TestMadeAgain(t *testing.T) { eachServer(t, testMadeAgain) }

func testMadeAgain(t *testing.T, s server) {
	db := open(t, s)
	drop := []string{"DROP VIEW again_v", "DROP TABLE again_t PURGE", "DROP TABLE again_p PURGE"}
	enginetest.Try(t, db, drop...)
	t.Cleanup(func() { enginetest.Exec(t, db, drop...) })
	enginetest.ExecCommitted(t, db,
		"CREATE TABLE again_t (id NUMBER(10), a NUMBER(10), b VARCHAR2(20), CONSTRAINT again_pk PRIMARY KEY (id, a) USING INDEX COMPRESS 1 INVISIBLE, "+
			"CONSTRAINT again_u UNIQUE (b) DEFERRABLE USING INDEX NOLOGGING ENABLE NOVALIDATE)",
		"CREATE INDEX again_i ON again_t (a, b) COMPRESS 2 INVISIBLE NOLOGGING PARALLEL 2",
		"CREATE INDEX again_low ON again_t (b, a) COMPRESS ADVANCED LOW",
		"CREATE TABLE again_p (id NUMBER(10), a NUMBER(10), b NUMBER(10)) PARTITION BY HASH (id) PARTITIONS 2",
		"CREATE INDEX again_l ON again_p (a) LOCAL",
		"CREATE UNIQUE INDEX again_lu ON again_p (id) LOCAL",
		"CREATE VIEW again_v AS SELECT id, a, b FROM again_t",
		"COMMENT ON TABLE again_v IS 'it''s a view'",
		"COMMENT ON COLUMN again_v.a IS 'it''s a'",
		"COMMENT ON COLUMN again_v.b IS 'gone'",
		"CREATE TRIGGER again_tr BEFORE INSERT ON again_t FOR EACH ROW BEGIN :NEW.b := 'it''s old'; END;",
		"ALTER TRIGGER again_tr DISABLE",
	)
	indexes := func(table string) string {
		return read(t, db, `SELECT LISTAGG(i.index_name || ' ' || (SELECT LISTAGG(c.column_name, ',') WITHIN GROUP (ORDER BY c.column_position) FROM user_ind_columns c WHERE c.index_name = i.index_name)
|| ' ' || i.visibility || ' ' || i.compression || i.prefix_length || ' ' || i.logging || ' ' || TRIM(i.degree) || ' ' || i.partitioned, CHR(10)) WITHIN GROUP (ORDER BY i.index_name) FROM user_indexes i WHERE i.table_name = '`+table+`'`)
	}
	change := func(table string, changes ...*dbselectv1.TableChange) error {
		stmts, err := engine.PlanAlterAround(t.Context(), db, schema, table, changes, nil)
		if err != nil {
			return err
		}
		_, err = db.ApplyDDL(t.Context(), stmts)
		return err
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Error(err)
		}
	}
	equal := func(what, got, want string) {
		t.Helper()
		if got != want {
			t.Errorf("%s:\n%s\nwant\n%s", what, got, want)
		}
	}

	must(change("AGAIN_T", dropsIndex("AGAIN_I"), addsIndex("AGAIN_I", false, "A")))
	must(change("AGAIN_T", dropsIndex("AGAIN_LOW"), addsIndex("AGAIN_LOW", false, "A", "ID")))
	must(change("AGAIN_T", drops("AGAIN_PK", ofPrimary), adds("AGAIN_PK", ofPrimary, "", "ID", "B")))
	must(change("AGAIN_T", drops("AGAIN_U", ofUnique), adds("AGAIN_U", ofUnique, "DEFERRABLE ENABLE NOVALIDATE", "B", "A")))
	equal("the table's indexes", indexes("AGAIN_T"), strings.Join([]string{
		"AGAIN_I A INVISIBLE ENABLED1 NO 2 NO", "AGAIN_LOW A,ID VISIBLE ADVANCED LOW YES 1 NO", "AGAIN_PK ID,B INVISIBLE ENABLED1 YES 1 NO", "AGAIN_U B,A VISIBLE DISABLED NO 1 NO",
	}, "\n"))
	must(change("AGAIN_P", dropsIndex("AGAIN_L"), addsIndex("AGAIN_L", false, "B")))
	// One that refuses a value twice needs the column that divides the table.
	must(change("AGAIN_P", dropsIndex("AGAIN_LU"), addsIndex("AGAIN_LU", true, "ID", "A")))
	equal("the divided table's indexes", indexes("AGAIN_P"), "AGAIN_L B VISIBLE DISABLED  1 YES\nAGAIN_LU ID,A VISIBLE DISABLED  1 YES")
	must(change("AGAIN_P", dropsIndex("AGAIN_LU"), addsIndex("AGAIN_LU", true, "A")))
	equal("an index that cannot be divided", indexes("AGAIN_P"), "AGAIN_L B VISIBLE DISABLED  1 YES\nAGAIN_LU A VISIBLE DISABLED YES 1 NO")

	must(change("AGAIN_V", dbselectv1.TableChange_builder{SetViewQuery: proto.String("SELECT id, a, 1 AS one FROM again_t")}.Build()))
	equal("the view's comments", read(t, db, `SELECT (SELECT comments FROM user_tab_comments WHERE table_name = 'AGAIN_V') || ', ' ||
(SELECT LISTAGG(column_name || ' ' || comments, ', ') WITHIN GROUP (ORDER BY column_name) FROM user_col_comments WHERE table_name = 'AGAIN_V') FROM dual`), "it's a view, A it's a, ID , ONE ")

	trigger := func() string {
		return read(t, db, "SELECT MAX(t.status || ' ' || o.status || ' ' || (SELECT LISTAGG(REGEXP_REPLACE(s.text, '\\s+', ' ')) WITHIN GROUP (ORDER BY s.line) FROM user_source s WHERE s.name = t.trigger_name)) "+
			"FROM user_triggers t JOIN user_objects o ON o.object_name = t.trigger_name WHERE t.trigger_name = 'AGAIN_TR'")
	}
	old := trigger()
	for what, c := range map[string]struct{ definition, refused string }{
		"one that does not compile": {"CREATE TRIGGER again_tr BEFORE INSERT ON again_t FOR EACH ROW BEGIN :NEW.b := missing; END;", "MISSING"},
		"one that Oracle refuses":   {"CREATE TRIGGER again_tr BEFORE INSERT ON again_gone FOR EACH ROW BEGIN NULL; END;", "ORA-00942"},
	} {
		if err := change("AGAIN_T", enginetest.ReplaceTrigger("AGAIN_TR", c.definition)); err == nil || !strings.Contains(err.Error(), c.refused) {
			t.Errorf("%s: err = %v", what, err)
		}
		equal(what, trigger(), old)
	}
	// One that did not compile before stays so too, and nothing is said to be lost.
	enginetest.Try(t, db, "CREATE TRIGGER again_br BEFORE INSERT ON again_t FOR EACH ROW BEGIN :NEW.b := before; END;")
	err := change("AGAIN_T", enginetest.ReplaceTrigger("AGAIN_BR", "CREATE TRIGGER again_br BEFORE INSERT ON again_t FOR EACH ROW BEGIN :NEW.b := after; END;"))
	if left, ok := errors.AsType[*engine.LeftOut](err); err == nil || ok || !strings.Contains(err.Error(), "AFTER") {
		t.Errorf("a trigger that never compiled: %v %v", err, left)
	}
	equal("a trigger that never compiled", read(t, db, "SELECT COUNT(*) FROM user_source WHERE name = 'AGAIN_BR' AND text LIKE '%before;%'"), "1")
	enginetest.Exec(t, db, "DROP TRIGGER again_br")
	must(change("AGAIN_T", enginetest.ReplaceTrigger("AGAIN_TR", "CREATE TRIGGER again_tr BEFORE INSERT ON again_t FOR EACH ROW BEGIN :NEW.b := 'it''s new'; END;")))
	if got := trigger(); !strings.Contains(got, "ENABLED VALID") || !strings.Contains(got, "it''s new") {
		t.Errorf("the new trigger is %s", got)
	}
}
