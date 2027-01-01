package sqlserver

import (
	"context"
	"errors"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
	"github.com/MicahParks/dbselect/internal/undo"
)

const dayFirst = "dbselect_day_first_test"

// openDayFirst opens the database as a login whose language orders dates day first, dropped when the test ends.
func openDayFirst(t *testing.T, url string) *DB {
	t.Helper()
	admin := enginetest.OpenURL(t, Driver{}, enginetest.As(t, url, "sa", "Dbselect-sa-1"))
	drop := []string{
		"DROP USER IF EXISTS " + dayFirst,
		"IF SUSER_ID('" + dayFirst + "') IS NOT NULL DROP LOGIN " + dayFirst,
	}
	enginetest.Exec(t, admin, append(drop,
		"CREATE LOGIN "+dayFirst+" WITH PASSWORD = 'Dbselect-1', DEFAULT_DATABASE = dbselect, DEFAULT_LANGUAGE = British",
		"CREATE USER "+dayFirst+" FOR LOGIN "+dayFirst+" WITH DEFAULT_SCHEMA = dbo",
		"ALTER ROLE db_owner ADD MEMBER "+dayFirst,
	)...)
	db := openAs(t, url, dayFirst)
	t.Cleanup(func() {
		db.Close()
		enginetest.Exec(t, admin, drop...)
	})
	var language string
	if err := db.db.QueryRowContext(t.Context(), "SELECT @@LANGUAGE").Scan(&language); err != nil || language != "British" {
		t.Fatalf("the language is %q, %v", language, err)
	}
	return db
}

// one is the single value query reads.
func one(t *testing.T, db *DB, query string) string {
	t.Helper()
	var out *string
	if err := db.db.QueryRowContext(t.Context(), query).Scan(&out); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	if out == nil {
		return "NULL"
	}
	return *out
}

func TestDayFirst(t *testing.T) {
	eachServer(t, testDayFirst)
}

func testDayFirst(t *testing.T, _, url string) {
	db := openDayFirst(t, url)
	drop := "DROP TABLE IF EXISTS day_kids, day_first"
	enginetest.Exec(t, db, drop,
		"CREATE TABLE day_first (at DATETIME NOT NULL PRIMARY KEY, small SMALLDATETIME, label VARCHAR(20))",
		"CREATE TABLE day_kids (id INT PRIMARY KEY, at DATETIME NOT NULL REFERENCES day_first (at))",
		"INSERT INTO day_first (at, label) VALUES ('20260304 12:00', 'march'), ('20260403 12:00', 'april'), ('20260506 12:00', 'may'), ('20260605 12:00', 'june')",
		"INSERT INTO day_kids VALUES (1, '20260506 12:00'), (2, '20260605 12:00')",
	)
	t.Cleanup(func() { enginetest.Exec(t, db, drop) })
	labels := func() string {
		return one(t, db, "SELECT STRING_AGG(label, ',') WITHIN GROUP (ORDER BY at) FROM day_first")
	}

	rows, _, err := db.Rows(t.Context(), engine.RowsParams{Schema: "dbo", Name: "day_first", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	shown := rows.GetRows()[0].GetCells()[0].GetText()
	if shown != "2026-03-04 12:00:00.000" {
		t.Fatalf("the key is shown as %q", shown)
	}

	if err := commit(t.Context(), db, "day_first", engine.Changes{Updates: []*dbselectv1.RowUpdate{dbselectv1.RowUpdate_builder{
		Key:     key(shown),
		Changes: []*dbselectv1.CellChange{change("label", cell("edited")), change("small", cell("2026-03-04 09:30:00"))},
	}.Build()}}); err != nil {
		t.Fatal(err)
	}
	if got := labels(); got != "edited,april,may,june" {
		t.Errorf("after editing 4 March the labels are %s", got)
	}
	if got := one(t, db, "SELECT CONVERT(VARCHAR(30), small, 126) FROM day_first WHERE label = 'edited'"); got != "2026-03-04T09:30:00" {
		t.Errorf("the edit wrote %s", got)
	}

	if err := commit(t.Context(), db, "day_first", engine.Changes{Inserts: []*dbselectv1.NewRow{dbselectv1.NewRow_builder{
		Values: []*dbselectv1.CellChange{change("at", cell("2026-07-08 01:02:03")), change("label", cell("july"))},
	}.Build()}}); err != nil {
		t.Fatal(err)
	}
	load, err := db.BeginImport(t.Context(), "dbo", "day_first", []string{"at", "label"})
	if err != nil {
		t.Fatal(err)
	}
	if err := load.Insert(t.Context(), []*dbselectv1.Row{
		dbselectv1.Row_builder{Cells: []*dbselectv1.Cell{cell("2026-08-09"), cell("august")}}.Build(),
		dbselectv1.Row_builder{Cells: []*dbselectv1.Cell{cell("10/09/2026"), cell("september")}}.Build(),
	}); err != nil {
		t.Fatal(err)
	}
	if err := load.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := labels(); got != "edited,april,may,june,july,august,september" {
		t.Errorf("after an insert and an import the labels are %s", got)
	}
	if got := one(t, db, "SELECT STRING_AGG(CONVERT(CHAR(10), at, 23), ',') WITHIN GROUP (ORDER BY at) FROM day_first WHERE at > '20260701'"); got != "2026-07-08,2026-08-09,2026-09-10" {
		t.Errorf("the insert and the import wrote %s", got)
	}

	for name, f := range map[string]*dbselectv1.ColumnFilter{
		"equals": dbselectv1.ColumnFilter_builder{Column: proto.String("at"), Equals: proto.String("2026-04-03 12:00:00.000")}.Build(),
		"dates": dbselectv1.ColumnFilter_builder{Column: proto.String("at"), DateRange: dbselectv1.DateRange_builder{
			From: proto.String("2026-04-03"), To: proto.String("2026-04-03"),
		}.Build()}.Build(),
	} {
		n, err := db.Count(t.Context(), "dbo", "day_first", []*dbselectv1.ColumnFilter{f}, "label = 'april'")
		if err != nil || n != 1 {
			t.Errorf("the %s filter finds %d rows, %v", name, n, err)
		}
	}

	distinct, _, err := db.DistinctValues(t.Context(), "dbo", "day_first", "at", 10)
	if err != nil {
		t.Fatal(err)
	}
	if got := distinct[0].GetValue().GetText(); got != shown {
		t.Errorf("the first distinct value is %q, want %q", got, shown)
	}

	deletes := engine.Changes{Deletes: []*dbselectv1.RowKey{key("2026-06-05 12:00:00.000")}}
	err = commit(t.Context(), db, "day_first", deletes)
	if described := db.Describe(err); err == nil || !described.GetReferenced() {
		t.Errorf("deleting a referenced row says %v", described)
	}
	if _, _, _, err := db.ApplyCascade(t.Context(), "dbo", "day_first", deletes); err != nil {
		t.Fatal(err)
	}
	if got := labels() + " " + one(t, db, "SELECT STRING_AGG(id, ',') FROM day_kids"); got != "edited,april,may,july,august,september 1" {
		t.Errorf("after the cascade the tables hold %s", got)
	}
}

// TestDayFirstUndo commits as the app does, and puts every row back.
func TestDayFirstUndo(t *testing.T) {
	eachServer(t, func(t *testing.T, _, url string) {
		db := openDayFirst(t, url)
		drop := "DROP TABLE IF EXISTS day_undone"
		enginetest.Exec(t, db, drop, "CREATE TABLE day_undone (at DATETIME NOT NULL PRIMARY KEY, seen SMALLDATETIME, label VARCHAR(20))",
			"INSERT INTO day_undone VALUES ('20260304 12:00', '20260506 01:02', 'march'), ('20260403 12:00', NULL, 'april'), ('20260708 12:00', '20260807 01:02', 'july')")
		t.Cleanup(func() { enginetest.Exec(t, db, drop) })
		const content = "SELECT STRING_AGG(CONCAT(CONVERT(VARCHAR(30), at, 126), ' ', CONVERT(VARCHAR(30), seen, 126), ' ', label), ', ') WITHIN GROUP (ORDER BY at) FROM day_undone"
		before := one(t, db, content)
		c := engine.Changes{
			Deletes: []*dbselectv1.RowKey{key("2026-07-08 12:00:00.000")},
			Updates: []*dbselectv1.RowUpdate{dbselectv1.RowUpdate_builder{
				Key:     key("2026-03-04 12:00:00.000"),
				Changes: []*dbselectv1.CellChange{change("at", cell("2026-03-05 12:00:00.000")), change("seen", cell("2026-09-10 01:02:00.000"))},
			}.Build()},
		}
		stmts, err := db.Plan(t.Context(), "dbo", "day_undone", c)
		if err != nil {
			t.Fatal(err)
		}
		done, err := undo.Apply(t.Context(), db, "dbo", "day_undone", c, stmts, nil)
		if err != nil {
			t.Fatal(err)
		}
		if got, want := one(t, db, content), "2026-03-05T12:00:00 2026-09-10T01:02:00 march, 2026-04-03T12:00:00  april"; got != want {
			t.Errorf("after the commit the rows are\n%s\nwant\n%s", got, want)
		}
		staged, _, err := undo.Stage(t.Context(), db, done)
		if err != nil {
			t.Fatal(err)
		}
		var backs []undo.Back
		for _, r := range staged {
			backs = append(backs, undo.Back{Commit: done, Row: r.Row})
		}
		if _, err := undo.Apply(t.Context(), db, "dbo", "day_undone", engine.Changes{}, nil, backs); err != nil {
			t.Fatal(err)
		}
		if got := one(t, db, content); got != before {
			t.Errorf("after the undo the rows are\n%s\nwant\n%s", got, before)
		}
	})
}

func TestReferencedInEveryLanguage(t *testing.T) {
	eachServer(t, func(t *testing.T, _, url string) {
		db := openAs(t, url, "dbselect")
		drop := "DROP TABLE IF EXISTS language_kids, language_parents"
		enginetest.Exec(t, db, drop,
			"CREATE TABLE language_parents (id INT PRIMARY KEY)",
			"CREATE TABLE language_kids (id INT CONSTRAINT language_fk REFERENCES language_parents (id), n INT CONSTRAINT [REFERENCE check] CHECK (n < 5))",
			"INSERT INTO language_parents VALUES (1)", "INSERT INTO language_kids VALUES (1, 1)")
		t.Cleanup(func() { enginetest.Exec(t, db, drop) })
		languages := strings.Split(one(t, db, "SELECT STRING_AGG(name, ',') FROM sys.syslanguages"), ",")
		if len(languages) < 30 {
			t.Fatalf("the server has %d languages", len(languages))
		}
		for _, language := range languages {
			for statement, want := range map[string]bool{
				"DELETE FROM language_parents":               true,
				"INSERT INTO language_kids VALUES (2, 1)":    false,
				"UPDATE language_kids SET n = 6 WHERE n = 1": false,
			} {
				_, err := db.db.ExecContext(t.Context(), "SET LANGUAGE N'"+language+"'; "+statement+"; SET LANGUAGE us_english")
				if got := db.Describe(err); err == nil || got.GetReferenced() != want {
					t.Errorf("%s: %s: referenced is %v: %s", language, statement, got.GetReferenced(), got.GetMessage())
				}
			}
		}
	})
}

func TestRefusedSilently(t *testing.T) {
	eachServer(t, testRefusedSilently)
}

func testRefusedSilently(t *testing.T, _, url string) {
	db := openAs(t, url, "dbselect")
	drop := "DROP TABLE IF EXISTS kept_values"
	enginetest.Exec(t, db, drop, `CREATE TABLE kept_values (id INT PRIMARY KEY, n INT, f FLOAT, cost MONEY, flag BIT, d DATE, dt DATETIME, dt2 DATETIME2, dto DATETIMEOFFSET,
		tm TIME, uid UNIQUEIDENTIFIER, latin VARCHAR(20) COLLATE Latin1_General_CI_AS, ja VARCHAR(20) COLLATE Japanese_CI_AS, big TEXT COLLATE Latin1_General_CI_AS)`)
	t.Cleanup(func() { enginetest.Exec(t, db, drop) })
	insert := func(ctx context.Context, column, text string) error {
		return commit(ctx, db, "kept_values", engine.Changes{Inserts: []*dbselectv1.NewRow{dbselectv1.NewRow_builder{
			Values: []*dbselectv1.CellChange{change("id", cell("1")), change(column, cell(text))},
		}.Build()}})
	}
	for column, texts := range map[string][]string{
		"n": {"", "-"}, "f": {""}, "cost": {"", "1,5", "1,2,3"}, "flag": {"", "2"}, "d": {"", "12:30"}, "dt": {""}, "dt2": {""}, "tm": {""},
		"dto": {"", "2026-03-04 12:00:00", "2026-03-04T12:00:00", "2026-03-04", "20260304 12:00:00.123", "03/04/2026 12:00 PM"},
		"uid": {"6f9619ff-8b86-d011-b42d-00c04fc964ff99"}, "latin": {"Łódź", "日本"}, "ja": {"café"}, "big": {"日本"},
	} {
		for _, text := range texts {
			var kept *engine.ValueError
			if err := insert(t.Context(), column, text); !errors.As(err, &kept) {
				t.Errorf("an edit wrote %q in %s: %v, %s", text, column, err, one(t, db, "SELECT CONVERT(NVARCHAR(50), MAX(CONVERT(NVARCHAR(50), "+column+"))) FROM kept_values"))
				enginetest.Exec(t, db, "DELETE FROM kept_values")
			}
			load, err := db.BeginImport(t.Context(), "dbo", "kept_values", []string{"id", column})
			if err != nil {
				t.Fatal(err)
			}
			var refused *engine.RowError
			err = load.Insert(t.Context(), []*dbselectv1.Row{
				dbselectv1.Row_builder{Cells: []*dbselectv1.Cell{cell("1"), dbselectv1.Cell_builder{IsNull: proto.Bool(true)}.Build()}}.Build(),
				dbselectv1.Row_builder{Cells: []*dbselectv1.Cell{cell("2"), cell(text)}}.Build(),
			})
			load.Rollback()
			if !errors.As(err, &refused) || refused.Row != 2 || !errors.As(err, &kept) {
				t.Errorf("an import of %q in %s says %v", text, column, err)
			}
		}
	}
	for column, text := range map[string]string{
		"n": "-5", "f": "1.5", "cost": "1,234.5", "flag": "true", "d": "2026-03-04", "dt": "2026-03-04 12:00:00.123", "dt2": "2026-03-04 12:00:00.1234567", "dto": "2026-03-04T12:00:00Z",
		"tm": "12:30", "uid": "6F9619FF-8B86-D011-B42D-00C04FC964FF", "latin": "café €5", "ja": "日本", "big": "café",
	} {
		if err := insert(t.Context(), column, text); err != nil {
			t.Errorf("%q in %s: %v", text, column, err)
		}
		if column == "ja" {
			if got := one(t, db, "SELECT CONVERT(NVARCHAR(20), ja) FROM kept_values"); got != text {
				t.Errorf("%q was kept as %q", text, got)
			}
		}
		enginetest.Exec(t, db, "DELETE FROM kept_values")
	}
}

// TestOffsetAsked: SQL Server takes a time with no offset for one in UTC. An edit and an import refuse it (TestRefusedSilently),
// and so does a filter, which would find the rows of another moment.
func TestOffsetAsked(t *testing.T) {
	eachServer(t, func(t *testing.T, _, url string) {
		db := openAs(t, url, "dbselect")
		drop := "DROP TABLE IF EXISTS asked_offsets"
		enginetest.Exec(t, db, drop, "CREATE TABLE asked_offsets (id INT PRIMARY KEY, at DATETIMEOFFSET(3) NOT NULL UNIQUE)",
			"INSERT INTO asked_offsets VALUES (1, '2026-03-04 12:00:00 -05:00'), (2, '2026-03-04 12:00:00 +00:00')")
		t.Cleanup(func() { enginetest.Exec(t, db, drop) })
		count := func(f dbselectv1.ColumnFilter_builder) (uint64, error) {
			f.Column = proto.String("at")
			return db.Count(t.Context(), "dbo", "asked_offsets", []*dbselectv1.ColumnFilter{f.Build()}, "")
		}
		for text, want := range map[string]uint64{"2026-03-04 12:00:00": 0, "2026-03-04 12:00:00.000 -05:00": 1, "2026-03-04 17:00Z": 1, "2026-03-04 12:00:00 +05:00": 0} {
			for name, f := range map[string]dbselectv1.ColumnFilter_builder{
				"equals": {Equals: proto.String(text)},
				"in":     {In: dbselectv1.ValueSet_builder{Values: []string{text}}.Build()},
			} {
				n, err := count(f)
				var refused *engine.ValueError
				if asked := engine.ClockOf(text).Zone == ""; asked != errors.As(err, &refused) || !asked && (err != nil || n != want) {
					t.Errorf("%s %q finds %d rows, %v", name, text, n, err)
				}
			}
		}
		// A day is UTC's.
		if n, err := count(dbselectv1.ColumnFilter_builder{DateRange: dbselectv1.DateRange_builder{From: proto.String("2026-03-04"), To: proto.String("2026-03-04")}.Build()}); err != nil || n != 2 {
			t.Errorf("the day's filter finds %d rows, %v", n, err)
		}
	})
}

// TestVariantKey: an int 5 and a text '5' are two keys of a sql_variant, and both are shown as 5.
func TestVariantKey(t *testing.T) {
	eachServer(t, func(t *testing.T, _, url string) {
		db := openAs(t, url, "dbselect")
		drop := "DROP TABLE IF EXISTS variant_only, variant_and_id"
		enginetest.Exec(t, db, drop,
			"CREATE TABLE variant_only (k SQL_VARIANT NOT NULL PRIMARY KEY, label VARCHAR(10))",
			"INSERT INTO variant_only VALUES (5, 'number')", "INSERT INTO variant_only VALUES ('5', 'text')",
			"CREATE TABLE variant_and_id (k SQL_VARIANT NOT NULL PRIMARY KEY, id INT NOT NULL UNIQUE)")
		t.Cleanup(func() { enginetest.Exec(t, db, drop) })
		err := commit(t.Context(), db, "variant_only", engine.Changes{Deletes: []*dbselectv1.RowKey{key("5")}})
		if !errors.Is(err, engine.ErrNoRowKey) {
			t.Errorf("deleting by a sql_variant says %v", err)
		}
		if got := one(t, db, "SELECT COUNT(*) FROM variant_only"); got != "2" {
			t.Errorf("%s rows are left", got)
		}
		if got, err := db.rowKey(t.Context(), "dbo", "variant_and_id"); err != nil || len(got) != 1 || got[0] != "id" {
			t.Errorf("the key is %v, %v", got, err)
		}
	})
}
