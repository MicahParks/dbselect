package oracle

import (
	"database/sql"
	"errors"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
	"github.com/MicahParks/dbselect/internal/undo"
)

const far = "DBSELECT_FAR_TEST"

// openFar opens the database as a user whose logon trigger sets a far time zone, another calendar, and text compared
// without its case. The user is dropped when the test ends.
func openFar(t *testing.T, s server) *DB {
	t.Helper()
	admin := enginetest.OpenURL(t, Driver{}, enginetest.As(t, s.url(), "system", "dbselect-sys"))
	drop := "DROP USER " + far + " CASCADE"
	enginetest.Try(t, admin, drop)
	enginetest.Exec(t, admin, "CREATE USER "+far+` IDENTIFIED BY "`+enginetest.LoginPassword+`" QUOTA UNLIMITED ON users DEFAULT TABLESPACE users`,
		"GRANT CREATE SESSION, CREATE TABLE, CREATE TRIGGER, CREATE PROCEDURE, ALTER SESSION TO "+far,
		"CREATE TRIGGER "+far+".far_session AFTER LOGON ON "+far+".SCHEMA BEGIN EXECUTE IMMEDIATE "+
			"'ALTER SESSION SET TIME_ZONE = ''Asia/Tokyo'' NLS_CALENDAR = ''THAI BUDDHA'' NLS_COMP = LINGUISTIC NLS_SORT = BINARY_CI NLS_NUMERIC_CHARACTERS = '',.'''; END;")
	db := enginetest.OpenURL(t, Driver{}, enginetest.As(t, s.url(), far, enginetest.LoginPassword)).(*DB)
	t.Cleanup(func() {
		db.Close()
		enginetest.Exec(t, admin, drop)
	})
	return db
}

func read(t *testing.T, db *DB, query string) string {
	t.Helper()
	var out sql.NullString
	if err := db.db.QueryRowContext(t.Context(), query).Scan(&out); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return out.String
}

// applied plans the changes of a table of the far user's and applies them, as the service does.
func applied(t *testing.T, db *DB, name string, c engine.Changes) error {
	t.Helper()
	stmts, err := db.Plan(t.Context(), far, name, c)
	if err != nil {
		return err
	}
	return db.Apply(t.Context(), stmts)
}

func inserted(pairs ...string) engine.Changes {
	var values []*dbselectv1.CellChange
	for i := 0; i < len(pairs); i += 2 {
		values = append(values, dbselectv1.CellChange_builder{Column: proto.String(pairs[i]), Value: cell(pairs[i+1])}.Build())
	}
	return engine.Changes{Inserts: []*dbselectv1.NewRow{dbselectv1.NewRow_builder{Values: values}.Build()}}
}

func TestFarSession(t *testing.T) {
	eachServer(t, testFarSession)
}

func testFarSession(t *testing.T, s server) {
	db := openFar(t, s)
	if got := read(t, db, "SELECT SESSIONTIMEZONE || ' ' || (SELECT value FROM nls_session_parameters WHERE parameter = 'NLS_COMP') FROM dual"); got != "Asia/Tokyo LINGUISTIC" {
		t.Fatalf("the session is in %s", got)
	}
	enginetest.ExecCommitted(t, db,
		"CREATE TABLE moments (at TIMESTAMP(6) WITH LOCAL TIME ZONE PRIMARY KEY, zoned TIMESTAMP(6) WITH TIME ZONE, d DATE, label VARCHAR2(20))",
		"INSERT INTO moments VALUES (TIMESTAMP '2026-07-04 12:00:00 +00:00', TIMESTAMP '2026-07-04 12:00:00 -05:00', DATE '2026-07-04', 'first')",
		"INSERT INTO moments VALUES (TIMESTAMP '2026-07-04 03:00:00 +00:00', TIMESTAMP '2026-07-04 03:00:00 +05:30', DATE '2026-07-04', 'nine hours before')",
		"INSERT INTO moments VALUES (TIMESTAMP '2026-07-03 20:00:00 +00:00', NULL, NULL, 'the day before')",
	)
	rows, _, err := db.Rows(t.Context(), engine.RowsParams{Schema: far, Name: "MOMENTS", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	var first []*dbselectv1.Cell
	for _, r := range rows.GetRows() {
		if r.GetCells()[3].GetText() == "first" {
			first = r.GetCells()
		}
	}
	if first == nil || first[0].GetText() != "2026-07-04 12:00:00 +00:00" || first[1].GetText() != "2026-07-04 12:00:00.0 -05:00" {
		t.Fatalf("the row is shown as %v", first)
	}

	if err := applied(t, db, "MOMENTS", engine.Changes{Updates: []*dbselectv1.RowUpdate{dbselectv1.RowUpdate_builder{
		Key: dbselectv1.RowKey_builder{Cells: first[:1]}.Build(),
		Changes: []*dbselectv1.CellChange{
			dbselectv1.CellChange_builder{Column: proto.String("ZONED"), Value: first[1]}.Build(),
			dbselectv1.CellChange_builder{Column: proto.String("LABEL"), Value: cell("edited")}.Build(),
		},
	}.Build()}}); err != nil {
		t.Fatal(err)
	}
	if err := applied(t, db, "MOMENTS", inserted("AT", "2026-08-01 00:30:00 +00:00", "ZONED", "2026-08-01 00:30:00 -03:30", "D", "2026-08-01 00:30:00", "LABEL", "inserted")); err != nil {
		t.Fatal(err)
	}
	load, err := db.BeginImport(t.Context(), far, "MOMENTS", []string{"AT", "ZONED", "LABEL"})
	if err != nil {
		t.Fatal(err)
	}
	if err := load.Insert(t.Context(), []*dbselectv1.Row{
		dbselectv1.Row_builder{Cells: []*dbselectv1.Cell{cell("2026-09-01 06:00:00"), cell("2026-09-01 06:00:00-05:00"), cell("imported")}}.Build(),
		dbselectv1.Row_builder{Cells: []*dbselectv1.Cell{cell("2026-09-02T06:00:00Z"), cell("2026-09-02T06:00:00-05:00"), cell("imported too")}}.Build(),
	}); err != nil {
		t.Fatal(err)
	}
	if err := load.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	for label, want := range map[string]string{
		"edited":            "2026-07-04 12:00:00 | 2026-07-04 12:00:00 -05:00",
		"nine hours before": "2026-07-04 03:00:00 | 2026-07-04 03:00:00 +05:30",
		"inserted":          "2026-08-01 00:30:00 | 2026-08-01 00:30:00 -03:30",
		"imported":          "2026-09-01 06:00:00 | 2026-09-01 06:00:00 -05:00",
		"imported too":      "2026-09-02 06:00:00 | 2026-09-02 06:00:00 -05:00",
	} {
		got := read(t, db, "SELECT MAX(TO_CHAR(SYS_EXTRACT_UTC(at), 'YYYY-MM-DD HH24:MI:SS') || ' | ' || TO_CHAR(zoned, 'YYYY-MM-DD HH24:MI:SS TZR')) FROM moments WHERE label = "+engine.Literal(label))
		if got != want {
			t.Errorf("the row %s holds %s, want %s", label, got, want)
		}
	}
	if got := read(t, db, "SELECT TO_CHAR(d, 'YYYY', 'NLS_CALENDAR=GREGORIAN') FROM moments WHERE label = 'inserted'"); got != "2026" {
		t.Errorf("the insert wrote the year %s", got)
	}

	day := dbselectv1.DateRange_builder{From: proto.String("2026-07-04"), To: proto.String("2026-07-04")}.Build()
	for name, f := range map[string]struct {
		filter *dbselectv1.ColumnFilter
		want   uint64
	}{
		"equals":      {dbselectv1.ColumnFilter_builder{Column: proto.String("AT"), Equals: proto.String(first[0].GetText())}.Build(), 1},
		"equals, TZ":  {dbselectv1.ColumnFilter_builder{Column: proto.String("ZONED"), Equals: proto.String(first[1].GetText())}.Build(), 1},
		"a day":       {dbselectv1.ColumnFilter_builder{Column: proto.String("AT"), DateRange: day}.Build(), 2},
		"a day of TZ": {dbselectv1.ColumnFilter_builder{Column: proto.String("ZONED"), DateRange: day}.Build(), 1},
	} {
		if n, err := db.Count(t.Context(), far, "MOMENTS", []*dbselectv1.ColumnFilter{f.filter}, ""); err != nil || n != f.want {
			t.Errorf("the filter %s finds %d rows, %v, want %d", name, n, err, f.want)
		}
	}
	if err := applied(t, db, "MOMENTS", engine.Changes{Deletes: []*dbselectv1.RowKey{dbselectv1.RowKey_builder{Cells: first[:1]}.Build()}}); err != nil {
		t.Fatal(err)
	}
	if got := read(t, db, "SELECT COUNT(CASE label WHEN 'edited' THEN 1 END) || ' ' || COUNT(*) FROM moments"); got != "0 5" {
		t.Errorf("after the delete the counts are %s", got)
	}
	enginetest.ExecCommitted(t, db, "CREATE TABLE cased (code VARCHAR2(5) PRIMARY KEY)", "INSERT INTO cased VALUES ('a')", "INSERT INTO cased VALUES ('A')")
	cased := engine.Changes{Deletes: []*dbselectv1.RowKey{key("a")}}
	stmts, err := db.Plan(t.Context(), far, "CASED", cased)
	if err != nil {
		t.Fatal(err)
	}
	// The session finds both rows by either key, so the commit is refused whole.
	if _, err := undo.Apply(t.Context(), db, far, "CASED", cased, stmts, nil); err == nil || !strings.Contains(err.Error(), "matched 2 rows") {
		t.Errorf("deleting a says %v", err)
	}
	if got := read(t, db, "SELECT COUNT(*) FROM cased"); got != "2" {
		t.Errorf("%s rows are left", got)
	}
	enginetest.ExecCommitted(t, db, "CREATE PROCEDURE same_moment (lo IN OUT TIMESTAMP WITH LOCAL TIME ZONE, tz IN OUT TIMESTAMP WITH TIME ZONE) IS BEGIN NULL; END;")
	ran := enginetest.MustCall(t, db, enginetest.RoutineByID(t, db, far, "SAME_MOMENT"), map[int]string{0: "2026-07-04 12:00:00 +00:00", 1: "2026-07-04 12:00:00 -05:00"})
	if ran.Outputs["LO"] != "2026-07-04 12:00:00 +00:00" || ran.Outputs["TZ"] != "2026-07-04 12:00:00.0 -05:00" {
		t.Errorf("a routine was given other moments: %q", ran.Outputs)
	}
	var kept *engine.ValueError
	if err := applied(t, db, "MOMENTS", inserted("AT", "2026-08-02 00:30:00", "ZONED", "2026-08-02 00:30:00")); !errors.As(err, &kept) || kept.Column != "ZONED" {
		t.Errorf("a time without a zone says %v", err)
	}
}

func TestUndoRegions(t *testing.T) {
	eachServer(t, testUndoRegions)
}

func testUndoRegions(t *testing.T, s server) {
	db := openFar(t, s)
	at := func(text string) string {
		return "TO_TIMESTAMP_TZ('" + text + "', 'YYYY-MM-DD HH24:MI:SS.FF TZR TZD')"
	}
	enginetest.ExecCommitted(t, db,
		"CREATE TABLE meets (id NUMBER(9) PRIMARY KEY, starts TIMESTAMP(3) WITH TIME ZONE)",
		"INSERT INTO meets VALUES (1, "+at("2026-01-15 09:00:00.0 America/New_York")+")",
		"INSERT INTO meets VALUES (2, "+at("2026-11-01 01:30:00.5 America/New_York EDT")+")",
		"INSERT INTO meets VALUES (3, "+at("2026-11-01 01:30:00.5 America/New_York EST")+")",
		"INSERT INTO meets VALUES (4, "+at("2026-01-15 09:00:00.0 -05:00")+")",
		"INSERT INTO meets VALUES (5, FROM_TZ(TIMESTAMP '2026-04-04 14:45:00', 'UTC') AT TIME ZONE 'Australia/Lord_Howe')",
	)
	const content = "SELECT LISTAGG(id || ' ' || TO_CHAR(starts, 'YYYY-MM-DD HH24:MI:SS.FF TZR TZD'), ', ') WITHIN GROUP (ORDER BY id) FROM meets"
	before := read(t, db, content)
	id := func(n string) *dbselectv1.RowKey {
		return dbselectv1.RowKey_builder{Cells: []*dbselectv1.Cell{cell(n)}}.Build()
	}
	update := func(n string) *dbselectv1.RowUpdate {
		return dbselectv1.RowUpdate_builder{Key: id(n), Changes: []*dbselectv1.CellChange{
			dbselectv1.CellChange_builder{Column: proto.String("STARTS"), Value: cell("2026-02-01 08:00:00 Europe/Paris")}.Build(),
		}}.Build()
	}
	c := engine.Changes{Deletes: []*dbselectv1.RowKey{id("1"), id("2")}, Updates: []*dbselectv1.RowUpdate{update("3"), update("4"), update("5")}}
	stmts, err := db.Plan(t.Context(), far, "MEETS", c)
	if err != nil {
		t.Fatal(err)
	}
	done, err := undo.Apply(t.Context(), db, far, "MEETS", c, stmts, nil)
	if err != nil {
		t.Fatal(err)
	}
	staged, _, err := undo.Stage(t.Context(), db, done)
	if err != nil {
		t.Fatal(err)
	}
	var backs []undo.Back
	for _, r := range staged {
		backs = append(backs, undo.Back{Commit: done, Row: r.Row})
	}
	if len(backs) != 4 {
		t.Errorf("%d rows can be undone: %+v", len(backs), done.Rows)
	}
	if last := done.Rows[len(done.Rows)-1]; !strings.Contains(last.Why, "cannot write back, in STARTS") {
		t.Errorf("the undo of an hour twice in a zone of numbers says %q", last.Why)
	}
	if _, err := undo.Apply(t.Context(), db, far, "MEETS", engine.Changes{}, nil, backs); err != nil {
		t.Fatal(err)
	}
	after := read(t, db, content)
	cut := func(s string) string { return s[:strings.Index(s, ", 5 ")] }
	if cut(after) != cut(before) {
		t.Errorf("after the undo the rows are\n%s\nwant\n%s", after, before)
	}
}

// TestUndoLocal commits an edit of a column WITH LOCAL TIME ZONE as the app does, and puts it back.
func TestUndoLocal(t *testing.T) {
	eachServer(t, func(t *testing.T, s server) {
		db := openFar(t, s)
		enginetest.ExecCommitted(t, db,
			"CREATE TABLE held (id NUMBER(9) PRIMARY KEY, at TIMESTAMP(3) WITH LOCAL TIME ZONE, other TIMESTAMP(3) WITH LOCAL TIME ZONE)",
			"INSERT INTO held VALUES (1, TIMESTAMP '2026-07-04 12:00:00 +00:00', TIMESTAMP '2026-07-04 13:00:00 +00:00')",
			"INSERT INTO held VALUES (2, TIMESTAMP '2026-07-04 03:00:00 +00:00', NULL)")
		const content = "SELECT LISTAGG(TO_CHAR(SYS_EXTRACT_UTC(at), 'DD HH24:MI') || ' ' || TO_CHAR(SYS_EXTRACT_UTC(other), 'DD HH24:MI'), ', ') WITHIN GROUP (ORDER BY at) FROM held"
		c := engine.Changes{Updates: []*dbselectv1.RowUpdate{dbselectv1.RowUpdate_builder{
			Key: key("1"),
			Changes: []*dbselectv1.CellChange{
				change("AT", cell("2026-07-05 12:00:00 +00:00")), change("OTHER", cell("2026-07-05 13:00:00 -01:00")),
			},
		}.Build()}}
		stmts, err := db.Plan(t.Context(), far, "HELD", c)
		if err != nil {
			t.Fatal(err)
		}
		done, err := undo.Apply(t.Context(), db, far, "HELD", c, stmts, nil)
		if err != nil {
			t.Fatal(err)
		}
		if got := read(t, db, content); got != "04 03:00 , 05 12:00 05 14:00" {
			t.Errorf("after the commit the rows are %s", got)
		}
		if len(done.Rows) != 1 {
			t.Fatalf("no row can be undone: %s", done.Why)
		}
		staged, _, err := undo.Stage(t.Context(), db, done)
		if err != nil || len(staged) != 1 {
			t.Fatalf("%d rows are staged, %v", len(staged), err)
		}
		if _, err := undo.Apply(t.Context(), db, far, "HELD", engine.Changes{}, nil, []undo.Back{{Commit: done, Row: staged[0].Row}}); err != nil {
			t.Fatal(err)
		}
		if got := read(t, db, content); got != "04 03:00 , 04 12:00 04 13:00" {
			t.Errorf("after the undo the rows are %s", got)
		}
	})
}

// TestShownReadsBack: a zoned value pasted from the grid into a query tab is the value again, or is refused.
func TestShownReadsBack(t *testing.T) {
	eachServer(t, func(t *testing.T, s server) {
		db := open(t, s)
		for _, at := range []string{"2026-07-04 12:00:00 -05:00", "2026-07-04 12:00:00.5 -05:00", "2026-07-04 12:00:00 +05:00", "2026-07-04 12:00:00 America/New_York"} {
			result, err := db.ReadAll(t.Context(), db.db, "SELECT TIMESTAMP '"+at+"' AS v FROM dual")
			if err != nil {
				t.Fatal(err)
			}
			shown := result.GetRows()[0].GetCells()[0].GetText()
			if got := read(t, db, "SELECT CASE WHEN TIMESTAMP '"+at+"' = TO_TIMESTAMP_TZ("+engine.Literal(shown)+") THEN 'same' END FROM dual"); got != "same" {
				t.Errorf("%s is shown as %s, which reads back as another moment", at, shown)
			}
		}
	})
}
