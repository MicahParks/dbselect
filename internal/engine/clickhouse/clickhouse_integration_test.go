package clickhouse

import (
	"context"
	"errors"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

const env = "DBSELECT_TEST_CLICKHOUSE_URL"

var setup = []string{
	"DROP TABLE IF EXISTS grown",
	"DROP TABLE IF EXISTS totals",
	"DROP TABLE IF EXISTS totals_by_name",
	"DROP TABLE IF EXISTS people",
	"DROP TABLE IF EXISTS imported",
	"DROP TABLE IF EXISTS altered",
	"DROP TABLE IF EXISTS renamed",
	"DROP TABLE IF EXISTS made",
	"DROP TABLE IF EXISTS keyless",
	"DROP TABLE IF EXISTS console_rows",
	"DROP TABLE IF EXISTS nested",
	"DROP TABLE IF EXISTS appended",
	"DROP TABLE IF EXISTS replaced",
	`CREATE TABLE people (
		id UInt32,
		name String,
		score Nullable(Decimal(5, 2)) DEFAULT 1.5,
		born Date32,
		seen Nullable(DateTime64(3, 'UTC')),
		kind Enum8('cat' = 1, 'dog' = 2),
		tags Array(String),
		attrs Map(String, UInt8),
		doubled Nullable(Decimal(6, 2)) MATERIALIZED score * 2,
		INDEX people_name name TYPE bloom_filter GRANULARITY 1,
		CONSTRAINT people_score CHECK ifNull(score, 0) >= 0
	) ENGINE = MergeTree ORDER BY id COMMENT 'who'`,
	"ALTER TABLE people COMMENT COLUMN name 'the full name'",
	`INSERT INTO people (id, name, score, born, seen, kind, tags, attrs) VALUES
		(1, 'Ada', 9.5, '1915-12-10', '2024-01-15 10:30:00.123', 'cat', ['math', 'it''s'], map('z', 1, 'a', 2)),
		(2, 'Grace', 8.25, '1906-12-09', NULL, 'dog', [], map()),
		(3, 'alan', 7, '1912-06-23', NULL, 'cat', [], map()),
		(4, 'Linus', 3, '1969-12-28', NULL, 'dog', [], map()),
		(5, 'Margaret', NULL, '1936-08-17', NULL, 'cat', [], map()),
		(6, '100%_done', 0.5, '2001-01-01', NULL, 'dog', [], map())`,
	"CREATE VIEW grown AS SELECT id, name FROM people WHERE born < '2000-01-01'",
	"CREATE TABLE totals (kind String, n AggregateFunction(sum, UInt64)) ENGINE = AggregatingMergeTree ORDER BY kind",
	"CREATE MATERIALIZED VIEW totals_by_name TO totals AS SELECT name AS kind, sumState(toUInt64(id)) AS n FROM people GROUP BY name",
	"INSERT INTO totals SELECT 'all', sumState(toUInt64(5))",
	"CREATE TABLE imported (id UInt32, name String, score Nullable(Decimal(5, 2)), CONSTRAINT imported_score CHECK ifNull(score, 0) >= 0) ENGINE = MergeTree ORDER BY id",
	"CREATE TABLE keyless (v String) ENGINE = MergeTree ORDER BY tuple()",
	"CREATE TABLE console_rows (v String) ENGINE = MergeTree ORDER BY tuple()",
	"CREATE TABLE nested (id UInt8, pairs Tuple(Tuple(UInt8, String), Array(Tuple(UInt8, Tuple(UInt8, String)))), named Tuple(`a b` Tuple(UInt8, String), c Nullable(UInt8)), none Tuple()) ENGINE = MergeTree ORDER BY id",
	"INSERT INTO nested VALUES (1, ((1, 'a'), [(2, (3, 'b')), (4, (5, 'c'))]), ((6, 'd'), 7), ()), (2, ((8, 'e'), []), ((9, 'f'), NULL), ())",
	"CREATE TABLE appended (id UInt32 DEFAULT 99, label String DEFAULT 'none', qty Nullable(Int32), CONSTRAINT appended_qty CHECK ifNull(qty, 0) >= 0) ENGINE = MergeTree ORDER BY id",
	// Merges are stopped so its two parts, each with a version of row 1, stay apart until FINAL reads them.
	"CREATE TABLE replaced (id UInt32, label String, day Date) ENGINE = ReplacingMergeTree PARTITION BY toYYYYMM(day) ORDER BY id TTL day + INTERVAL 100 YEAR",
	"SYSTEM STOP MERGES replaced",
	"INSERT INTO replaced VALUES (1, 'old', '2026-10-01'), (2, 'other', '2026-11-02')",
	"INSERT INTO replaced VALUES (1, 'new', '2026-10-01')",
}

// httpPort is the compose ClickHouse's HTTP interface.
const httpPort = "8124"

func open(t *testing.T, protocol string) *DB {
	t.Helper()
	return openAs(t, protocol, "dbselect", false)
}

// openAs opens the test database as login, which dev/clickhouse-init.sql makes: dbselect, dbselect_plain,
// dbselect_readonly1, or dbselect_readonly2, or the image's dbselect_admin. Over HTTP it is the same URL on httpPort with protocol=http.
func openAs(t *testing.T, protocol, login string, readOnly bool) *DB {
	t.Helper()
	raw := os.Getenv(env)
	if raw == "" {
		t.Skipf("%s is not set", env)
	}
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	u.User = url.UserPassword(login, "dbselect")
	if protocol == protocolHTTP {
		u.Host = u.Hostname() + ":" + httpPort
		u.RawQuery = "protocol=http"
	}
	db, err := Driver{}.Open(t.Context(), engine.Params{URL: u.String(), PoolSize: 4, ReadOnly: readOnly, ConnectTimeout: 10 * time.Second, ApplicationName: "dbselect/test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	return db.(*DB)
}

func prepared(t *testing.T, protocol string) *DB {
	t.Helper()
	db := open(t, protocol)
	for _, statement := range setup {
		if _, err := db.db.ExecContext(t.Context(), statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	return db
}

func cell(text string) *dbselectv1.Cell {
	return dbselectv1.Cell_builder{Text: proto.String(text)}.Build()
}

func null() *dbselectv1.Cell {
	return dbselectv1.Cell_builder{IsNull: proto.Bool(true)}.Build()
}

func row(cells ...*dbselectv1.Cell) *dbselectv1.Row {
	return dbselectv1.Row_builder{Cells: cells}.Build()
}

// alter plans a table's structure changes and applies them, as the service does.
func alter(ctx context.Context, db *DB, name string, changes ...*dbselectv1.TableChange) (int, error) {
	stmts, err := db.PlanAlter(ctx, "dbselect", name, changes)
	if err != nil {
		return 0, err
	}
	return db.ApplyDDL(ctx, stmts)
}

// utcOffset ends the text of a moment in UTC.
const utcOffset = " +00:00"

// TestImportMoments imports moments where neither the session's zone nor a column's is UTC. In each of those zones two
// of them show the same time, an hour apart, as the clocks go back.
func TestImportMoments(t *testing.T) {
	const zone = "America/New_York"
	moments := map[string]int64{
		"2026-01-31 10:20:30": 1769854830, "2026-10-25 00:30:00": 1792888200, "2026-10-25 01:30:00": 1792891800,
		"2026-11-01 05:30:00": 1793511000, "2026-11-01 06:30:00": 1793514600,
	}
	columns := []string{"id", "plain", "berlin", "plain64", "tokyo64", "some"}
	for _, protocol := range []string{"native", protocolHTTP} {
		t.Run(protocol, func(t *testing.T) {
			raw := os.Getenv(env)
			if raw == "" {
				t.Skipf("%s is not set", env)
			}
			u, err := url.Parse(raw)
			if err != nil {
				t.Fatal(err)
			}
			query := u.Query()
			query.Set("session_timezone", zone)
			if protocol == protocolHTTP {
				u.Host = u.Hostname() + ":" + httpPort
				query.Set("protocol", protocol)
			}
			u.RawQuery = query.Encode()
			opened, err := Driver{}.Open(t.Context(), engine.Params{URL: u.String(), PoolSize: 4, ConnectTimeout: 10 * time.Second})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(opened.Close)
			db := opened.(*DB)
			var session string
			if err := db.db.QueryRowContext(t.Context(), "SELECT timezone()").Scan(&session); err != nil || session != zone {
				t.Fatalf("the session's zone is %q, %v", session, err)
			}
			for _, statement := range []string{
				"DROP TABLE IF EXISTS moments",
				"CREATE TABLE moments (id Int64, plain DateTime, berlin DateTime('Europe/Berlin'), plain64 DateTime64(6), tokyo64 DateTime64(9, 'Asia/Tokyo'), some Nullable(DateTime)) ENGINE = MergeTree ORDER BY id",
			} {
				if _, err := db.db.ExecContext(t.Context(), statement); err != nil {
					t.Fatal(err)
				}
			}
			t.Cleanup(func() {
				_, _ = db.db.ExecContext(context.WithoutCancel(t.Context()), "DROP TABLE IF EXISTS moments")
			})
			begin := func() engine.Import {
				imp, err := db.BeginImport(t.Context(), "dbselect", "moments", columns)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(imp.Rollback)
				return imp
			}
			imp := begin()
			var rows []*dbselectv1.Row
			for text, unix := range moments {
				id := strconv.FormatInt(unix, 10)
				rows = append(rows,
					row(cell(id), cell(text+utcOffset), cell(text+utcOffset), cell(text+".123456"+utcOffset), cell(text+".123456789"+utcOffset), cell(text+utcOffset)),
					row(cell(id), cell(text+utcOffset), cell(text+utcOffset), cell(text+".123456"+utcOffset), cell(text+".123456789"+utcOffset), null()))
			}
			if err := imp.Insert(t.Context(), rows); err != nil {
				t.Fatal(err)
			}
			if err := imp.Commit(t.Context()); err != nil {
				t.Fatal(err)
			}
			if all, wrong := count(t, db, "moments", ""), count(t, db, "moments",
				"toUnixTimestamp(plain) != id OR toUnixTimestamp(berlin) != id OR toUnixTimestamp64Micro(plain64) != id * 1000000 + 123456 OR toUnixTimestamp64Nano(tokyo64) != id * 1000000000 + 123456789 OR ifNull(toUnixTimestamp(some) != id, 0)"); all != uint64(len(rows)) || wrong != 0 {
				t.Errorf("%d rows, %d of another moment", all, wrong)
			}
			if n := count(t, db, "moments", "some IS NULL"); n != uint64(len(moments)) {
				t.Errorf("%d rows hold NULL", n)
			}

			imp = begin()
			late := "2200-01-01 00:00:00" + utcOffset
			err = imp.Insert(t.Context(), []*dbselectv1.Row{rows[0], row(cell("1"), cell(late), cell(late), cell(late), cell(late), null())})
			var refused *engine.RowError
			if !errors.As(err, &refused) || refused.Row != 2 || refused.Err.Error() != "2200-01-01 00:00:00 +00:00 is not from 1970-01-01 to 2106-02-07, the days a DateTime holds" {
				t.Errorf("a moment past a DateTime: %v", err)
			}
		})
	}
}

// TestImportDates imports dates and times into columns of every type that holds one, in a session whose zone is not
// UTC: what is kept reads back as itself, and what the server would store as another value names its row.
func TestImportDates(t *testing.T) {
	const zone = "America/New_York"
	raw := os.Getenv(env)
	if raw == "" {
		t.Skipf("%s is not set", env)
	}
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	u.RawQuery = url.Values{"session_timezone": {zone}, "allow_suspicious_low_cardinality_types": {"1"}, "date_time_output_format": {"iso"}}.Encode()
	opened, err := Driver{}.Open(t.Context(), engine.Params{URL: u.String(), PoolSize: 4, ConnectTimeout: 10 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(opened.Close)
	db := opened.(*DB)
	const table = "import_dates"
	columns := []string{"id", "v"}
	begin := func(t *testing.T) engine.Import {
		t.Helper()
		imp, err := db.BeginImport(t.Context(), "dbselect", table, columns)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(imp.Rollback)
		return imp
	}
	tests := map[string]struct {
		// kept are texts and what the column shows of them, by toString.
		kept    [][2]string
		refused []string
	}{
		"Date": {
			[][2]string{{"1970-01-01", "1970-01-01"}, {"2149-06-06", "2149-06-06"}, {"2026-1-5", "2026-01-05"}, {"20260105", "2026-01-05"}, {"5 January 2026", "2026-01-05"}, {"2026-01-05 10:20:30", "2026-01-05"}},
			[]string{"10:20", "2026-01-05 or so", "2026-01-05T10:20:30Z", "1900-01-01", "1969-12-31", "2149-06-07", "0001-01-01", "9999-12-31", "2026-02-30", "2026-13-01"},
		},
		"Date32": {
			[][2]string{{"1900-01-01", "1900-01-01"}, {"1969-12-31", "1969-12-31"}, {"2299-12-31", "2299-12-31"}, {"0000-01-01", "0000-01-01"}, {"9999-12-31", "9999-12-31"}},
			[]string{"2026-02-30", "1500-02-29", "2026-00-10", "10000-01-01"},
		},
		"DateTime": {
			[][2]string{{"1969-12-31 19:00:00", "1969-12-31 19:00:00"}, {"2106-02-07 01:28:15", "2106-02-07 01:28:15"}, {"2026-01-05T10:20:30Z", "2026-01-05 05:20:30"}, {"2026-01-05 10:20:30.999", "2026-01-05 10:20:30"}, {"Jan 5 2026", "2026-01-05 00:00:00"}, {"01/15/2026 10:20 PM", "2026-01-15 22:20:00"}, {"2026-01-05 24:00:00", "2026-01-06 00:00:00"}},
			[]string{"Jan 5 2200", "10:20 PM", "10:20", "5 Jan", "1.5", "15/01/2026", "1969-12-31 18:59:59", "2106-02-07 01:28:16", "1900-01-01", "2200-01-01T00:00:00Z", "4294967296", "2026-01-05 25:00:00", "0000-12-31", "05/01/2200"},
		},
		"DateTime('Asia/Tokyo')": {
			[][2]string{{"1970-01-01 09:00:00", "1970-01-01 09:00:00"}, {"2106-02-07 15:28:15", "2106-02-07 15:28:15"}},
			[]string{"1970-01-01", "1970-01-01 08:59:59", "2106-02-07 15:28:16"},
		},
		"DateTime64(0)": {
			[][2]string{{"0001-01-01 00:00:00", "0001-01-01 00:00:00"}, {"9999-12-31 23:59:59", "9999-12-31 23:59:59"}},
			[]string{"0000-12-31", "2026-01-00", "2026-01-05 10:60:00"},
		},
		"DateTime64(3, 'Asia/Tokyo')": {
			[][2]string{{"1899-12-31 23:59:59.999", "1899-12-31 23:59:59.999"}, {"2300-01-01 00:00:00.1239", "2300-01-01 00:00:00.123"}, {"2300-01-01 00:00:00.5" + utcOffset, "2300-01-01 09:00:00.500"}},
			[]string{"0000-01-01", "0000-01-01 00:00:00" + utcOffset},
		},
		"DateTime64(9, 'UTC')": {
			[][2]string{{"2262-04-11 23:47:16.854775807", "2262-04-11 23:47:16.854775807"}, {"1677-09-21 00:12:44", "1677-09-21 00:12:44.000000000"}},
			[]string{"2262-04-11 23:47:17", "2299-12-31", "1677-09-21 00:12:43", "0001-01-01", "2262-04-12 00:00:00" + utcOffset},
		},
	}
	for typeName, tt := range tests {
		for _, wrapped := range []string{typeName, "Nullable(" + typeName + ")", "LowCardinality(Nullable(" + typeName + "))"} {
			if strings.HasPrefix(wrapped, "LowCardinality") && strings.HasPrefix(typeName, "DateTime64") {
				// ClickHouse takes no such type.
				continue
			}
			t.Run(wrapped, func(t *testing.T) {
				for _, statement := range []string{"DROP TABLE IF EXISTS " + table, "CREATE TABLE " + table + " (id Int64, v " + wrapped + ") ENGINE = MergeTree ORDER BY id"} {
					if _, err := db.db.ExecContext(inserting(t.Context()), statement); err != nil {
						t.Fatal(err)
					}
				}
				t.Cleanup(func() {
					_, _ = db.db.ExecContext(context.WithoutCancel(t.Context()), "DROP TABLE IF EXISTS "+table)
				})
				var rows []*dbselectv1.Row
				for i, v := range tt.kept {
					rows = append(rows, row(cell(strconv.Itoa(i)), cell(v[0])))
				}
				imp := begin(t)
				if err := imp.Insert(t.Context(), rows); err != nil {
					t.Fatal(err)
				}
				if err := imp.Commit(t.Context()); err != nil {
					t.Fatal(err)
				}
				for i, v := range tt.kept {
					var got string
					if err := db.db.QueryRowContext(t.Context(), "SELECT ifNull(toString(v), 'NULL') FROM "+table+" WHERE id = "+strconv.Itoa(i)).Scan(&got); err != nil || got != v[1] {
						t.Errorf("%s is kept as %s, %v", v[0], got, err)
					}
				}
				for _, text := range tt.refused {
					imp := begin(t)
					if err := imp.Insert(t.Context(), rows); err != nil {
						t.Fatal(err)
					}
					err := imp.Insert(t.Context(), []*dbselectv1.Row{rows[0], row(cell("-1"), cell(text)), rows[1]})
					var refused *engine.RowError
					if !errors.As(err, &refused) || refused.Row != uint64(len(rows))+2 {
						t.Errorf("%s: %v", text, err)
					}
					imp.Rollback()
				}
				if n := count(t, db, table, ""); n != uint64(len(rows)) {
					t.Errorf("%d rows after the refused imports", n)
				}
			})
		}
	}
}

// TestImportChecked imports numbers and values within an Array, a Map, and a Tuple: what is kept reads back as itself,
// digits cut are told, and what the server would store as another value names its row. A row typed into the grid is
// checked the same way.
func TestImportChecked(t *testing.T) {
	db := open(t, "native")
	const table = "import_checked"
	tests := map[string]struct {
		text, kept string
		cut        uint64
		refused    string
	}{
		"Int8":                                    {"-128", "-128", 0, "300"},
		"Nullable(UInt64)":                        {"18446744073709551615", "18446744073709551615", 0, "18446744073709551616"},
		"Int256":                                  {"-5", "-5", 0, "57896044618658097711785492504343953926634992332820282019728792003956564819968"},
		"Decimal(10, 2)":                          {"1.239", "1.23", 1, ""},
		"Float32":                                 {"1.23456789", "1.2345679", 1, "1e39"},
		"LowCardinality(String)":                  {"any text", "any text", 0, ""},
		"Array(Date)":                             {"['Jan 5 2026', '2026-01-06 10:20']", "['2026-01-05','2026-01-06']", 1, "['2200-01-01']"},
		"Array(DateTime64(3, 'UTC'))":             {"['2026-01-05 10:20:30 +02:00', 1767608430]", "['2026-01-05 08:20:30.000','2026-01-05 10:20:30.000']", 0, "['10:20 PM']"},
		"Map(String, DateTime)":                   {"{'a':'2026-01-05'}", "{'a':'2026-01-05 00:00:00'}", 0, "{'a':'2200-01-01'}"},
		"Tuple(d Date, n Nullable(Int8))":         {"('2026-01-05', NULL)", "('2026-01-05',NULL)", 0, "('2026-01-05', 300)"},
		"BFloat16":                                {"1.23456", "1.234375", 1, "1e39"},
		"Variant(Date, UInt8)":                    {"2026-02-28", "2026-02-28", 0, "2026-02-30"},
		"Variant(Date, String)":                   {"2026-02-28", "2026-02-28", 0, "2026-02-30"},
		"Variant(Date, Decimal(10, 2))":           {"1.239", "1.23", 1, "2200-01-01"},
		"Variant(Float32, String)":                {"1.5", "1.5", 0, ""},
		"Dynamic":                                 {"2026-02-28", "2026-02-28", 0, "2026-02-30"},
		"Variant(String, Date)":                   {strings.Repeat("long ", 60_000), strings.Repeat("long ", 60_000), 0, ""},
		"Variant(Array(Date), UInt8)":             {"['2026-02-28']", "['2026-02-28']", 0, "['2026-02-28','2026-02-30']"},
		"Array(Variant(Date, UInt8))":             {"['2026-02-28', 5, NULL]", "['2026-02-28',5,NULL]", 0, "[5, '2026-02-30']"},
		"Array(Variant(Decimal(10, 2)))":          {"[1.239]", "[1.23]", 1, ""},
		"Array(Dynamic)":                          {"['it\\'s\n', '2026-02-28', [1,2]]", "['it\\'s\\n','2026-02-28',[1,2]]", 0, "['a', ['2026-02-30']]"},
		"Map(String, Variant(Date, Int8))":        {"{'2026-02-30':'2026-02-28'}", "{'2026-02-30':'2026-02-28'}", 0, "{'a':'2026-02-30'}"},
		"Tuple(d Date, v Array(Dynamic))":         {"('5 Jan 2026', [7])", "('2026-01-05',[7])", 0, "('5 Jan 2026', [{'a':'2026-02-30'}])"},
		"Variant(Tuple(DateTime, Float32), Int8)": {"('2026-01-05 10:20', 1.5)", "('2026-01-05 10:20:00',1.5)", 0, "('2200-01-05 10:20:30', 1.5)"},
		"JSON":                                   {`{"d":"2026-02-28 10:20","o":{"a":["it's",1.50]}}`, `{"d":"2026-02-28 10:20:00","o":{"a":["it's",1.5]}}`, 0, "{\n\"a.b\": [{\"c\": \"2026-02-30\"}]}"},
		"JSON(d Decimal(4, 2), t Date, u UInt8)": {`{"d":1.239,"t":"2026-02-28","u":5}`, `{"d":1.23,"t":"2026-02-28","u":5}`, 1, `{"t":"2200-01-01"}`},
		"Array(JSON)":                            {`['{"d":"2026-02-28"}']`, `['{"d":"2026-02-28"}']`, 0, `['{"a":1}','{"d":"2026-02-30"}']`},
		"DateTime('America/New_York')":           {"2026-03-08 03:30:00", "2026-03-08 03:30:00", 0, "2026-03-08 02:30:00"},
		"DateTime64(3, 'Europe/Berlin')":         {"2026-10-25 02:30:00", "2026-10-25 02:30:00.000", 0, "2026-03-29 02:30:00"},
		"Array(DateTime('Asia/Tokyo'))":          {"['2026-03-08 02:30:00']", "['2026-03-08 02:30:00']", 0, ""},
		"Array(Array(String))":                   {"[['it\\'s'], []]", "[['it\\'s'],[]]", 0, "[[NULL]]"},
	}
	for typeName, tt := range tests {
		t.Run(typeName, func(t *testing.T) {
			for _, statement := range []string{"DROP TABLE IF EXISTS " + table, "CREATE TABLE " + table + " (id Int64, v " + typeName + ") ENGINE = MergeTree ORDER BY id"} {
				if _, err := db.db.ExecContext(inserting(t.Context()), statement); err != nil {
					t.Fatal(err)
				}
			}
			t.Cleanup(func() {
				_, _ = db.db.ExecContext(context.WithoutCancel(t.Context()), "DROP TABLE IF EXISTS "+table)
			})
			begin := func() engine.Import {
				imp, err := db.BeginImport(t.Context(), "dbselect", table, []string{"id", "v"})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(imp.Rollback)
				return imp
			}
			typed := func(text string) error {
				stmts, err := db.Plan(t.Context(), "dbselect", table, engine.Changes{Inserts: []*dbselectv1.NewRow{dbselectv1.NewRow_builder{Values: []*dbselectv1.CellChange{
					dbselectv1.CellChange_builder{Column: new("id"), Value: cell("2")}.Build(),
					dbselectv1.CellChange_builder{Column: new("v"), Value: cell(text)}.Build(),
				}}.Build()}})
				if err != nil {
					return err
				}
				return db.Apply(t.Context(), stmts)
			}
			imp := begin()
			if err := imp.Insert(t.Context(), []*dbselectv1.Row{row(cell("1"), cell(tt.text))}); err != nil {
				t.Fatal(err)
			}
			if err := imp.Commit(t.Context()); err != nil {
				t.Fatal(err)
			}
			var got string
			if err := db.db.QueryRowContext(t.Context(), "SELECT toString(v) FROM "+table).Scan(&got); err != nil || got != tt.kept {
				t.Errorf("kept as %s, %v", got, err)
			}
			var cut uint64
			for _, c := range imp.(engine.Cutter).Cut() {
				if cut += c.GetCount(); c.GetColumn() != "v" || c.GetDataType() != typeName || c.GetFirstRow() != 1 {
					t.Errorf("told %v", c)
				}
			}
			if cut != tt.cut {
				t.Errorf("%d values cut, want %d", cut, tt.cut)
			}
			var refused *engine.ValueError
			if err := typed(tt.text); (err == nil) != (tt.cut == 0 || strings.Contains(typeName, "Float")) {
				t.Errorf("typed: %v", err)
			}
			if tt.refused == "" {
				return
			}
			if err := typed(tt.refused); !errors.As(err, &refused) || refused.Column != "v" {
				t.Errorf("%s typed: %v", tt.refused, err)
			}
			var at *engine.RowError
			if err := begin().Insert(t.Context(), []*dbselectv1.Row{row(cell("3"), cell(tt.text)), row(cell("4"), cell(tt.refused))}); !errors.As(err, &at) || at.Row != 2 {
				t.Errorf("%s: %v", tt.refused, err)
			}
		})
	}
}

type events []*dbselectv1.ExecuteQueryResponse

func (e events) failed() *dbselectv1.QueryError {
	for _, ev := range e {
		if ev.HasFailed() {
			return ev.GetFailed().GetError()
		}
	}
	return nil
}

func (e events) done() []*dbselectv1.StatementDone {
	var out []*dbselectv1.StatementDone
	for _, ev := range e {
		if ev.HasDone() {
			out = append(out, ev.GetDone())
		}
	}
	return out
}

// cells are the texts of the rows a run sent, NULL as "NULL".
func (e events) cells() [][]string {
	var out [][]string
	for _, ev := range e {
		for _, r := range ev.GetRows().GetRows() {
			var texts []string
			for _, c := range r.GetCells() {
				if c.GetIsNull() {
					texts = append(texts, "NULL")
				} else {
					texts = append(texts, c.GetText())
				}
			}
			out = append(out, texts)
		}
	}
	return out
}

func run(ctx context.Context, db *DB, p engine.ExecParams) (events, error) {
	var out events
	err := engine.Run(ctx, db, p, func(e *dbselectv1.ExecuteQueryResponse) error {
		out = append(out, e)
		return nil
	})
	return out, err
}

func execute(ctx context.Context, console engine.Console, p engine.ExecParams) (events, error) {
	var out events
	err := console.Execute(ctx, p, func(e *dbselectv1.ExecuteQueryResponse) error {
		out = append(out, e)
		return nil
	})
	return out, err
}

func count(t *testing.T, db *DB, table, where string) uint64 {
	t.Helper()
	n, err := db.Count(t.Context(), "dbselect", table, nil, where)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// sleep runs for about 50 seconds, a row each half second.
const sleep = "SELECT sleepEachRow(0.5) FROM numbers(100) SETTINGS max_block_size = 1"

// running waits until a query of login's runs text, and returns its id.
func running(t *testing.T, db *DB, login, text string) string {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		var id string
		err := db.db.QueryRowContext(t.Context(), "SELECT query_id FROM system.processes WHERE user = ? AND query = ? LIMIT 1", login, text).Scan(&id)
		if err == nil {
			return id
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("%q never ran", text)
	return ""
}

// stopped waits until no query of login's runs text.
func stopped(t *testing.T, db *DB, login, text string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		var n uint64
		if err := db.db.QueryRowContext(t.Context(), "SELECT count() FROM system.processes WHERE user = ? AND query = ?", login, text).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("%q still runs", text)
}

func TestServer(t *testing.T) {
	for _, protocol := range []string{"native", protocolHTTP} {
		t.Run(protocol, func(t *testing.T) {
			server(t, protocol)
		})
	}
}

// server is the suite, run on each protocol.
func server(t *testing.T, protocol string) {
	db := prepared(t, protocol)
	ctx := t.Context()
	port := uint16(9001)
	if protocol == protocolHTTP {
		port = 8124
	}

	t.Run("info names the server", func(t *testing.T) {
		info := db.Info()
		if info.Engine != dbselectv1.Engine_ENGINE_CLICKHOUSE || !strings.HasPrefix(info.ServerVersion, "26.8.") ||
			info.Database != "dbselect" || info.DefaultSchema != "dbselect" || info.Username != "dbselect" || info.Port != port || info.Privileged {
			t.Errorf("info = %+v", info)
		}
		if admin := openAs(t, protocol, "dbselect_admin", false); !admin.Info().Privileged {
			t.Error("the administrator is not privileged")
		}
	})

	t.Run("the declaration holds", func(t *testing.T) {
		enginetest.Holds(t, Driver{}, db)
	})

	t.Run("a URL in another protocol is refused", func(t *testing.T) {
		_, err := Driver{}.Open(ctx, engine.Params{URL: "http://localhost:8123/dbselect"})
		if describe(err) == nil {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("catalog", func(t *testing.T) {
		schemas, err := db.Catalog(ctx, false)
		if err != nil {
			t.Fatal(err)
		}
		var ours *dbselectv1.Schema
		for _, s := range schemas {
			if s.GetSystem() {
				t.Errorf("system schema %s listed", s.GetName())
			}
			if s.GetName() == "dbselect" {
				ours = s
			}
		}
		if ours == nil {
			t.Fatal("no dbselect schema")
		}
		kinds := map[string]dbselectv1.RelationKind{}
		for _, r := range ours.GetRelations() {
			kinds[r.GetName()] = r.GetKind()
			if r.GetName() == "people" {
				if r.GetEstimatedRows() != 6 || r.GetComment() != "who" || !slices.Equal(r.GetColumns()[:3], []string{"id", "name", "score"}) || !slices.Equal(r.GetStarOmits(), []string{"doubled"}) {
					t.Errorf("people = %v", r)
				}
			}
		}
		if kinds["people"] != dbselectv1.RelationKind_RELATION_KIND_TABLE || kinds["grown"] != dbselectv1.RelationKind_RELATION_KIND_VIEW ||
			kinds["totals_by_name"] != dbselectv1.RelationKind_RELATION_KIND_MATERIALIZED_VIEW {
			t.Errorf("kinds = %v", kinds)
		}
		all, err := db.Catalog(ctx, true)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.ContainsFunc(all, func(s *dbselectv1.Schema) bool { return s.GetName() == "system" && s.GetSystem() }) {
			t.Error("the system schema is not listed with the system's")
		}
	})

	t.Run("relation", func(t *testing.T) {
		r, err := db.Relation(ctx, "dbselect", "people")
		if err != nil {
			t.Fatal(err)
		}
		if r.GetKind() != dbselectv1.RelationKind_RELATION_KIND_TABLE || r.GetComment() != "who" || r.GetEstimatedRows() != 6 ||
			!slices.Equal(r.GetPrimaryKey(), []string{"id"}) || len(r.GetRowKey()) != 0 || r.GetTablespace() != "MergeTree" {
			t.Errorf("relation = %v", r)
		}
		byName := map[string]*dbselectv1.ColumnDetails{}
		for _, c := range r.GetColumns() {
			byName[c.GetName()] = c
		}
		if c := byName["id"]; !c.GetPrimaryKey() || c.GetNullable() || c.GetCategory() != dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER {
			t.Errorf("id = %v", c)
		}
		if c := byName["name"]; c.GetComment() != "the full name" || c.GetCategory() != dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT {
			t.Errorf("name = %v", c)
		}
		if c := byName["score"]; !c.GetNullable() || c.GetDefaultValue() != "1.5" || c.GetDataType() != "Nullable(Decimal(5, 2))" {
			t.Errorf("score = %v", c)
		}
		if c := byName["doubled"]; c.GetGenerated() != "MATERIALIZED score * 2" {
			t.Errorf("doubled = %v", c)
		}
		if c := byName["kind"]; !slices.Equal(c.GetEnumLabels(), []string{"cat", "dog"}) || c.GetCategory() != dbselectv1.TypeCategory_TYPE_CATEGORY_ENUM {
			t.Errorf("kind = %v", c)
		}
		if c := byName["tags"]; c.GetCategory() != dbselectv1.TypeCategory_TYPE_CATEGORY_ARRAY {
			t.Errorf("tags = %v", c)
		}
		var indexes []string
		for _, i := range r.GetIndexes() {
			indexes = append(indexes, i.GetName()+" "+i.GetMethod())
		}
		if !slices.Equal(indexes, []string{"PRIMARY KEY sparse", "people_name bloom_filter"}) {
			t.Errorf("indexes = %v", indexes)
		}
		if cs := r.GetConstraints(); len(cs) != 1 || cs[0].GetName() != "people_score" || cs[0].GetDefinition() != "ifNull(score, 0) >= 0" || !slices.Equal(cs[0].GetColumns(), []string{"score"}) {
			t.Errorf("constraints = %v", cs)
		}
		if !strings.HasPrefix(r.GetDefinition(), "CREATE TABLE dbselect.people\n(") || r.GetTotalSizeBytes() == 0 {
			t.Errorf("definition = %q, size %d", r.GetDefinition(), r.GetTotalSizeBytes())
		}
		if _, err := db.Relation(ctx, "dbselect", "nothing"); !errors.Is(err, engine.ErrRelationNotFound) {
			t.Errorf("a missing relation: %v", err)
		}
	})

	t.Run("every type's text is the server's", func(t *testing.T) {
		exprs := []string{
			"toUInt8(255)", "toUInt64(18446744073709551615)", "toUInt128('340282366920938463463374607431768211455')",
			"toUInt256('115792089237316195423570985008687907853269984665640564039457584007913129639935')",
			"toInt8(-128)", "toInt64(-9223372036854775808)", "toInt128('-170141183460469231731687303715884105728')", "toInt256(-1)",
			"toFloat32(0.1)", "toFloat64(0.1)", "toFloat64(1e300)", "1/0", "-1/0", "0/0", "toFloat64(-0.)", "toFloat32(3.4028235e38)",
			"toFloat64(123456789012345680000)", "toFloat64(1e-7)", "toFloat64(1e-6)", "toFloat64(0.000123)", "toFloat64(1e21)",
			"toFloat64(1e15)", "toFloat64(100)", "toFloat64(-2.5e-10)", "toFloat32(16777217)", "toBFloat16(1.5)", "toBFloat16(0.1)",
			"toDecimal32(1.5, 2)", "toDecimal64(-12.34, 4)", "toDecimal128('12345678901234567890.1234567890', 10)",
			"toDecimal256('1.10', 20)", "toDecimal32(0, 2)", "toDecimal64(100, 2)",
			"true", "false", "'héllo'", "'a\\tb\\nc'", "'\\\\back'", "toFixedString('ab', 4)", "toFixedString('ab\\0c', 4)",
			"toUUID('61f0c404-5cb3-11e7-907b-a6006ad3dba0')",
			"toDate('2024-01-15')", "toDate32('1900-01-01')", "toDateTime('2024-01-15 10:30:00', 'UTC')",
			"toDateTime('2024-01-15 10:30:00', 'Asia/Tokyo')", "toDateTime('2024-01-15 10:30:00')",
			"toDateTime64('2024-01-15 10:30:00.120', 3, 'UTC')", "toDateTime64('2024-01-15 10:30:00.000000001', 9, 'UTC')",
			"toDateTime64('2024-01-15 10:30:00.5', 1)", "toDateTime64('2024-01-15 10:30:00', 0, 'UTC')",
			"CAST('b', 'Enum8(\\'a\\' = 1, \\'b\\' = 2)')", "CAST('b', 'Enum16(\\'a\\' = 1000, \\'b\\' = 2000)')",
			"toLowCardinality('lc')", "toLowCardinality(toNullable('x'))",
			"[1, 2, 3]", "['a', 'it''s', NULL, 'c\\\\d', 'e\\nf', 'g\\th']", "[[1], []]", "[toDecimal32(1.5, 2)]",
			"[toDateTime64('2024-01-15 10:30:00.1', 3, 'UTC')]", "[toDate('2024-01-15')]", "[toUUID('61f0c404-5cb3-11e7-907b-a6006ad3dba0')]",
			"[toIPv4('1.2.3.4')]", "[1.5::Float32]", "[nan]", "[true]", "['x'::Enum8('x' = 1)]", "[toInt128(-5)]",
			"(1, 'x')", "(1, NULL)", "CAST((1, 'x'), 'Tuple(a Int32, b String)')", "CAST(((1, 'a'), [2]), 'Tuple(a Tuple(x UInt8, y String), b Array(UInt8))')",
			"map('a', 1, 'k', 2)", "map(1, [1.5], 2, [])", "map('k\\'', 'v')", "[map('a', 1)]",
			"map('z', 1, 'a', 2, 'z', 3)", "map(10, 'x', 9, 'y')", "[map('y', 1, 'y', 2)]", "map('a', map('k', 1, 'k', 2))",
			"map((1, 'x'), 1)", "map([1, 2], 'v')", "tuple(map('a', 1, 'a', 2))",
			"((1, 'a'), 2)", "[((1, 'a'), 2)]", "([(1, 2)], 3)", "(1, (2, (3, (4, 'deep'))))", "[[((1, 'a'), 2)]]",
			"[(1, (2, 3)), (4, (5, 6))]", "((1, 2), [(3, (4, 5))], map('a', [(6, (7, 8))]))", "map('k', (1, (2, 3)))",
			"((1, NULL), (NULL, 'x'))", "(toDate('2024-01-15'), (toDateTime64('2024-01-15 10:30:00.120', 3, 'UTC'), toIPv6('::1')))",
			"CAST(((1, 'a'), 2), 'Tuple(a Tuple(UInt8, String), b UInt8)')", "CAST(((1, 'a'), 2), 'Tuple(Tuple(x UInt8, y String), UInt8)')",
			"CAST(([(1, 2)], 3), 'Tuple(a Array(Tuple(UInt8, UInt8)), b UInt8)')",
			"CAST(([[(1, 2)], [(3, 4), (5, 6)]], 7), 'Tuple(Array(Array(Tuple(a UInt8, b UInt8))), UInt8)')",
			"CAST(([[(1, 2)], [(3, 4), (5, 6)]], 7), 'Tuple(a Array(Array(Tuple(a UInt8, b UInt8))), b UInt8)')",
			"CAST(((1, 2), 3), 'Variant(Tuple(Tuple(UInt8, UInt8), UInt8), String)')", "CAST(((1, 2), 'x'), 'Dynamic')",
			"CAST((1, 2, 3, 4, 5) AS Tuple(`a b` UInt8, `c,d` UInt8, `e(f` UInt8, `g\\`h` UInt8, `i\\\\j` UInt8))",
			"CAST(((1, 2), 3) AS Tuple(`a b` Tuple(`c d` UInt8, e UInt8), f UInt8))",
			"CAST(('c,d', 1) AS Tuple(Enum8('x)' = 1, 'c,d' = 2), UInt8))",
			"CAST((1, 2, 3) AS Tuple(`a\\tb` UInt8, `c\\nd` UInt8, \"e f\" UInt8))",
			"CAST(1 AS Enum8('a\\'b' = 1, 'x\\ny' = 2, 'e' = 3))", "CAST(2 AS Enum8('a\\'b' = 1, 'x\\ny' = 2, 'e' = 3))",
			"[CAST(2 AS Enum16('a\\\\b' = 1, 'x\\ny' = 2, 'e' = 3))]",
			"'x'::Dynamic(max_types=0)", "[1, 2]::Dynamic(max_types=0)", "'{\"a\": 1, \"b\": [2], \"c\": {\"d\": \"x\"}}'::JSON(max_dynamic_paths=1)",
			"tuple()", "(tuple(), 1)", "[tuple(), tuple()]", "map('k', tuple())", "(CAST([], 'Array(Tuple(UInt8, UInt8))'), 1)",
			"CAST(map('a', 1, 'a', 2), 'Variant(Map(String, UInt8), String)')", "CAST(map('a', 1, 'a', 2), 'Dynamic')",
			"'{\"a\": {\"x\": 1, \"y\": 2}}'::JSON(a Map(String, Int64))",
			"toIPv4('1.2.3.4')", "toIPv6('::1')", "toIPv6('1.2.3.4')", "toIPv6('2001:db8::8a2e:370:7334')",
			"'{\"a\": 1, \"b\": [1, 2], \"c\": {\"d\": \"x/y\", \"e\": true, \"f\": 1.5}}'::JSON", "'{}'::JSON",
			"CAST(1::Int32, 'Variant(Int32, String)')", "CAST('x', 'Variant(Int32, String)')", "CAST('s', 'Dynamic')",
			"CAST([1, 2], 'Dynamic')",
			"(1.5, 2.)::Point", "[(0., 0.), (1., 0.)]::Ring", "[[(0., 0.), (1., 0.), (1., 1.)]]::Polygon",
			"[(0., 0.), (1., 1.)]::LineString", "[[[(0., 0.), (1., 0.), (1., 1.)]]]::MultiPolygon",
			"toIntervalDay(3)", "toIntervalSecond(-5)", "toTime('12:34:56')", "toTime64('12:34:56.789', 3)", "toTime('-01:00:00')",
			"toTime('100:00:00')",
			"CAST(5, 'SimpleAggregateFunction(sum, UInt64)')",
		}
		for _, expr := range exprs {
			got, err := run(ctx, db, engine.ExecParams{SQL: "SELECT " + expr + " AS v, toString(v) AS s", MaxRows: 2})
			if err != nil {
				t.Fatalf("%s: %v", expr, err)
			}
			if f := got.failed(); f != nil {
				t.Errorf("%s: %s", expr, f.GetMessage())
				continue
			}
			if c := got.cells(); len(c) != 1 || c[0][0] != c[0][1] {
				t.Errorf("%s: %q", expr, c)
			}
		}
		got, err := run(ctx, db, engine.ExecParams{SQL: "SELECT CAST(NULL, 'Nullable(Int32)'), NULL, CAST(NULL, 'Variant(Int32, String)'), unhex('00ff')", MaxRows: 1})
		if err != nil || got.failed() != nil {
			t.Fatal(err, got.failed())
		}
		if c := got.cells(); !slices.Equal(c[0], []string{"NULL", "NULL", "NULL", `\x00ff`}) {
			t.Errorf("NULLs and bytes = %q", c)
		}
	})

	t.Run("rows", func(t *testing.T) {
		page, total, err := db.Rows(ctx, engine.RowsParams{Schema: "dbselect", Name: "people", Limit: 2, Offset: 1, ExactCountThreshold: 1000})
		if err != nil {
			t.Fatal(err)
		}
		if n := len(page.GetRows()); n != 2 || page.GetRows()[0].GetCells()[0].GetText() != "2" || total.GetValue() != 6 || !total.GetExact() {
			t.Errorf("page = %v, total = %v", page.GetRows(), total)
		}
		if c := page.GetColumns()[2]; c.GetDataType() != "Nullable(Decimal(5, 2))" || c.GetCategory() != dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER {
			t.Errorf("score's column = %v", c)
		}
		first, _, err := db.Rows(ctx, engine.RowsParams{Schema: "dbselect", Name: "people", Limit: 1, ExactCountThreshold: 1000})
		if err != nil {
			t.Fatal(err)
		}
		// A map is in its order.
		if got := first.GetRows()[0].GetCells()[7].GetText(); got != "{'z':1,'a':2}" {
			t.Errorf("attrs = %q", got)
		}

		filters := []*dbselectv1.ColumnFilter{
			dbselectv1.ColumnFilter_builder{Column: proto.String("name"), Contains: proto.String("A")}.Build(),
		}
		page, total, err = db.Rows(ctx, engine.RowsParams{Schema: "dbselect", Name: "people", Limit: 10, Filters: filters, ExactCountThreshold: 1000})
		if err != nil {
			t.Fatal(err)
		}
		if total.GetValue() != 4 || !total.GetExact() || len(page.GetRows()) != 4 {
			t.Errorf("contains A: %d rows, total %v", len(page.GetRows()), total)
		}
		literal := []*dbselectv1.ColumnFilter{
			dbselectv1.ColumnFilter_builder{Column: proto.String("name"), Contains: proto.String("%_")}.Build(),
		}
		if n, err := db.Count(ctx, "dbselect", "people", literal, ""); err != nil || n != 1 {
			t.Errorf("contains %%_: %d, %v", n, err)
		}
		dated := []*dbselectv1.ColumnFilter{
			dbselectv1.ColumnFilter_builder{Column: proto.String("born"), DateRange: dbselectv1.DateRange_builder{
				From: proto.String("1900-01-01"), To: proto.String("1912-06-23"),
			}.Build()}.Build(),
			dbselectv1.ColumnFilter_builder{Column: proto.String("id"), NumberRange: dbselectv1.NumberRange_builder{Min: proto.String("2")}.Build()}.Build(),
		}
		if n, err := db.Count(ctx, "dbselect", "people", dated, ""); err != nil || n != 2 {
			t.Errorf("date and number range: %d, %v", n, err)
		}
		sorted, _, err := db.Rows(ctx, engine.RowsParams{Schema: "dbselect", Name: "people", Limit: 1,
			Sort: []*dbselectv1.SortKey{dbselectv1.SortKey_builder{Column: proto.String("name"), Descending: proto.Bool(true)}.Build()}})
		if err != nil || sorted.GetRows()[0].GetCells()[1].GetText() != "alan" {
			t.Errorf("sorted: %v, %v", sorted.GetRows(), err)
		}
		states, _, err := db.Rows(ctx, engine.RowsParams{Schema: "dbselect", Name: "totals", Limit: 10, Where: "kind = 'all'"})
		if err != nil {
			t.Fatal(err)
		}
		if got := states.GetRows()[0].GetCells()[1].GetText(); got != `\x0500000000000000` || states.GetColumns()[1].GetCategory() != dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY {
			t.Errorf("an aggregate's state = %q, %v", got, states.GetColumns()[1])
		}
		// A tuple inside a tuple and an empty tuple are read, not selected as the server's text.
		tuples, _, err := db.Rows(ctx, engine.RowsParams{Schema: "dbselect", Name: "nested", Limit: 10})
		if err != nil {
			t.Fatal(err)
		}
		wantTuples := [][]string{
			{"1", "((1,'a'),[(2,(3,'b')),(4,(5,'c'))])", "((6,'d'),7)", "()"},
			{"2", "((8,'e'),[])", "((9,'f'),NULL)", "()"},
		}
		for i, r := range tuples.GetRows() {
			var got []string
			for _, c := range r.GetCells() {
				got = append(got, c.GetText())
			}
			if i >= len(wantTuples) || !slices.Equal(got, wantTuples[i]) {
				t.Errorf("nested row %d = %q", i, got)
			}
		}
		if n := len(tuples.GetRows()); n != len(wantTuples) {
			t.Errorf("nested: %d rows", n)
		}
		values, truncated, err := db.DistinctValues(ctx, "dbselect", "people", "kind", 1)
		if err != nil || !truncated || len(values) != 1 || values[0].GetValue().GetText() != "cat" || values[0].GetCount() != 3 {
			t.Errorf("distinct: %v, %v, %v", values, truncated, err)
		}
	})

	t.Run("import", func(t *testing.T) {
		begin := func(t *testing.T) engine.Import {
			t.Helper()
			imp, err := db.BeginImport(ctx, "dbselect", "imported", []string{"id", "name", "score"})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(imp.Rollback)
			return imp
		}
		imp := begin(t)
		rows := []*dbselectv1.Row{row(cell("1"), cell("a"), cell("1.5")), row(cell("2"), cell("b"), null())}
		if err := imp.Insert(ctx, rows); err != nil {
			t.Fatal(err)
		}
		if n := count(t, db, "imported", ""); n != 0 {
			t.Fatalf("%d rows reached the table before the commit", n)
		}
		if err := imp.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		if n := count(t, db, "imported", ""); n != 2 {
			t.Errorf("%d rows after the commit", n)
		}
		if err := imp.Insert(ctx, rows); !errors.Is(err, engine.ErrImportEnded) {
			t.Errorf("an insert after the commit: %v", err)
		}

		for name, bad := range map[string]*dbselectv1.Row{
			"a value the type refuses":          row(cell("x"), cell("c"), cell("1")),
			"a value a Nullable's type refuses": row(cell("4"), cell("d"), cell("three")),
			"NULL for a column that takes none": row(cell("4"), null(), cell("1")),
			"a row a check refuses":             row(cell("4"), cell("d"), cell("-1")),
		} {
			t.Run(name, func(t *testing.T) {
				imp := begin(t)
				if err := imp.Insert(ctx, []*dbselectv1.Row{row(cell("3"), cell("c"), cell("1"))}); err != nil {
					t.Fatal(err)
				}
				err := imp.Insert(ctx, []*dbselectv1.Row{row(cell("5"), cell("e"), cell("1")), bad})
				var rowErr *engine.RowError
				if !errors.As(err, &rowErr) || rowErr.Row != 3 || describe(err) == nil {
					t.Fatalf("err = %v", err)
				}
				if n := count(t, db, "imported", ""); n != 2 {
					t.Errorf("%d rows after a refused import", n)
				}
			})
		}

		imp = begin(t)
		if err := imp.Insert(ctx, rows); err != nil {
			t.Fatal(err)
		}
		imp.Rollback()
		if n := count(t, db, "imported", ""); n != 2 {
			t.Errorf("%d rows after a rollback", n)
		}
	})

	t.Run("create and drop a table", func(t *testing.T) {
		spec := dbselectv1.TableSpec_builder{
			Columns: []*dbselectv1.ColumnSpec{
				dbselectv1.ColumnSpec_builder{Name: proto.String("id"), DataType: proto.String("UInt64")}.Build(),
				dbselectv1.ColumnSpec_builder{Name: proto.String("note"), DataType: proto.String("String"), Nullable: proto.Bool(true), DefaultValue: proto.String("'hi'")}.Build(),
			},
			PrimaryKey: []string{"id"},
		}.Build()
		stmts, err := db.PlanCreate("dbselect", "made", spec)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.ApplyDDL(ctx, stmts); err != nil {
			t.Fatalf("%v: %v", engine.Displays(stmts), err)
		}
		r, err := db.Relation(ctx, "dbselect", "made")
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(r.GetPrimaryKey(), []string{"id"}) || r.GetColumns()[1].GetDataType() != "Nullable(String)" || r.GetColumns()[1].GetDefaultValue() != "'hi'" {
			t.Errorf("made = %v", r)
		}
		stmts, err = db.PlanDrop("dbselect", "made")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.ApplyDDL(ctx, stmts); err != nil {
			t.Fatal(err)
		}
		keyless := dbselectv1.TableSpec_builder{Columns: spec.GetColumns()[:1]}.Build()
		if stmts, err = db.PlanCreate("dbselect", "made", keyless); err == nil {
			_, err = db.ApplyDDL(ctx, stmts)
		}
		if err != nil {
			t.Fatalf("a table without a key: %v", err)
		}
		if _, err := db.ApplyDDL(ctx, []engine.Statement{engine.DropTable(quote("dbselect", "made"))}); err != nil {
			t.Fatal(err)
		}

		dated := []*dbselectv1.ColumnSpec{
			spec.GetColumns()[0],
			dbselectv1.ColumnSpec_builder{Name: proto.String("day"), DataType: proto.String("Date")}.Build(),
			dbselectv1.ColumnSpec_builder{Name: proto.String("n"), DataType: proto.String("UInt64")}.Build(),
		}
		text := func(id, value string) *dbselectv1.CreateOptionValue {
			return dbselectv1.CreateOptionValue_builder{OptionId: proto.String(id), Text: proto.String(value)}.Build()
		}
		suggested := createOptions[0].GetText().GetSuggestions()
		for _, using := range append(suggested, "ReplacingMergeTree(n)") {
			t.Run(using, func(t *testing.T) {
				made := dbselectv1.TableSpec_builder{Columns: dated, Options: []*dbselectv1.CreateOptionValue{text(engineOption, using)}}
				wantPartition, wantSorting, wantPrimary := "", "", ""
				if mergeTree(using) {
					// A key marked beside an Order by typed starts it.
					made.PrimaryKey = []string{"day"}
					made.Options = append(made.Options, text(orderByOption, "(day, id)"), text(partitionByOption, "toYYYYMM(day)"))
					wantPartition, wantSorting, wantPrimary = "toYYYYMM(day)", "day, id", "day"
				}
				stmts, err := db.PlanCreate("dbselect", "made", made.Build())
				if err != nil {
					t.Fatal(err)
				}
				if _, err := db.ApplyDDL(ctx, stmts); err != nil {
					t.Fatalf("%v: %v", engine.Displays(stmts), err)
				}
				t.Cleanup(func() {
					if _, err := db.ApplyDDL(ctx, []engine.Statement{engine.DropTable(quote("dbselect", "made"))}); err != nil {
						t.Error(err)
					}
				})
				r, err := db.Relation(ctx, "dbselect", "made")
				if err != nil {
					t.Fatal(err)
				}
				name, _, _ := strings.Cut(using, "(")
				if r.GetTablespace() != name || r.GetPartitionKey() != wantPartition || r.GetSortingKey() != wantSorting || strings.Join(r.GetPrimaryKey(), ", ") != wantPrimary {
					t.Errorf("engine %q, partitioned by %q, sorted by %q, keyed by %v", r.GetTablespace(), r.GetPartitionKey(), r.GetSortingKey(), r.GetPrimaryKey())
				}
			})
		}
		// ClickHouse holds a primary key to start the sorting key.
		unstarted := dbselectv1.TableSpec_builder{Columns: dated, PrimaryKey: []string{"n"}, Options: []*dbselectv1.CreateOptionValue{text(orderByOption, "(day, id)")}}.Build()
		stmts, err = db.PlanCreate("dbselect", "made", unstarted)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.ApplyDDL(ctx, stmts); err == nil {
			t.Error("a primary key that does not start the sorting key was taken")
			_, _ = db.ApplyDDL(ctx, []engine.Statement{engine.DropTable(quote("dbselect", "made"))})
		}
	})

	t.Run("schema changes", func(t *testing.T) {
		if _, err := db.db.ExecContext(ctx, "CREATE TABLE altered (id UInt32, v String, w Int32 DEFAULT 1, INDEX altered_v v TYPE minmax GRANULARITY 1) ENGINE = MergeTree ORDER BY id"); err != nil {
			t.Fatal(err)
		}
		_, err := alter(ctx, db, "altered",
			dbselectv1.TableChange_builder{AddColumn: dbselectv1.ColumnSpec_builder{Name: proto.String("n"), DataType: proto.String("Int64"), Nullable: proto.Bool(true)}.Build()}.Build(),
			dbselectv1.TableChange_builder{RenameColumn: dbselectv1.RenameColumn_builder{Name: proto.String("v"), NewName: proto.String("value")}.Build()}.Build(),
			dbselectv1.TableChange_builder{AlterColumn: dbselectv1.AlterColumn_builder{Name: proto.String("w"), DataType: proto.String("Int64")}.Build()}.Build(),
			dbselectv1.TableChange_builder{AlterColumn: dbselectv1.AlterColumn_builder{Name: proto.String("w"), Nullable: proto.Bool(true)}.Build()}.Build(),
			dbselectv1.TableChange_builder{AlterColumn: dbselectv1.AlterColumn_builder{Name: proto.String("w"), DefaultValue: proto.String("")}.Build()}.Build(),
			dbselectv1.TableChange_builder{AlterColumn: dbselectv1.AlterColumn_builder{Name: proto.String("n"), DefaultValue: proto.String("7")}.Build()}.Build(),
			// A new type keeps the column's NULL.
			dbselectv1.TableChange_builder{AlterColumn: dbselectv1.AlterColumn_builder{Name: proto.String("n"), DataType: proto.String("Int32")}.Build()}.Build(),
			dbselectv1.TableChange_builder{AddConstraint: dbselectv1.ConstraintSpec_builder{Kind: dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK.Enum(), Check: proto.String("id > 0")}.Build()}.Build(),
			dbselectv1.TableChange_builder{DropIndex: proto.String("altered_v")}.Build(),
			dbselectv1.TableChange_builder{RenameTable: proto.String("renamed")}.Build(),
		)
		if err != nil {
			t.Fatal(err)
		}
		r, err := db.Relation(ctx, "dbselect", "renamed")
		if err != nil {
			t.Fatal(err)
		}
		types := map[string]string{}
		defaults := map[string]string{}
		for _, c := range r.GetColumns() {
			types[c.GetName()] = c.GetDataType()
			defaults[c.GetName()] = c.GetDefaultValue()
		}
		if types["value"] != "String" || types["w"] != "Nullable(Int64)" || types["n"] != "Nullable(Int32)" || defaults["w"] != "" || defaults["n"] != "7" {
			t.Errorf("columns = %v, defaults = %v", types, defaults)
		}
		if len(r.GetConstraints()) != 1 || len(r.GetIndexes()) != 1 {
			t.Errorf("constraints = %v, indexes = %v", r.GetConstraints(), r.GetIndexes())
		}
		check := r.GetConstraints()[0].GetName()
		if _, err := alter(ctx, db, "renamed", dbselectv1.TableChange_builder{DropConstraint: dbselectv1.DropConstraint_builder{
			Name: proto.String(check), Kind: dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK.Enum(),
		}.Build()}.Build()); err != nil {
			t.Fatal(err)
		}

		for name, change := range map[string]*dbselectv1.TableChange{
			"an index":   dbselectv1.TableChange_builder{AddIndex: dbselectv1.IndexSpec_builder{Columns: []string{"id"}}.Build()}.Build(),
			"a key":      dbselectv1.TableChange_builder{AddConstraint: dbselectv1.ConstraintSpec_builder{Kind: dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE.Enum(), Columns: []string{"id"}}.Build()}.Build(),
			"a key drop": dbselectv1.TableChange_builder{DropConstraint: dbselectv1.DropConstraint_builder{Name: proto.String("x"), Kind: dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY.Enum()}.Build()}.Build(),
		} {
			if _, err := db.PlanAlter(ctx, "dbselect", "renamed", []*dbselectv1.TableChange{change}); !errors.Is(err, engine.ErrUnsupported) {
				t.Errorf("%s: %v", name, err)
			}
		}

		// A check that takes another's place is refused with the old one in place.
		if _, err := alter(ctx, db, "renamed", addsCheck("kept", "id > 1")); err != nil {
			t.Fatal(err)
		}
		dropsIt := dbselectv1.TableChange_builder{DropConstraint: dbselectv1.DropConstraint_builder{Name: proto.String("kept"), Kind: dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK.Enum()}.Build()}.Build()
		for _, tt := range []struct{ check, left string }{{check: "gone > 2", left: "id > 1"}, {check: "id > 2", left: "id > 2"}} {
			_, err := alter(ctx, db, "renamed", dropsIt, addsCheck("kept", tt.check))
			if (err == nil) != (tt.check == tt.left) {
				t.Errorf("%s: %v", tt.check, err)
			}
			if r, err := db.Relation(ctx, "dbselect", "renamed"); err != nil || len(r.GetConstraints()) != 1 || r.GetConstraints()[0].GetDefinition() != "("+tt.left+")" {
				t.Errorf("after %s the checks are %v: %v", tt.check, r.GetConstraints(), err)
			}
		}

		// So is one with other changes of its table between the two.
		if _, err := alter(ctx, db, "renamed", dropsIt, altersColumn("w", dbselectv1.AlterColumn_builder{DataType: proto.String("Int128")}), renamesColumn("value", "named"), addsCheck("kept", "gone > 2")); err == nil {
			t.Error("a check of a column that is not there was taken")
		}
		if got := line(t, db, "renamed", "w") + line(t, db, "renamed", "value"); got != "`w` Nullable(Int64)`value` String" {
			t.Errorf("after a refusal the columns are %s", got)
		}
		if r, err := db.Relation(ctx, "dbselect", "renamed"); err != nil || len(r.GetConstraints()) != 1 || r.GetConstraints()[0].GetDefinition() != "(id > 2)" {
			t.Errorf("after a refusal the checks are %v: %v", r.GetConstraints(), err)
		}
		if _, err := alter(ctx, db, "renamed", dropsIt, altersColumn("w", dbselectv1.AlterColumn_builder{DataType: proto.String("Int128")}), renamesColumn("value", "named"), addsCheck("kept", "named != 'x'")); err != nil {
			t.Error(err)
		}

		// Each statement stays applied: a refusal stops the rest.
		applied, err := alter(ctx, db, "renamed",
			dbselectv1.TableChange_builder{AddColumn: dbselectv1.ColumnSpec_builder{Name: proto.String("kept"), DataType: proto.String("UInt8")}.Build()}.Build(),
			dbselectv1.TableChange_builder{AddColumn: dbselectv1.ColumnSpec_builder{Name: proto.String("bad"), DataType: proto.String("NoSuchType")}.Build()}.Build(),
		)
		if applied != 1 || describe(err) == nil {
			t.Errorf("applied %d: %v", applied, err)
		}
	})

	t.Run("parameters", func(t *testing.T) {
		if _, err := db.db.ExecContext(ctx, "CREATE OR REPLACE TABLE bound (v String) ENGINE = MergeTree ORDER BY v"); err != nil {
			t.Fatal(err)
		}
		enginetest.BindsParameters(t, enginetest.Parameters{
			DB:       db,
			Table:    "bound",
			Decimal:  "12345678901234567890.123456789",
			Exponent: "1500",
			True:     "true",
			Date:     "2026-01-31",
			DateTime: "2026-01-31 14:30:00",
			Zoned:    "2026-01-31 12:30:00.25",
			Explains: true,
			Limit:    "SELECT v FROM bound LIMIT :n",
		})
	})

	t.Run("a console holds no transaction", func(t *testing.T) {
		enginetest.Console(t, enginetest.Consoles{
			DB:     db,
			Schema: "dbselect",
			Name:   "console_rows",
			Table:  quote("dbselect", "console_rows"),
			Sleep:  sleep,
			Many:   enginetest.Reads{SQL: "SELECT number FROM numbers(2000000)", Rows: 2000000},
		})
	})

	t.Run("a console keeps its session", func(t *testing.T) {
		console, err := db.Console(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer console.Close()
		if _, ok := console.(engine.Transactor); ok {
			t.Fatal("the console holds a transaction")
		}
		for _, sql := range []string{"SET max_threads = 3", "CREATE TEMPORARY TABLE scratch (v UInt8)", "INSERT INTO scratch VALUES (1), (2)"} {
			got, err := execute(ctx, console, engine.ExecParams{SQL: sql, MaxRows: 10})
			if err != nil || got.failed() != nil {
				t.Fatal(sql, err, got.failed())
			}
			if strings.HasPrefix(sql, "INSERT") && got.done()[0].GetCommandTag() != "INSERT 2" {
				t.Errorf("tag = %q", got.done()[0].GetCommandTag())
			}
		}
		read := func(t *testing.T) []string {
			t.Helper()
			got, err := execute(ctx, console, engine.ExecParams{SQL: "SELECT getSetting('max_threads'), (SELECT count() FROM scratch)", MaxRows: 10})
			if err != nil || got.failed() != nil {
				t.Fatal(err, got.failed())
			}
			return got.cells()[0]
		}
		if got := read(t); !slices.Equal(got, []string{"3", "2"}) {
			t.Fatalf("the session = %q", got)
		}

		done := make(chan error, 1)
		go func() {
			_, err := execute(ctx, console, engine.ExecParams{QueryID: "console", SQL: sleep, MaxRows: 1})
			done <- err
		}()
		running(t, db, "dbselect", sleep)
		if !db.Cancel("console") {
			t.Fatal("no statement to cancel")
		}
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("the cancel did not stop the statement")
		}
		if console.Lost() {
			t.Fatal("the console was lost to a cancel")
		}
		if got := read(t); !slices.Equal(got, []string{"3", "2"}) {
			t.Errorf("the session after a cancel = %q", got)
		}
	})

	t.Run("a login that cannot kill loses its console to a cancel, on the native protocol", func(t *testing.T) {
		plain := openAs(t, protocol, "dbselect_plain", false)
		console, err := plain.Console(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer console.Close()
		done := make(chan error, 1)
		go func() {
			_, err := execute(ctx, console, engine.ExecParams{QueryID: "plain", SQL: sleep, MaxRows: 1})
			done <- err
		}()
		running(t, db, "dbselect_plain", sleep)
		plain.Cancel("plain")
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("the cancel did not stop the statement")
		}
		// Over HTTP the request closed, and its session stays.
		if console.Lost() != (protocol != protocolHTTP) {
			t.Errorf("lost = %t", console.Lost())
		}
		stopped(t, db, "dbselect_plain", sleep)
	})

	t.Run("a tuple inside a tuple is read on every row, and what follows it", func(t *testing.T) {
		got, err := run(ctx, db, engine.ExecParams{
			SQL:     "SELECT ((number, 'a'), [(number, (number, 'b'))]) AS t, tuple() AS e, [tuple()] AS a, number AS n FROM numbers(3)",
			MaxRows: 5,
		})
		if err != nil || got.failed() != nil {
			t.Fatal(err, got.failed())
		}
		want := [][]string{
			{"((0,'a'),[(0,(0,'b'))])", "()", "[()]", "0"},
			{"((1,'a'),[(1,(1,'b'))])", "()", "[()]", "1"},
			{"((2,'a'),[(2,(2,'b'))])", "()", "[()]", "2"},
		}
		if c := got.cells(); !slices.EqualFunc(c, want, slices.Equal[[]string]) {
			t.Errorf("cells = %q", c)
		}
	})

	t.Run("a result the driver cannot read loses the console", func(t *testing.T) {
		// The message says what to select instead, so a person or an AI client can ask again.
		for sql, advice := range map[string]string{
			"SELECT sumState(toUInt64(1))":                            "Select finalizeAggregation(<column>), or sumMerge(<column>) with GROUP BY",
			"SELECT quantilesState(0.5, 0.9)(number) FROM numbers(3)": "quantilesMerge(0.5, 0.9)(<column>)",
		} {
			console, err := db.Console(ctx)
			if err != nil {
				t.Fatal(err)
			}
			got, err := execute(ctx, console, engine.ExecParams{SQL: sql, MaxRows: 1})
			if err != nil || !strings.Contains(got.failed().GetMessage(), advice) {
				t.Fatalf("%s: err = %v, failed = %v", sql, err, got.failed())
			}
			if !console.Lost() {
				t.Errorf("%s: the console is not lost", sql)
			}
			console.Close()
		}
	})

	t.Run("new rows are kept all or none, and no row is changed or deleted", func(t *testing.T) {
		cell := func(text string) *dbselectv1.Cell { return dbselectv1.Cell_builder{Text: proto.String(text)}.Build() }
		value := func(column string, c *dbselectv1.Cell) *dbselectv1.CellChange {
			return dbselectv1.CellChange_builder{Column: proto.String(column), Value: c}.Build()
		}
		row := func(values ...*dbselectv1.CellChange) *dbselectv1.NewRow {
			return dbselectv1.NewRow_builder{Values: values}.Build()
		}
		insert := func(t *testing.T, rows ...*dbselectv1.NewRow) ([]string, error) {
			t.Helper()
			statements, err := db.Plan(ctx, "dbselect", "appended", engine.Changes{Inserts: rows})
			if err != nil {
				t.Fatal(err)
			}
			return engine.Displays(statements), db.Apply(ctx, statements)
		}
		rowsNow := func(t *testing.T) [][]string {
			t.Helper()
			got, err := run(ctx, db, engine.ExecParams{SQL: "SELECT id, label, qty FROM appended ORDER BY id", MaxRows: 10})
			if err != nil || got.failed() != nil {
				t.Fatal(err, got.failed())
			}
			return got.cells()
		}

		// Rows naming the same columns are one INSERT, a NULL itself and a value a parameter.
		shown, err := insert(t, row(value("label", cell("it's")), value("id", cell("1")), value("qty", null())), row(value("id", cell("2")), value("label", cell("b")), value("qty", cell("7"))))
		if err != nil {
			t.Fatal(err)
		}
		want := "INSERT INTO `dbselect`.`appended` (`id`, `label`, `qty`) VALUES (1, 'it\\'s', NULL), (2, 'b', 7);"
		if !slices.Equal(shown, []string{want}) {
			t.Errorf("one set: %q", shown)
		}

		// Rows naming different columns wait in a temporary table, which gives each the defaults of the rest.
		shown, err = insert(t, row(value("id", cell("3"))), row(value("qty", cell("5")), value("id", cell("4"))), row())
		if err != nil {
			t.Fatal(err)
		}
		if len(shown) != 6 || !strings.HasPrefix(shown[0], "CREATE TEMPORARY TABLE `dbselect_insert_") ||
			!strings.HasSuffix(shown[1], " (`id`) VALUES (3);") || !strings.HasSuffix(shown[2], " (`id`, `qty`) VALUES (4, 5);") ||
			!strings.HasSuffix(shown[3], " (`id`) VALUES (DEFAULT);") || !strings.HasPrefix(shown[4], "INSERT INTO `dbselect`.`appended` (`id`, `label`, `qty`) SELECT") ||
			!strings.HasPrefix(shown[5], "DROP TEMPORARY TABLE") {
			t.Errorf("several sets: %q", shown)
		}
		want3 := [][]string{{"1", "it's", "NULL"}, {"2", "b", "7"}, {"3", "none", "NULL"}, {"4", "none", "5"}, {"99", "none", "NULL"}}
		if got := rowsNow(t); !slices.EqualFunc(got, want3, slices.Equal[[]string]) {
			t.Errorf("rows = %q", got)
		}

		// A refusal keeps none of the rows, in one set and in several.
		for name, rows := range map[string][]*dbselectv1.NewRow{
			"one set":                            {row(value("id", cell("5")), value("qty", cell("1"))), row(value("id", cell("6")), value("qty", cell("-1")))},
			"several sets":                       {row(value("id", cell("5"))), row(value("id", cell("6")), value("qty", cell("-1")))},
			"a NULL where the column takes none": {row(value("id", cell("5"))), row(value("id", null()))},
			"text that is not a number":          {row(value("id", cell("5")), value("qty", cell("7x")))},
		} {
			if _, err := insert(t, rows...); db.Describe(err) == nil {
				t.Errorf("%s: %v", name, err)
			}
			if got := rowsNow(t); !slices.EqualFunc(got, want3, slices.Equal[[]string]) {
				t.Errorf("%s kept rows: %q", name, got)
			}
		}

		key := dbselectv1.RowKey_builder{Cells: []*dbselectv1.Cell{cell("1")}}.Build()
		for name, changes := range map[string]engine.Changes{
			"an update": {Updates: []*dbselectv1.RowUpdate{dbselectv1.RowUpdate_builder{Key: key, Changes: []*dbselectv1.CellChange{value("label", cell("x"))}}.Build()}},
			"a delete":  {Deletes: []*dbselectv1.RowKey{key}},
		} {
			if _, err := db.Plan(ctx, "dbselect", "appended", changes); !errors.Is(err, engine.ErrInsertOnly) {
				t.Errorf("%s: %v", name, err)
			}
		}
		if _, err := db.Plan(ctx, "dbselect", "appended", engine.Changes{Inserts: []*dbselectv1.NewRow{row(value("nothing", cell("1")))}}); err == nil {
			t.Error("a column the table lacks was planned")
		}

		for name, want := range map[string]dbselectv1.RowEdits{"appended": dbselectv1.RowEdits_ROW_EDITS_INSERT, "totals_by_name": dbselectv1.RowEdits_ROW_EDITS_NONE} {
			r, err := db.Relation(ctx, "dbselect", name)
			if err != nil || r.GetRowEdits() != want {
				t.Errorf("%s: row edits %v, %v", name, r.GetRowEdits(), err)
			}
		}
	})

	t.Run("rows merged by FINAL, and a table's partitions", func(t *testing.T) {
		labels := func(merged bool) []string {
			t.Helper()
			page, total, err := db.Rows(ctx, engine.RowsParams{Schema: "dbselect", Name: "replaced", Limit: 10, Merged: merged, ExactCountThreshold: 1000})
			if err != nil {
				t.Fatal(err)
			}
			var out []string
			for _, r := range page.GetRows() {
				out = append(out, r.GetCells()[1].GetText())
			}
			if total.GetValue() != uint64(len(out)) || !total.GetExact() {
				t.Errorf("merged %v: total %v for %q", merged, total, out)
			}
			return out
		}
		if got := labels(false); !slices.Equal(got, []string{"old", "new", "other"}) && !slices.Equal(got, []string{"new", "old", "other"}) {
			t.Errorf("as written: %q", got)
		}
		if got := labels(true); !slices.Equal(got, []string{"new", "other"}) {
			t.Errorf("merged: %q", got)
		}
		for merged, want := range map[bool]uint64{false: 3, true: 2} {
			count := db.Count
			if merged {
				count = db.CountMerged
			}
			if n, err := count(ctx, "dbselect", "replaced", nil, "id = 1 OR id = 2"); err != nil || n != want {
				t.Errorf("merged %v: counted %d, %v", merged, n, err)
			}
		}
		if _, _, err := db.Rows(ctx, engine.RowsParams{Schema: "dbselect", Name: "people", Limit: 1, Merged: true}); db.Describe(err) == nil {
			t.Errorf("FINAL on a MergeTree: %v", err)
		}

		r, err := db.Relation(ctx, "dbselect", "replaced")
		if err != nil {
			t.Fatal(err)
		}
		if !r.GetMergesRows() || r.GetPartitionKey() != "toYYYYMM(day)" || r.GetSortingKey() != "id" || r.GetTtl() != "day + toIntervalYear(100)" {
			t.Errorf("replaced = merges %v, partition %q, sorting %q, TTL %q", r.GetMergesRows(), r.GetPartitionKey(), r.GetSortingKey(), r.GetTtl())
		}
		parts := r.GetPartitions()
		if len(parts) != 2 || r.GetPartitionsTruncated() || parts[0].GetName() != "202610" || parts[0].GetRowCount() != 2 || parts[0].GetPartCount() != 2 ||
			parts[0].GetSizeBytes() == 0 || parts[0].GetUncompressedSizeBytes() == 0 || parts[1].GetName() != "202611" || parts[1].GetRowCount() != 1 {
			t.Errorf("partitions = %v", parts)
		}
		people, err := db.Relation(ctx, "dbselect", "people")
		if err != nil || people.GetMergesRows() || people.GetPartitionKey() != "" || len(people.GetPartitions()) != 0 || people.GetTtl() != "" {
			t.Errorf("people = %v, %v", people, err)
		}
		// A login without SELECT on system.parts sees the partition key and lists no partition.
		plain, err := openAs(t, protocol, "dbselect_plain", false).Relation(ctx, "dbselect", "replaced")
		if err != nil || plain.GetPartitionKey() != "toYYYYMM(day)" || len(plain.GetPartitions()) != 0 {
			t.Errorf("as dbselect_plain: %v, %v", plain, err)
		}
	})

	t.Run("every merging engine reads FINAL", func(t *testing.T) {
		for _, tableEngine := range []string{"ReplacingMergeTree", "SummingMergeTree", "AggregatingMergeTree", "CollapsingMergeTree(sign)", "VersionedCollapsingMergeTree(sign, id)", "CoalescingMergeTree"} {
			if _, err := run(ctx, db, engine.ExecParams{SQL: "DROP TABLE IF EXISTS merging", MaxRows: 1}); err != nil {
				t.Fatal(err)
			}
			got, err := run(ctx, db, engine.ExecParams{SQL: "CREATE TABLE merging (id UInt8, sign Int8) ENGINE = " + tableEngine + " ORDER BY id", MaxRows: 1})
			if err != nil || got.failed() != nil {
				t.Fatalf("%s: %v, %v", tableEngine, err, got.failed())
			}
			r, err := db.Relation(ctx, "dbselect", "merging")
			if err != nil || !r.GetMergesRows() {
				t.Errorf("%s: merges %v, %v", tableEngine, r.GetMergesRows(), err)
			}
			if _, err := db.CountMerged(ctx, "dbselect", "merging", nil, ""); err != nil {
				t.Errorf("%s: %v", tableEngine, err)
			}
		}
		if _, err := run(ctx, db, engine.ExecParams{SQL: "DROP TABLE IF EXISTS merging", MaxRows: 1}); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("a read-only query", func(t *testing.T) {
		for name, sql := range map[string]string{
			"a write":                  "INSERT INTO console_rows VALUES ('ai')",
			"DDL":                      "CREATE TABLE ai (v UInt8) ENGINE = Memory",
			"a setting turned off":     "SET readonly = 0",
			"a query's setting":        "SELECT 1 SETTINGS readonly = 0",
			"a write through a select": "INSERT INTO console_rows SELECT 'ai'",
			"a mutation":               "ALTER TABLE console_rows DELETE WHERE 1",
			"a table function":         "INSERT INTO FUNCTION null('v String') SELECT 'ai'",
			"one after a WITH":         "WITH 'ai' AS v INSERT INTO FUNCTION null('v String') SELECT v",
			"a temporary table":        "CREATE TEMPORARY TABLE ai (v UInt8)",
			"a kill":                   "KILL QUERY WHERE 1 = 0",
		} {
			got, err := run(ctx, db, engine.ExecParams{SQL: sql, MaxRows: 1, ReadOnly: true})
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if got.failed() == nil {
				t.Errorf("%s ran", name)
			}
		}
		got, err := run(ctx, db, engine.ExecParams{SQL: "SELECT count() FROM people", MaxRows: 1, ReadOnly: true})
		if err != nil || got.failed() != nil || got.cells()[0][0] != "6" {
			t.Fatalf("a read: %v, %v", err, got.failed())
		}
		if _, err := run(ctx, db, engine.ExecParams{SQL: "INSERT INTO console_rows VALUES ('after')", MaxRows: 1}); err != nil {
			t.Fatal(err)
		}
		if n := count(t, db, "console_rows", "v = 'after'"); n != 1 {
			t.Errorf("a write after a read-only query: %d rows", n)
		}
		if n := count(t, db, "console_rows", "v = 'ai'"); n != 0 {
			t.Errorf("%d rows a read-only query wrote", n)
		}
	})

	t.Run("a read-only session", func(t *testing.T) {
		reader := openAs(t, protocol, "dbselect", true)
		for _, sql := range []string{"INSERT INTO console_rows VALUES ('ro')", "SET readonly = 0", "SELECT 1 SETTINGS readonly = 0"} {
			got, err := run(ctx, reader, engine.ExecParams{SQL: sql, MaxRows: 1})
			if err != nil {
				t.Fatal(err)
			}
			if got.failed() == nil {
				t.Errorf("%s ran", sql)
			}
		}
		got, err := run(ctx, reader, engine.ExecParams{SQL: "SELECT count() FROM people", MaxRows: 1, ReadOnly: true})
		if err != nil || got.failed() != nil {
			t.Errorf("a read-only query on a read-only session: %v, %v", err, got.failed())
		}
	})

	t.Run("a login whose own readonly is set", func(t *testing.T) {
		// It refuses the settings a connection sends: 1 every one, 2 readonly. The session is read-only already.
		for _, login := range []string{"dbselect_readonly1", "dbselect_readonly2"} {
			for _, readOnly := range []bool{false, true} {
				reader := openAs(t, protocol, login, readOnly)
				got, err := run(ctx, reader, engine.ExecParams{SQL: "SELECT count() FROM people", MaxRows: 1})
				if err != nil || got.failed() != nil || got.cells()[0][0] != "6" {
					t.Errorf("%s, read-only %t: %v, %v", login, readOnly, err, got.failed())
					continue
				}
				got, err = run(ctx, reader, engine.ExecParams{SQL: "SELECT count() FROM people", MaxRows: 1, ReadOnly: true})
				if err != nil || got.failed() != nil {
					t.Errorf("%s, read-only %t, a read-only query: %v, %v", login, readOnly, err, got.failed())
				}
				if got, err := run(ctx, reader, engine.ExecParams{SQL: "SELECT 1 SETTINGS readonly = 0", MaxRows: 1}); err != nil || got.failed() == nil {
					t.Errorf("%s, read-only %t: readonly = 0 ran", login, readOnly)
				}
			}
		}
	})

	t.Run("explain", func(t *testing.T) {
		got, err := run(ctx, db, engine.ExecParams{SQL: "SELECT name, count() FROM people WHERE id > 2 GROUP BY name ORDER BY name", MaxRows: 1, Explain: dbselectv1.ExplainMode_EXPLAIN_MODE_PLAN})
		if err != nil || got.failed() != nil {
			t.Fatal(err, got.failed())
		}
		plan := got.done()[0].GetPlan()
		var read *dbselectv1.PlanNode
		var walk func(n *dbselectv1.PlanNode)
		walk = func(n *dbselectv1.PlanNode) {
			if n.GetOperation() == "ReadFromMergeTree" {
				read = n
			}
			for _, c := range n.GetChildren() {
				walk(c)
			}
		}
		walk(plan.GetRoot())
		if read == nil || read.GetRelation() != "dbselect.people" || read.GetEstimatedRows() == 0 || plan.GetRaw() == "" ||
			len(plan.GetRoot().GetMeasures()) > 0 {
			t.Fatalf("plan = %v", plan)
		}
		if !slices.ContainsFunc(read.GetProperties(), func(p *dbselectv1.PlanProperty) bool { return p.GetName() == "Index: PrimaryKey" }) {
			t.Errorf("the read's properties = %v", read.GetProperties())
		}

		got, err = run(ctx, db, engine.ExecParams{SQL: "SELECT * FROM people WHERE id > 2", MaxRows: 1, Explain: dbselectv1.ExplainMode_EXPLAIN_MODE_ANALYZE})
		if err != nil || got.failed() != nil {
			t.Fatal(err, got.failed())
		}
		analyzed := got.done()[0].GetPlan()
		if analyzed.GetRoot().GetActualRows() != 4 || analyzed.GetExecutionMillis() <= 0 {
			t.Errorf("analyzed = %v", analyzed)
		}
		root := analyzed.GetRoot()
		counts := slices.ContainsFunc(root.GetProperties(), func(p *dbselectv1.PlanProperty) bool {
			return p.GetName() == "Rows read" || p.GetName() == "Bytes read"
		})
		if engine.MeasureOf(root, "Rows read").GetValue() != 6 || engine.MeasureOf(root, engine.MeasureRead).GetValue() <= 0 || counts {
			t.Errorf("the root = %v", root)
		}
		got, err = run(ctx, db, engine.ExecParams{SQL: "INSERT INTO console_rows SELECT 'analyzed'", MaxRows: 1, Explain: dbselectv1.ExplainMode_EXPLAIN_MODE_ANALYZE})
		if err != nil {
			t.Fatal(err)
		}
		if got.failed() == nil || count(t, db, "console_rows", "v = 'analyzed'") != 0 {
			t.Errorf("an analyzed write: %v", got.failed())
		}
		got, err = run(ctx, db, engine.ExecParams{SQL: "SELECT * FORM people", MaxRows: 1, Explain: dbselectv1.ExplainMode_EXPLAIN_MODE_PLAN})
		if err != nil {
			t.Fatal(err)
		}
		if f := got.failed(); f.GetPosition() != 15 {
			t.Errorf("a syntax error under EXPLAIN = %v", f)
		}
	})

	t.Run("a refusal is placed in its statement", func(t *testing.T) {
		got, err := run(ctx, db, engine.ExecParams{SQL: "SELECT * FORM people", MaxRows: 1})
		if err != nil {
			t.Fatal(err)
		}
		if f := got.failed(); f.GetPosition() != 15 || f.GetCode() != "62" {
			t.Errorf("failed = %v", f)
		}
	})

	t.Run("activity, and a query cancelled", func(t *testing.T) {
		console, err := db.Console(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer console.Close()
		done := make(chan events, 1)
		go func() {
			got, _ := execute(ctx, console, engine.ExecParams{SQL: sleep, MaxRows: 1})
			done <- got
		}()
		id := running(t, db, "dbselect", sleep)
		listed, err := db.Activity(ctx)
		activity := listed.Backends
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(activity, func(a *dbselectv1.BackendActivity) bool { return a.GetQueryId() == id })
		if i < 0 {
			t.Fatalf("activity = %v", activity)
		}
		if a := activity[i]; !a.GetIsSelf() || !a.GetClient() || a.GetState() != "active" || a.GetUsername() != "dbselect" ||
			a.GetApplicationName() != "dbselect/test" || a.GetBackendType() != "Select" || a.GetQuery() != sleep {
			t.Errorf("the sleeper = %v", a)
		}
		if err := db.CancelQuery(ctx, engine.Session{QueryID: id}); err != nil {
			t.Fatal(err)
		}
		select {
		case got := <-done:
			if f := got.failed(); f.GetCode() != "394" {
				t.Errorf("the cancelled statement = %v", f)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("the cancel did not stop the statement")
		}
		if err := db.CancelQuery(ctx, engine.Session{QueryID: id}); describe(err) == nil {
			t.Errorf("a query no longer running: %v", err)
		}
		plain := openAs(t, protocol, "dbselect_plain", false)
		if _, err := plain.Activity(ctx); describe(err) == nil {
			t.Errorf("a login without system.processes: %v", err)
		}
	})

	t.Run("a count limit", func(t *testing.T) {
		got, err := run(ctx, db, engine.ExecParams{SQL: "SELECT number FROM numbers(100000)", MaxRows: 10, CountLimit: 1000})
		if err != nil || got.failed() != nil {
			t.Fatal(err, got.failed())
		}
		if d := got.done()[0]; d.GetRowCount() != 1000 || !d.GetRowCountCapped() {
			t.Errorf("done = %v", d)
		}
	})

	t.Run("a statement is stopped on the server when its context ends", func(t *testing.T) {
		short, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		_, err := run(short, db, engine.ExecParams{SQL: sleep, MaxRows: 1})
		if err != nil {
			t.Fatal(err)
		}
		var n uint64
		if err := db.db.QueryRowContext(ctx, "SELECT count() FROM system.processes WHERE query = ?", sleep).Scan(&n); err != nil || n != 0 {
			t.Errorf("%d still running: %v", n, err)
		}
	})
}

func addsCheck(name, check string) *dbselectv1.TableChange {
	return dbselectv1.TableChange_builder{AddConstraint: dbselectv1.ConstraintSpec_builder{
		Name: proto.String(name), Kind: dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK.Enum(), Check: proto.String(check),
	}.Build()}.Build()
}
